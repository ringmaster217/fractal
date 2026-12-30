package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// logBuffer collects log records written by server goroutines.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// records returns the records so far and forgets them.
func (b *logBuffer) records(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.buf.String()), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		out = append(out, record)
	}
	b.buf.Reset()
	return out
}

func logger() (*slog.Logger, *logBuffer) {
	buf := &logBuffer{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

func TestLogging(t *testing.T) {
	log, buf := logger()
	rt := NewRouter()
	rt.Handle("POST", "/v1/fail/{id}", func(_ http.ResponseWriter, r *http.Request) error {
		body, _ := io.ReadAll(r.Body)
		return errors.New("upstream said api_key=abc123 for " + string(body[:0]) + "Bearer tok123")
	})
	rt.Handle("GET", "/v1/ok", func(w http.ResponseWriter, _ *http.Request) error {
		_, err := io.WriteString(w, "fine")
		return err
	})
	rt.Handle("GET", "/v1/missing", echo(), Bare())
	rt.Handle("GET", "/v1/late", func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = io.WriteString(w, "partial")
		return errors.New("disk failed")
	})
	h := Root(Options{Log: log}, rt)

	req := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/fail/x?token=dt_secret123456", strings.NewReader(`{"password":"hunter2"}`))
	req.Header.Set("Authorization", "Bearer headersecret")
	h.ServeHTTP(httptest.NewRecorder(), req)
	text := buf.String()
	for _, secret := range []string{"dt_secret123456", "headersecret", "hunter2", "abc123", "tok123", "token="} {
		if strings.Contains(text, secret) {
			t.Errorf("%q logged: %s", secret, text)
		}
	}
	records := buf.records(t)
	if len(records) != 1 {
		t.Fatalf("%d records", len(records))
	}
	for key, want := range map[string]any{
		"msg": "request", "level": "ERROR", "method": "POST", "path": "/v1/fail/x",
		"route": "POST /v1/fail/{id}", "status": 500.0, "client_ip": "192.0.2.1",
		"error": "internal error: upstream said api_key=[redacted] for Bearer [redacted]",
	} {
		if records[0][key] != want {
			t.Errorf("%s = %v, want %v", key, records[0][key], want)
		}
	}

	for _, tt := range []struct {
		method, target, level string
		status, bytes         float64
	}{
		{"GET", "/v1/ok", "INFO", 200, 4},
		{"GET", "/v1/nothing?key=s3cret", "INFO", 404, -1},
		{"GET", "/v1/missing", "DEBUG", 200, -1},
		{"GET", "/healthz", "DEBUG", 200, 2},
		{"GET", "/app", "DEBUG", 404, -1},
	} {
		serve(t, h, tt.method, tt.target, nil)
		text := buf.String()
		records := buf.records(t)
		if len(records) != 1 || records[0]["level"] != tt.level || records[0]["status"] != tt.status ||
			(tt.bytes >= 0 && records[0]["bytes"] != tt.bytes) {
			t.Errorf("%s: %s", tt.target, text)
		}
		// Neither the query nor a client error's message.
		if strings.Contains(text, "s3cret") || strings.Contains(text, "error\"") {
			t.Errorf("%s: %s", tt.target, text)
		}
	}

	// An error after the response started is still recorded.
	serve(t, h, "GET", "/v1/late", nil)
	if r := buf.records(t)[0]; r["level"] != "ERROR" || r["status"] != 200.0 || r["error"] != "internal error: disk failed" {
		t.Errorf("late error: %v", r)
	}
}

func TestRedact(t *testing.T) {
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl"
	for in, want := range map[string]string{
		"Authorization: bearer abc.def":        "Authorization: bearer [redacted]",
		"/x?access_token=abc&n=1":              "/x?access_token=[redacted]&n=1",
		"ticket=abc enrollmentToken=def":       "ticket=[redacted] enrollmentToken=[redacted]",
		"password=a secret=b API_KEY=c":        "password=[redacted] secret=[redacted] API_KEY=[redacted]",
		"got " + jwt + " back":                 "got [redacted] back",
		"dt_abcdefgh rt_12345678 wtk_abcdefgh": "[redacted] [redacted] [redacted]",
		"(wet_abcdefgh, et_abcdefgh)":          "([redacted], [redacted])",
		"frk_abcdefgh wrt_abcdefgh":            "[redacted] [redacted]",
		// An API key's ID, and words that only contain a prefix.
		"ak_abcdefghij sheet_abcdefgh dt_short": "ak_abcdefghij sheet_abcdefgh dt_short",
	} {
		if got := redact(in); got != want {
			t.Errorf("redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPanics(t *testing.T) {
	log, buf := logger()
	rt := NewRouter()
	rt.Handle("GET", "/v1/panic", func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("Cache-Control", "immutable")
		panic("boom password=hunter2")
	})
	rt.Handle("GET", "/v1/bare", func(http.ResponseWriter, *http.Request) error { panic("boom") }, Bare())
	rt.Handle("GET", "/v1/late", func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = io.WriteString(w, "partial")
		if err := http.NewResponseController(w).Flush(); err != nil {
			return err
		}
		panic("late")
	})
	rt.Handle("GET", "/v1/abort", func(w http.ResponseWriter, _ *http.Request) error {
		// Reaches the server's writer through Unwrap.
		if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Minute)); err != nil {
			return err
		}
		panic(fmt.Errorf("copy: %w", http.ErrAbortHandler))
	})
	rt.Handle("GET", "/v1/ok", echo())
	srv := httptest.NewServer(Root(Options{Log: log}, rt))
	defer srv.Close()

	get := func(path string) (status int, cacheControl, body string, err error) {
		req, err := http.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			return 0, "", "", err
		}
		defer func() { _ = res.Body.Close() }()
		data, err := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Cache-Control"), string(data), err
	}
	// The server logs after the response is sent.
	logged := func() []map[string]any {
		for range 1000 {
			if strings.Contains(buf.String(), `"msg":"request"`) {
				break
			}
			time.Sleep(time.Millisecond)
		}
		return buf.records(t)
	}

	status, cacheControl, body, err := get("/v1/panic")
	if err != nil || status != 500 || cacheControl != "no-store" ||
		body != `{"error":{"code":500,"message":"internal error","status":"INTERNAL"}}` {
		t.Fatalf("panic: %d %q %v %q", status, cacheControl, err, body)
	}
	records := logged()
	if len(records) != 2 || records[0]["msg"] != "panic" || records[0]["panic"] != "boom password=[redacted]" ||
		records[0]["stack"] == "" || records[1]["status"] != 500.0 || records[1]["level"] != "ERROR" {
		t.Errorf("records: %v", records)
	}

	if status, _, body, err := get("/v1/bare"); err != nil || status != 500 || body != "" {
		t.Errorf("bare: %d %v %q", status, err, body)
	}
	logged()

	// The client must not take a broken response for a complete one.
	if _, _, body, err := get("/v1/late"); err == nil {
		t.Errorf("late panic: complete response %q", body)
	}
	records = logged()
	if len(records) != 2 || records[1]["status"] != 200.0 || records[1]["level"] != "ERROR" || records[1]["error"] != "internal error: panic: late" {
		t.Errorf("late records: %v", records)
	}

	if _, _, _, err := get("/v1/abort"); err == nil {
		t.Error("abort: got a response")
	}
	if records := logged(); len(records) != 1 || records[0]["msg"] != "request" {
		t.Errorf("abort records: %v", records)
	}

	if status, _, _, err := get("/v1/ok"); err != nil || status != 200 {
		t.Errorf("the server stopped serving: %v", err)
	}
}

// readFromRecorder notes whether the copy went through ReadFrom, as sendfile
// needs.
type readFromRecorder struct {
	*httptest.ResponseRecorder
	used bool
}

func (r *readFromRecorder) ReadFrom(src io.Reader) (int64, error) {
	r.used = true
	return io.Copy(r.ResponseRecorder, src)
}

func TestRecorderReadFrom(t *testing.T) {
	under := &readFromRecorder{ResponseRecorder: httptest.NewRecorder()}
	rec := record(under)
	if record(rec) != rec {
		t.Error("wrapped twice")
	}
	// Nothing sent, nothing started.
	if _, err := io.Copy(rec, io.LimitReader(failingReader{}, 1)); err == nil || rec.status != 0 {
		t.Errorf("failed source: %d %v", rec.status, err)
	}
	if _, err := io.CopyN(rec, strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if !under.used || rec.status != 200 || rec.bytes != 3 || under.Body.String() != "abc" {
		t.Errorf("used %v, status %d, bytes %d, body %q", under.used, rec.status, rec.bytes, under.Body)
	}
}

func TestCORS(t *testing.T) {
	rt := NewRouter()
	rt.Handle("GET", "/v1/a", echo())
	const app = "https://app.example"
	do := func(origins []string, method, target string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), method, target, nil)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		Root(Options{CORSOrigins: origins}, rt).ServeHTTP(rec, req)
		return rec
	}

	for _, tt := range []struct {
		origins      []string
		origin, want string
	}{
		{nil, app, ""},
		{[]string{app}, app, app},
		{[]string{app}, "HTTPS://APP.EXAMPLE", "HTTPS://APP.EXAMPLE"},
		{[]string{app}, "https://evil.example", ""},
		{[]string{app}, "", ""},
		{[]string{"*"}, app, "*"},
	} {
		for _, target := range []string{"/v1/a", "/v1/nothing"} { // errors too
			h := do(tt.origins, "GET", target, "Origin", tt.origin).Header()
			expose := ""
			if tt.want != "" {
				expose = "Content-Length, Content-Range, Date"
			}
			if h.Get("Access-Control-Allow-Origin") != tt.want || h.Get("Access-Control-Expose-Headers") != expose ||
				(h.Get("Vary") == "Origin") != (tt.origins != nil) || h.Get("Access-Control-Allow-Credentials") != "" {
				t.Errorf("%v %q %s: %v", tt.origins, tt.origin, target, h)
			}
		}
	}

	rec := do([]string{app}, "OPTIONS", "/v1/a", "Origin", app, "Access-Control-Request-Method", "PATCH")
	h := rec.Header()
	if rec.Code != 204 || h.Get("Access-Control-Allow-Methods") != "GET, HEAD, POST, PATCH, DELETE" ||
		!strings.Contains(h.Get("Access-Control-Allow-Headers"), "X-Playback-Session") || h.Get("Access-Control-Max-Age") != "600" {
		t.Errorf("preflight: %d %v", rec.Code, h)
	}
	rec = do([]string{app}, "OPTIONS", "/v1/a", "Origin", "https://evil.example", "Access-Control-Request-Method", "PATCH")
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Methods") != "" || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("refused preflight: %d %v", rec.Code, rec.Header())
	}
	// Not a preflight.
	if rec := do([]string{app}, "OPTIONS", "/v1/a", "Origin", app); rec.Code != 405 {
		t.Errorf("OPTIONS: %d", rec.Code)
	}
	// Only the API.
	if rec := do([]string{"*"}, "GET", "/healthz", "Origin", app); rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("healthz: %v", rec.Header())
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fe80::/10")}
	for _, tt := range []struct {
		remote    string
		forwarded []string
		want      string
	}{
		{"203.0.113.9:5", []string{"1.2.3.4"}, "203.0.113.9"}, // untrusted peer
		{"10.0.0.1:5", nil, "10.0.0.1"},
		{"[::ffff:10.0.0.1]:5", []string{"1.2.3.4"}, "1.2.3.4"},
		{"10.0.0.1:5", []string{"6.6.6.6, 1.2.3.4, 10.0.0.2"}, "1.2.3.4"},
		{"10.0.0.1:5", []string{"6.6.6.6", "1.2.3.4", "10.0.0.2"}, "1.2.3.4"},
		{"10.0.0.1:5", []string{"10.0.0.3, 10.0.0.2"}, "10.0.0.3"}, // all trusted
		{"10.0.0.1:5", []string{"1.2.3.4, junk, 10.0.0.2"}, "10.0.0.2"},
		{"10.0.0.1:5", []string{"2001:db8::1%spoof"}, "2001:db8::1"},
		{"[fe80::1%eth0]:5", []string{"1.2.3.4"}, "1.2.3.4"},
		{"nonsense", []string{"1.2.3.4"}, "invalid IP"},
	} {
		var got netip.Addr
		rt := NewRouter()
		rt.Handle("GET", "/v1/ip", func(_ http.ResponseWriter, r *http.Request) error {
			got = ClientIP(r)
			return nil
		})
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/ip", nil)
		req.RemoteAddr = tt.remote
		req.Header["X-Forwarded-For"] = tt.forwarded
		Root(Options{TrustedProxies: trusted}, rt).ServeHTTP(httptest.NewRecorder(), req)
		if got.String() != tt.want {
			t.Errorf("%s %q: %s, want %s", tt.remote, tt.forwarded, got, tt.want)
		}
	}
	// Outside Root nothing is trusted.
	req := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:5"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if got := ClientIP(req).String(); got != "10.0.0.1" {
		t.Errorf("outside Root: %s", got)
	}
}
