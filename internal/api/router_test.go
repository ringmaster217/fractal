package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

const uiMarker = "the web app"

func request(t *testing.T, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, uiMarker)
	})
	rec := httptest.NewRecorder()
	NewHandler(Options{UI: ui}).ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), method, target, nil))
	return rec
}

func TestHealthz(t *testing.T) {
	// A real server, so that HEAD is answered as it would be on the wire.
	srv := httptest.NewServer(NewHandler(Options{UI: http.NotFoundHandler()}))
	defer srv.Close()

	for method, wantBody := range map[string]string{http.MethodGet: "ok", http.MethodHead: ""} {
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != http.StatusOK || string(body) != wantBody {
			t.Errorf("%s: %d %q", method, res.StatusCode, body)
		}
		if got := res.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
			t.Errorf("%s: Content-Type = %q", method, got)
		}
		if got := res.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q", method, got)
		}
	}
}

func TestHealthzMethodNotAllowed(t *testing.T) {
	rec := request(t, http.MethodPost, "/healthz")
	if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("%d, Allow = %q", rec.Code, rec.Header().Get("Allow"))
	}
}

func TestReservedPathsDoNotReachUI(t *testing.T) {
	for _, path := range []string{"/v1", "/v1/", "/v1:search", "/v1/serverInfo", "/readyz", "/readyz/x", "/healthz/", "/healthz/x"} {
		rec := request(t, http.MethodGet, path)
		if rec.Code != http.StatusNotFound || rec.Body.String() == uiMarker {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
	}
}

func TestOtherPathsReachUI(t *testing.T) {
	for _, path := range []string{"/", "/movies/m_1", "/v1x", "/main.js"} {
		if rec := request(t, http.MethodGet, path); rec.Body.String() != uiMarker {
			t.Errorf("%s: %d %q", path, rec.Code, rec.Body)
		}
	}
}
