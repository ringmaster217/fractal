package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// echo answers with the pattern that matched and the named path values.
func echo(names ...string) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		out := r.Pattern
		for _, name := range names {
			out += " " + name + "=" + r.PathValue(name)
		}
		_, err := io.WriteString(w, out)
		return err
	}
}

func serve(t *testing.T, h http.Handler, method, target string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, body))
	return rec
}

func TestRouting(t *testing.T) {
	rt := NewRouter()
	// Registered least specific first, so that order cannot be what decides.
	for _, p := range []struct {
		pattern string
		names   []string
	}{
		{"/v1/movies/{movie}/dash/{path=**}", []string{"movie", "path"}},
		{"/v1/movies/{movie}/dash/manifest.mpd", []string{"movie"}},
		{"/v1/movies/{movie}/dash/subtitles/{subtitle}.vtt", []string{"subtitle"}},
		{"/v1/movies/{movie}/trickplay/{width}/sheet-{index}.jpg", []string{"width", "index"}},
		{"/v1/movies/{movie}", []string{"movie"}},
		{"/v1/movies/{movie}:transcode", []string{"movie"}},
		{"/v1/movies:transcode", nil},
		{"/v1/movies:batchGet", nil},
		{"/v1/movies", nil},
		{"/v1:search", nil},
		{"/v1/users/{user}", []string{"user"}},
		{"/v1/users/me", nil},
		{"/v1/users/{user}/watchStates/{item}", []string{"item"}},
		{"/v1/users/{user}/watchStates/{item}:markPlayed", []string{"item"}},
		{"/v1/users/{user}/watchStates:markPlayed", []string{"user"}},
		{"/v1/transcodeJobs/{job}/tasks/{task}/output/{path=**}", []string{"path"}},
		{"/v1/transcodeJobs/{job}/tasks/{task}/output:finalize", []string{"task"}},
	} {
		rt.Handle("GET", p.pattern, echo(p.names...))
	}
	for target, want := range map[string]string{
		"/v1:search":                             "/v1:search",
		"/v1/movies":                             "/v1/movies",
		"/v1/movies:batchGet":                    "/v1/movies:batchGet",
		"/v1/movies:transcode":                   "/v1/movies:transcode",
		"/v1/movies/m_1":                         "/v1/movies/{movie} movie=m_1",
		"/v1/movies/m%5F1":                       "/v1/movies/{movie} movie=m_1",
		"/v1/movies/m%3A1":                       "/v1/movies/{movie} movie=m:1",
		"/v1/movies/m_1:transcode":               "/v1/movies/{movie}:transcode movie=m_1",
		"/v1/movies/m/dash/manifest.mpd":         "/v1/movies/{movie}/dash/manifest.mpd movie=m",
		"/v1/movies/m/dash/720p/seg-1.m4s":       "/v1/movies/{movie}/dash/{path=**} movie=m path=720p/seg-1.m4s",
		"/v1/movies/m/dash/":                     "/v1/movies/{movie}/dash/{path=**} movie=m path=",
		"/v1/movies/m/dash/subtitles/sub_1.vtt":  "/v1/movies/{movie}/dash/subtitles/{subtitle}.vtt subtitle=sub_1",
		"/v1/movies/m/dash/subtitles/.vtt":       "/v1/movies/{movie}/dash/{path=**} movie=m path=subtitles/.vtt",
		"/v1/movies/m/trickplay/320/sheet-0.jpg": "/v1/movies/{movie}/trickplay/{width}/sheet-{index}.jpg width=320 index=0",
		// Nothing is cleaned or redirected: the handler must see and refuse it.
		"/v1/movies/m/dash/a/../x":                    "/v1/movies/{movie}/dash/{path=**} movie=m path=a/../x",
		"/v1/movies/m/dash/%2e%2e/x":                  "/v1/movies/{movie}/dash/{path=**} movie=m path=../x",
		"/v1/movies/m/dash/..%2F..%2Fx":               "/v1/movies/{movie}/dash/{path=**} movie=m path=../../x",
		"/v1/movies/m/dash//etc/passwd":               "/v1/movies/{movie}/dash/{path=**} movie=m path=/etc/passwd",
		"/v1/users/me":                                "/v1/users/me",
		"/v1/users/u_1":                               "/v1/users/{user} user=u_1",
		"/v1/users/me/watchStates/m_1":                "/v1/users/{user}/watchStates/{item} item=m_1",
		"/v1/users/me/watchStates:markPlayed":         "/v1/users/{user}/watchStates:markPlayed user=me",
		"/v1/users/me/watchStates/m_1:markPlayed":     "/v1/users/{user}/watchStates/{item}:markPlayed item=m_1",
		"/v1/transcodeJobs/j/tasks/t/output:finalize": "/v1/transcodeJobs/{job}/tasks/{task}/output:finalize task=t",
		"/v1/transcodeJobs/j/tasks/t/output/a/b.m4s":  "/v1/transcodeJobs/{job}/tasks/{task}/output/{path=**} path=a/b.m4s",

		// Not found.
		"/v1/movies:bogus":         "",
		"/v1/movies/m_1:bogus":     "",
		"/v1/movies/":              "",
		"/v1/movies/a%2Fb":         "",
		"/v1/movies/%ff":           "",
		"/v1/movies/m/dash":        "",
		"/v1//movies":              "",
		"/v1/users/me/watchStates": "",
	} {
		rec := serve(t, rt, "GET", target, nil)
		got := rec.Body.String()
		if want == "" {
			if rec.Code != 404 || !strings.Contains(got, `"status":"NOT_FOUND"`) {
				t.Errorf("%s: %d %s, want 404", target, rec.Code, got)
			}
		} else if rec.Code != 200 || got != "GET "+want {
			t.Errorf("%s: %d %q, want %q", target, rec.Code, got, want)
		}
	}
}

func TestMethods(t *testing.T) {
	rt := NewRouter()
	rt.Handle("GET", "/v1/users/me", echo())
	rt.Handle("PATCH", "/v1/users/{user}", echo("user"))
	rt.Handle("GET", "/v1/a", echo())
	rt.Handle("HEAD", "/v1/a", echo())

	// A method the literal route lacks falls to the next that matches.
	if rec := serve(t, rt, "PATCH", "/v1/users/me", nil); rec.Body.String() != "PATCH /v1/users/{user} user=me" {
		t.Errorf("PATCH me: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(t, rt, "HEAD", "/v1/users/me", nil); rec.Code != 200 || rec.Body.String() != "GET /v1/users/me" {
		t.Errorf("HEAD: %d %s", rec.Code, rec.Body)
	}
	// An explicit HEAD route wins, whichever was registered first.
	if rec := serve(t, rt, "HEAD", "/v1/a", nil); rec.Body.String() != "HEAD /v1/a" {
		t.Errorf("explicit HEAD: %d %s", rec.Code, rec.Body)
	}
	rec := serve(t, rt, "POST", "/v1/users/me", nil)
	if rec.Code != 405 || rec.Header().Get("Allow") != "GET, HEAD, PATCH" || !strings.Contains(rec.Body.String(), `"status":"UNIMPLEMENTED"`) {
		t.Errorf("POST: %d %q %s", rec.Code, rec.Header().Get("Allow"), rec.Body)
	}
}

func TestHandlePanics(t *testing.T) {
	for name, patterns := range map[string][]string{
		"duplicate":        {"/v1/a/{x}", "/v1/a/{y}"},
		"duplicate verb":   {"/v1/a:go", "/v1/a:go"},
		"no slash":         {"v1/a"},
		"rest not last":    {"/v1/{p=**}/a"},
		"rest with verb":   {"/v1/{p=**}:go"},
		"rest with suffix": {"/v1/{p=**}.x"},
		"unclosed":         {"/v1/{a"},
		"unopened":         {"/v1/a}"},
		"two in a segment": {"/v1/{a}-{b}"},
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			rt := NewRouter()
			for _, p := range patterns {
				rt.Handle("GET", p, echo())
			}
		})
	}
	// These differ, so both may be registered.
	rt := NewRouter()
	for _, p := range []string{"/v1/a/{x}", "/v1/a/{x}:go", "/v1/a/{x}.vtt", "/v1/a/{x}.jpg", "/v1/a/b"} {
		rt.Handle("GET", p, echo())
	}
	rt.Handle("POST", "/v1/a/{x}", echo())
}

func TestBodyLimit(t *testing.T) {
	read := func(w http.ResponseWriter, r *http.Request) error {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	rt := NewRouter()
	rt.Handle("POST", "/v1/default", read)
	rt.Handle("POST", "/v1/small", read, MaxBody(4))
	rt.Handle("POST", "/v1/bare", read, MaxBody(4), Bare())
	rt.Handle("POST", "/v1/unlimited", read, MaxBody(-1))

	big := strings.Repeat("x", DefaultMaxBody+1)
	for _, tt := range []struct {
		target, body string
		status       int
	}{
		{"/v1/small", "1234", 200},
		{"/v1/small", "12345", 413},
		{"/v1/bare", "12345", 413},
		{"/v1/default", big[1:], 200},
		{"/v1/default", big, 413},
		{"/v1/unlimited", big, 200},
	} {
		for _, known := range []bool{true, false} {
			var body io.Reader = strings.NewReader(tt.body)
			if !known {
				body = io.MultiReader(body) // hides the length
			}
			rec := serve(t, rt, "POST", tt.target, body)
			if rec.Code != tt.status {
				t.Errorf("%s, %d bytes, known %v: %d", tt.target, len(tt.body), known, rec.Code)
			}
			if tt.target == "/v1/bare" && rec.Body.Len() != 0 {
				t.Errorf("bare body: %s", rec.Body)
			}
		}
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestUnary(t *testing.T) {
	rt := NewRouter()
	var got *fractalv1.AutoAlignSubtitleTrackRequest
	rt.Handle("POST", "/v1/align", Unary(WholeBody, func(_ *http.Request, req *fractalv1.AutoAlignSubtitleTrackRequest) (*emptypb.Empty, error) {
		got = req
		return &emptypb.Empty{}, nil
	}))
	var markers *fractalv1.Library
	keep := func(_ *http.Request, req *fractalv1.UpdateLibraryRequest) (*emptypb.Empty, error) {
		markers = req.Library
		return &emptypb.Empty{}, nil
	}
	rt.Handle("POST", "/v1/worker", Unary("library", keep, KeepOutputOnly()))
	rt.Handle("POST", "/v1/user", Unary("library", keep))

	// An empty body is fine, and the query fills what it names.
	rec := serve(t, rt, "POST", "/v1/align?apply=true&searchWindow=5s&min_confidence=0.5", nil)
	if rec.Code != 200 || !got.Apply || got.SearchWindow.Seconds != 5 || got.GetMinConfidence() != 0.5 {
		t.Errorf("%d %s %v", rec.Code, rec.Body, got)
	}
	// A client whose body cannot be read is at fault, not the server.
	if rec := serve(t, rt, "POST", "/v1/align", failingReader{}); rec.Code != 400 {
		t.Errorf("read error: %d %s", rec.Code, rec.Body)
	}
	for target, want := range map[string]int32{"/v1/worker": 9, "/v1/user": 0} {
		if rec := serve(t, rt, "POST", target, strings.NewReader(`{"itemCount":9}`)); rec.Code != 200 || markers.ItemCount != want {
			t.Errorf("%s: %d, itemCount %d, want %d", target, rec.Code, markers.ItemCount, want)
		}
	}
	// The resource is never nil.
	if serve(t, rt, "POST", "/v1/user", nil); markers == nil {
		t.Error("nil resource")
	}

	defer func() {
		if recover() == nil {
			t.Error("no panic for a body naming no message field")
		}
	}()
	Unary("validate_only", keep)
}

func TestBindQuery(t *testing.T) {
	bind := func(query string) (*fractalv1.SearchRequest, error) {
		req := &fractalv1.SearchRequest{}
		return req, BindQuery(httptest.NewRequestWithContext(t.Context(), "GET", "/v1:search?"+query, nil), req)
	}
	req, err := bind("query=a,b&types=MOVIE,TV_SHOW&types=PERSON&includeUserState=false&max_per_type=3&fields=x")
	if err != nil {
		t.Fatal(err)
	}
	if req.Query != "a,b" || len(req.Types) != 3 || req.IncludeUserState == nil || *req.IncludeUserState || req.MaxPerType != 3 {
		t.Errorf("%v", req)
	}
	for _, query := range []string{
		"types=NOPE", "view=NOPE", "maxPerType=x", "maxPerType=9999999999", "nope=1", "query=a&query=b",
		"pageSize=1&page_size=2", "fields=a&fields=b", "%ff=1", "query=%zz",
	} {
		_, err := bind(query)
		if err == nil || apierr.From(err).HTTPStatus() != 400 {
			t.Errorf("%s: %v", query, err)
		}
	}
}

func TestErrorReplacesResponseHeaders(t *testing.T) {
	rt := NewRouter()
	rt.Handle("GET", "/v1/a", func(w http.ResponseWriter, _ *http.Request) error {
		h := w.Header()
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("ETag", `"x"`)
		h.Set("Last-Modified", "Thu, 01 Jan 2026 00:00:00 GMT")
		h.Set("Content-Type", "video/mp4")
		h.Set("Content-Range", "bytes */10")
		return apierr.Status(http.StatusRequestedRangeNotSatisfiable)
	}, Bare())
	rt.Handle("GET", "/v1/b", func(http.ResponseWriter, *http.Request) error { return apierr.Unauthenticated("who") })
	rt.Handle("GET", "/v1/c", func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = io.WriteString(w, "partial")
		return apierr.NotFound("too late")
	})

	rec := serve(t, rt, "GET", "/v1/a", nil)
	h := rec.Header()
	if rec.Code != 416 || h.Get("Cache-Control") != "no-store" || h.Get("ETag") != "" || h.Get("Last-Modified") != "" ||
		h.Get("Content-Type") != "" || h.Get("Content-Range") != "bytes */10" || h.Get("Content-Length") != "0" {
		t.Errorf("%d %v", rec.Code, h)
	}
	rec = serve(t, rt, "GET", "/v1/b", nil)
	if want := `{"error":{"code":401,"message":"who","status":"UNAUTHENTICATED"}}`; rec.Code != 401 ||
		rec.Body.String() != want || rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("%d %s %v", rec.Code, rec.Body, rec.Header())
	}
	// Nothing is added once the response has started.
	if rec := serve(t, rt, "GET", "/v1/c", nil); rec.Code != 200 || rec.Body.String() != "partial" {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

// Multipart and streaming handlers use the pieces of Unary themselves.
func TestPlainHandlerHelpers(t *testing.T) {
	rt := NewRouter()
	rt.Handle("POST", "/v1/libraries", func(w http.ResponseWriter, r *http.Request) error {
		req := &fractalv1.CreateLibraryRequest{Library: &fractalv1.Library{}}
		if err := DecodeBody(r, req.Library); err != nil {
			return err
		}
		if err := BindQuery(r, req); err != nil {
			return err
		}
		req.Library.Id = req.Id
		return WriteJSON(w, http.StatusCreated, req.Library)
	})
	rec := serve(t, rt, "POST", "/v1/libraries?id=a", strings.NewReader(`{"displayName":"A","itemCount":9}`))
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"id":"a"`) || !strings.Contains(rec.Body.String(), `"itemCount":0`) {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
