// Package api is the HTTP API: the router, codec, errors and one handler file
// per resource. JSON mapping and update masks are in the codec package, and the
// error type in apierr.
//
// An endpoint is registered with Router.Handle and usually written with Unary:
//
//	rt.Handle("PATCH", "/v1/libraries/{library}", api.Unary("library",
//		func(r *http.Request, req *fractalv1.UpdateLibraryRequest) (*fractalv1.Library, error) {
//			lib, err := load(r.PathValue("library")) // apierr.NotFound
//			// ... then, inside one transaction:
//			if err := api.CheckETag(lib.Etag, req.Library.Etag); err != nil {
//				return nil, err
//			}
//			if _, err := codec.ApplyUpdate(lib, req.Library, req.UpdateMask); err != nil {
//				return nil, err
//			}
//			// validate lib (REQUIRED and so on)
//			if req.ValidateOnly {
//				return lib, nil
//			}
//			return save(lib)
//		}))
//
// Path values win over anything the client put in the message: set them before
// using it, and before calling Replay.
//
// An endpoint that needs a signed-in caller is wrapped in a middleware from
// auth.go: Authenticated, Require(perms...) or RequirePlane. It puts the caller
// in the request's context, where the handler reads it with auth.FromContext:
//
//	authed := api.Authenticated(authService)
//	rt.Handle("GET", "/v1/users/me", authed(api.Unary(api.NoBody, handler)))
package api

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// DefaultMaxBody is the largest request body a route accepts unless it says
// otherwise with MaxBody.
const DefaultMaxBody = 1 << 20

// Router dispatches API requests. Unlike http.ServeMux it can match a wildcard
// followed by ":verb", and it never redirects to a cleaned path.
//
// A pattern is made of literals, {name}, {name}.ext, prefix-{name}.ext, a
// trailing :verb and a final {name=**}. {name} never matches an empty value, an
// encoded slash or an unescaped colon. {name=**} matches the rest of the path,
// which may be empty; its value is percent-decoded and NOT cleaned, so it can
// hold ".." and the handler must confine it before touching the disk. When
// several patterns match, the more specific one wins, segment by segment:
// literal, affixed, {name}, {name=**}.
//
// Register all routes before serving.
type Router struct {
	routes []*route
	// gate, if set, can refuse a request that matched a route. Set by Root.
	gate func() error
}

// NewRouter returns a router with no routes.
func NewRouter() *Router { return &Router{} }

// RouteOption changes how a route is served.
type RouteOption func(*route)

// Bare makes the route's errors a status with an empty body, as the delivery
// paths of spec section 10 require.
func Bare() RouteOption { return func(rt *route) { rt.bare = true } }

// MaxBody sets the largest request body the route accepts. A negative n means
// no limit.
func MaxBody(n int64) RouteOption { return func(rt *route) { rt.maxBody = n } }

// Middleware wraps a handler, for example to require a permission:
// rt.Handle("GET", pattern, require(permission)(handler)).
type Middleware func(HandlerFunc) HandlerFunc

// Handle registers h for method and pattern. GET routes also answer HEAD. It
// panics if the pattern is malformed or already registered.
func (rt *Router) Handle(method, pattern string, h HandlerFunc, options ...RouteOption) {
	r := parsePattern(method, pattern)
	r.handler, r.maxBody = h, DefaultMaxBody
	for _, o := range options {
		o(&r)
	}
	for _, other := range rt.routes {
		if sameRoute(&r, other) {
			panic("api: " + method + " " + pattern + " is already registered as " + other.pattern)
		}
	}
	rt.routes = append(rt.routes, &r)
	slices.SortStableFunc(rt.routes, compareRoutes)
}

// ServeHTTP calls the handler of the most specific route that matches, and
// writes the error it returns.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := record(w)
	info := infoFrom(r.Context()) // nil outside Root

	found, vars, allowed, bare := rt.find(r.Method, r.URL.EscapedPath())
	if found != nil {
		bare = found.bare
		r.Pattern = found.method + " " + found.pattern
		for name, value := range vars {
			r.SetPathValue(name, value)
		}
	}
	if info != nil {
		info.bare = bare
	}

	var err error
	switch {
	case found != nil:
		if rt.gate != nil {
			err = rt.gate()
		}
		if err == nil {
			err = found.serve(rec, r)
		}
	case len(allowed) > 0:
		rec.Header().Set("Allow", strings.Join(allowed, ", "))
		err = &apierr.Error{Code: code.Code_UNIMPLEMENTED, Message: "method not allowed", HTTP: http.StatusMethodNotAllowed}
	default:
		err = apierr.NotFound("no such method")
	}
	if err == nil {
		return
	}
	e := apierr.From(err)
	if info != nil {
		info.err = e
	}
	writeError(rec, bare, e)
}

// find returns the first route matching method and path. If none does but the
// path exists, allowed lists its methods and bare is that of the first of them.
func (rt *Router) find(method, path string) (found *route, vars map[string]string, allowed []string, bare bool) {
	methods := map[string]bool{}
	for _, r := range rt.routes {
		v, ok := r.match(path)
		if !ok {
			continue
		}
		if r.method == method || (method == http.MethodHead && r.method == http.MethodGet) {
			return r, v, nil, r.bare
		}
		if len(methods) == 0 {
			bare = r.bare
		}
		methods[r.method] = true
		if r.method == http.MethodGet {
			methods[http.MethodHead] = true
		}
	}
	return nil, nil, slices.Sorted(maps.Keys(methods)), bare
}

func (rt *route) serve(rec *recorder, r *http.Request) error {
	if rt.maxBody >= 0 {
		if r.ContentLength > rt.maxBody {
			return &http.MaxBytesError{Limit: rt.maxBody}
		}
		// The server's own writer, so that MaxBytesReader can tell it to close
		// the connection.
		r.Body = http.MaxBytesReader(rec.ResponseWriter, r.Body, rt.maxBody)
	}
	return rt.handler(rec, r)
}

type segmentKind int

// In order of precedence.
const (
	literal  segmentKind = iota
	affixed              // {name}.ext
	variable             // {name}
	rest                 // {name=**}
)

type segment struct {
	kind                 segmentKind
	text, prefix, suffix string // text is the literal or the variable name
}

type route struct {
	method, pattern string
	verb            string
	segments        []segment
	// Set by Router.Handle.
	handler HandlerFunc
	bare    bool
	maxBody int64
}

func parsePattern(method, pattern string) route {
	if !strings.HasPrefix(pattern, "/") {
		panic("pattern must start with /: " + pattern)
	}
	rt := route{method: method, pattern: pattern}
	parts := strings.Split(pattern[1:], "/")
	last := parts[len(parts)-1]
	if i := strings.LastIndexByte(last, ':'); i > strings.LastIndexByte(last, '}') {
		parts[len(parts)-1], rt.verb = last[:i], last[i+1:]
	}
	for i, p := range parts {
		open, end := strings.IndexByte(p, '{'), strings.IndexByte(p, '}')
		if open < 0 && end < 0 {
			rt.segments = append(rt.segments, segment{kind: literal, text: p})
			continue
		}
		if open < 0 || end < open || strings.ContainsAny(p[end+1:], "{}") {
			panic("malformed variable in pattern: " + pattern)
		}
		s := segment{kind: variable, text: p[open+1 : end], prefix: p[:open], suffix: p[end+1:]}
		if name, ok := strings.CutSuffix(s.text, "=**"); ok {
			if i != len(parts)-1 || s.prefix+s.suffix+rt.verb != "" {
				panic("{x=**} must end the pattern: " + pattern)
			}
			s.kind, s.text = rest, name
		} else if s.prefix+s.suffix != "" {
			s.kind = affixed
		}
		rt.segments = append(rt.segments, s)
	}
	return rt
}

// match matches an escaped URL path and returns the variables.
func (rt *route) match(path string) (map[string]string, bool) {
	if !strings.HasPrefix(path, "/") {
		return nil, false
	}
	parts := strings.Split(path[1:], "/")
	if rt.verb != "" {
		last, ok := strings.CutSuffix(parts[len(parts)-1], ":"+rt.verb)
		if !ok {
			return nil, false
		}
		parts[len(parts)-1] = last
	}
	vars := map[string]string{}
	for i, s := range rt.segments {
		if i >= len(parts) {
			return nil, false
		}
		if s.kind == rest {
			v, err := url.PathUnescape(strings.Join(parts[i:], "/"))
			vars[s.text] = v
			return vars, err == nil
		}
		v, err := url.PathUnescape(parts[i])
		if err != nil {
			return nil, false
		}
		if s.kind == literal {
			// An unescaped colon is a verb separator, never part of a name.
			if v != s.text || strings.Contains(parts[i], ":") {
				return nil, false
			}
			continue
		}
		v, okPrefix := strings.CutPrefix(v, s.prefix)
		v, okSuffix := strings.CutSuffix(v, s.suffix)
		if !okPrefix || !okSuffix || v == "" || !utf8.ValidString(v) ||
			strings.Contains(v, "/") || strings.Contains(parts[i], ":") {
			return nil, false
		}
		vars[s.text] = v
	}
	return vars, len(parts) == len(rt.segments)
}

// compareRoutes puts the more specific route first. Between equals, an explicit
// HEAD route comes before the GET route that would also answer HEAD.
func compareRoutes(a, b *route) int {
	if c := slices.CompareFunc(a.segments, b.segments, func(x, y segment) int { return int(x.kind) - int(y.kind) }); c != 0 {
		return c
	}
	switch {
	case a.method == b.method:
		return 0
	case a.method == http.MethodHead:
		return -1
	case b.method == http.MethodHead:
		return 1
	}
	return 0
}

// sameRoute reports whether two routes match exactly the same requests.
func sameRoute(a, b *route) bool {
	return a.method == b.method && a.verb == b.verb && slices.EqualFunc(a.segments, b.segments, func(x, y segment) bool {
		return x.kind == y.kind && x.prefix == y.prefix && x.suffix == y.suffix && (x.kind != literal || x.text == y.text)
	})
}
