package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	index = "<!doctype html><title>Fractal</title>"
	html  = "text/html; charset=utf-8"

	forever    = "public, max-age=31536000, immutable"
	revalidate = "no-cache"
)

var build = fstest.MapFS{
	".gitkeep":         {},
	"index.html":       {Data: []byte(index)},
	"main-KIQ2SGRN.js": {Data: []byte("main()")},
	"favicon.ico":      {Data: []byte{0, 0, 1, 0}},
	"media/logo.svg":   {Data: []byte("<svg/>")},
}

func request(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, nil))
	return rec
}

func TestFiles(t *testing.T) {
	tests := []struct {
		path, body, contentType, cache string
	}{
		{"/", index, html, revalidate},
		{"/index.html", index, html, revalidate},
		{"/some/deep/link", index, html, revalidate},
		{"/media", index, html, revalidate},
		{"/main-KIQ2SGRN.js", "main()", "text/javascript; charset=utf-8", forever},
		{"/media/logo.svg", "<svg/>", "image/svg+xml", revalidate},
	}
	h := newHandler(build)
	for _, tt := range tests {
		rec := request(t, h, http.MethodGet, tt.path)
		if rec.Code != http.StatusOK || rec.Body.String() != tt.body {
			t.Errorf("%s: %d %q", tt.path, rec.Code, rec.Body)
		}
		for header, want := range map[string]string{
			"Content-Type":           tt.contentType,
			"Cache-Control":          tt.cache,
			"X-Content-Type-Options": "nosniff",
		} {
			if got := rec.Header().Get(header); got != want {
				t.Errorf("%s: %s = %q, want %q", tt.path, header, got, want)
			}
		}
	}
}

func TestNotFound(t *testing.T) {
	h := newHandler(build)
	for _, path := range []string{"/missing.js", "/media/missing.png", "/.gitkeep", "/.env", "/media/.hidden"} {
		rec := request(t, h, http.MethodGet, path)
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Fractal") {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
	}
}

func TestTraversalStaysInside(t *testing.T) {
	h := newHandler(build)
	for _, path := range []string{"/../main-KIQ2SGRN.js", "/a/%2e%2e/%2e%2e/main-KIQ2SGRN.js"} {
		rec := request(t, h, http.MethodGet, path)
		if rec.Code != http.StatusOK || rec.Body.String() != "main()" {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
	}
}

func TestMethodNotAllowed(t *testing.T) {
	rec := request(t, newHandler(build), http.MethodPost, "/")
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("%d, Allow = %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestNotBuilt(t *testing.T) {
	h := newHandler(fstest.MapFS{".gitkeep": {}})
	for _, path := range []string{"/", "/some/deep/link"} {
		rec := request(t, h, http.MethodGet, path)
		if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "make build") {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
	}
}

// The embedded directory may or may not hold a web build when tests run.
func TestEmbedded(t *testing.T) {
	want := http.StatusNotFound
	if Built() {
		want = http.StatusOK
	}
	if rec := request(t, Handler(), http.MethodGet, "/"); rec.Code != want {
		t.Errorf("Built() = %v but / gave %d", Built(), rec.Code)
	}
}
