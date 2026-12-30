package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// requestInfo carries what the router learns about a request back to the
// logging and recovery around it.
type requestInfo struct {
	clientIP netip.Addr
	bare     bool
	err      *apierr.Error
}

type infoKey struct{}

func infoFrom(ctx context.Context) *requestInfo {
	info, _ := ctx.Value(infoKey{}).(*requestInfo)
	return info
}

// recorder notes what was sent. A status of 0 means nothing has been.
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func record(w http.ResponseWriter) *recorder {
	if rec, ok := w.(*recorder); ok {
		return rec
	}
	return &recorder{ResponseWriter: w}
}

// started notes that the response has begun with the given status.
func (rec *recorder) started(status int) {
	if rec.status == 0 {
		rec.status = status
	}
}

// WriteHeader implements http.ResponseWriter.
func (rec *recorder) WriteHeader(status int) {
	rec.ResponseWriter.WriteHeader(status)
	// Other 1xx responses come before the real one.
	if status >= http.StatusOK || status == http.StatusSwitchingProtocols {
		rec.started(status)
	}
}

// Write implements io.Writer.
func (rec *recorder) Write(p []byte) (int, error) {
	rec.started(http.StatusOK)
	n, err := rec.ResponseWriter.Write(p)
	rec.bytes += int64(n)
	return n, err
}

// ReadFrom keeps the server's use of sendfile for large files.
func (rec *recorder) ReadFrom(src io.Reader) (int64, error) {
	n, err := io.Copy(rec.ResponseWriter, src)
	// A source that fails before its first byte leaves the response unsent.
	if n > 0 {
		rec.started(http.StatusOK)
		rec.bytes += n
	}
	return n, err
}

// FlushError is used by http.ResponseController: flushing sends the headers.
func (rec *recorder) FlushError() error {
	err := http.NewResponseController(rec.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		rec.started(http.StatusOK)
	}
	return err
}

// Unwrap gives http.ResponseController, and hijackers, the server's writer.
func (rec *recorder) Unwrap() http.ResponseWriter { return rec.ResponseWriter }

// logRequests logs one record per request. It never logs a query string, a
// header, a body or the message of a client error: any of them may hold a
// credential.
func logRequests(log *slog.Logger, trusted []netip.Prefix, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		info := &requestInfo{clientIP: clientIP(r, trusted)}
		r = r.WithContext(context.WithValue(r.Context(), infoKey{}, info))
		rec := record(w)
		path := r.URL.EscapedPath()

		returned := false
		// Deferred, so that an aborted request is logged too.
		defer func() {
			status := rec.status
			if status == 0 && returned {
				status = http.StatusOK // the server sends it
			}
			failed := info.err != nil && info.err.HTTPStatus() >= http.StatusInternalServerError

			level := slog.LevelDebug
			switch {
			case path == "/healthz" || path == "/readyz":
				// Polled all the time, and /readyz answers 503 while starting.
			case status >= http.StatusInternalServerError || failed:
				level = slog.LevelError
			case isAPI(path) && !info.bare:
				level = slog.LevelInfo
			}
			ip := ""
			if info.clientIP.IsValid() {
				ip = info.clientIP.String()
			}
			attrs := []slog.Attr{
				slog.String("method", r.Method),
				slog.String("path", path),
				slog.String("route", r.Pattern),
				slog.Int("status", status),
				slog.Int64("bytes", rec.bytes),
				slog.Duration("duration", time.Since(start)),
				slog.String("client_ip", ip),
			}
			if failed {
				attrs = append(attrs, slog.String("error", redact(info.err.Error())))
			}
			log.LogAttrs(r.Context(), level, "request", attrs...)
		}()

		next.ServeHTTP(rec, r)
		returned = true
	})
}

// recoverPanics turns a panic into a 500, or, if the response has started,
// into a broken connection so that the client cannot take it for complete.
func recoverPanics(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := record(w)
		defer func() {
			p := recover()
			if p == nil {
				return
			}
			if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(http.ErrAbortHandler) // net/http knows only the bare value
			}
			value := redact(fmt.Sprint(p))
			log.ErrorContext(r.Context(), "panic",
				"panic", value,
				"method", r.Method,
				"path", r.URL.EscapedPath(),
				"stack", string(debug.Stack()),
			)
			e := apierr.Internal(errors.New("panic: " + value))
			bare := false
			if info := infoFrom(r.Context()); info != nil {
				info.err, bare = e, info.bare
			}
			if rec.status != 0 {
				panic(http.ErrAbortHandler)
			}
			writeError(rec, bare, e)
		}()
		next.ServeHTTP(rec, r)
	})
}

var redactions = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`(?i)\b(bearer)\s+[^\s"',;]+`), "$1 [redacted]"},
	// access_token=, ticket=, api_key=, enrollmentToken= and the like.
	{regexp.MustCompile(`(?i)((?:token|ticket|key|password|secret)=)[^&\s"',;]+`), "${1}[redacted]"},
	// JSON Web Tokens.
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]*\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`), "[redacted]"},
	// The server's own secrets. ak_ is an API key's ID, not its secret.
	{regexp.MustCompile(`\b(?:dt|rt|frk|wtk|wet|wrt|et)_[A-Za-z0-9_-]{8,}`), "[redacted]"},
}

// redact removes what looks like a credential from text bound for the log.
func redact(s string) string {
	for _, r := range redactions {
		s = r.pattern.ReplaceAllString(s, r.replacement)
	}
	return s
}

// cors lets browsers on the given origins call the API. There are no cookies,
// so credentials are never allowed.
func cors(origins []string, next http.Handler) http.Handler {
	if len(origins) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Vary", "Origin")
		allow := ""
		if origin := r.Header.Get("Origin"); origin != "" {
			switch {
			case slices.Contains(origins, "*"):
				allow = "*"
			case slices.ContainsFunc(origins, func(o string) bool { return strings.EqualFold(o, origin) }):
				allow = origin
			}
		}
		if allow != "" {
			h.Set("Access-Control-Allow-Origin", allow)
			h.Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Date")
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			if allow != "" {
				h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PATCH, DELETE")
				h.Set("Access-Control-Allow-Headers",
					"Authorization, Content-Type, Content-MD5, Range, If-None-Match, If-Modified-Since, X-Playback-Session")
				h.Set("Access-Control-Max-Age", "600")
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ClientIP is the address the request came from, looking through trusted
// proxies. It is the zero Addr if that cannot be told. Outside Root no proxy is
// trusted.
func ClientIP(r *http.Request) netip.Addr {
	if info := infoFrom(r.Context()); info != nil {
		return info.clientIP
	}
	return clientIP(r, nil)
}

func clientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	ip := peer.Addr().Unmap()
	isTrusted := func(a netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(a.WithZone("")) })
	}
	if !isTrusted(ip) {
		return ip
	}
	// Each proxy appends the peer it saw, so walk back from the nearest until
	// one is not a proxy of ours: what it says about others means nothing.
	var hops []string
	for _, value := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(value, ",")...)
	}
	for _, hop := range slices.Backward(hops) {
		a, err := netip.ParseAddr(strings.TrimSpace(hop))
		if err != nil {
			break
		}
		// A zone is free text, and means nothing from another host.
		ip = a.Unmap().WithZone("")
		if !isTrusted(ip) {
			break
		}
	}
	return ip
}
