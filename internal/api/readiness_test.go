package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/emptypb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

type fakeDatabase struct {
	ping   error
	status store.MigrationStatus
}

func (d *fakeDatabase) Ping(context.Context) error       { return d.ping }
func (d *fakeDatabase) Migration() store.MigrationStatus { return d.status }

var migrated = store.MigrationStatus{Applied: 5, Total: 5, Done: true}

func serveRequest(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, target, nil))
	return w
}

// summary is the report as "ready name=STATUS(detail) ...".
func summary(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	report := &fractalv1.Readiness{}
	if err := protojson.Unmarshal(w.Body.Bytes(), report); err != nil {
		t.Fatalf("%q: %v", w.Body, err)
	}
	want := http.StatusServiceUnavailable
	out := []string{"unready"}
	if report.Ready {
		want, out[0] = http.StatusOK, "ready"
	}
	if w.Code != want {
		t.Errorf("status = %d for %s", w.Code, w.Body)
	}
	for _, c := range report.Checks {
		s := c.Name + "=" + c.Status.String()
		if c.Detail != "" {
			s += "(" + c.Detail + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

func TestReadiness(t *testing.T) {
	component := func(status fractalv1.HealthCheck_Status) []*fractalv1.HealthCheck {
		return []*fractalv1.HealthCheck{{Name: "storage:ssd", Status: status}}
	}
	for _, test := range []struct {
		name   string
		db     fakeDatabase
		checks []*fractalv1.HealthCheck // what a registered check reports
		want   string
		called bool
	}{
		{
			name: "migrating",
			db:   fakeDatabase{status: store.MigrationStatus{Applied: 3, Total: 5}},
			want: "unready database=OK migrations=RUNNING(3 of 5)",
		},
		{
			name: "migration failed",
			db:   fakeDatabase{status: store.MigrationStatus{Applied: 3, Total: 5, Failed: true}},
			want: "unready database=OK migrations=FAILED",
		},
		{
			name:   "ready",
			db:     fakeDatabase{status: migrated},
			checks: component(fractalv1.HealthCheck_OK),
			want:   "ready database=OK migrations=OK storage:ssd=OK",
			called: true,
		},
		{
			name:   "degraded",
			db:     fakeDatabase{status: migrated},
			checks: component(fractalv1.HealthCheck_DEGRADED),
			want:   "ready database=OK migrations=OK storage:ssd=DEGRADED",
			called: true,
		},
		{
			name:   "failed check",
			db:     fakeDatabase{status: migrated},
			checks: component(fractalv1.HealthCheck_FAILED),
			want:   "unready database=OK migrations=OK storage:ssd=FAILED",
			called: true,
		},
		{
			name:   "unspecified check",
			db:     fakeDatabase{status: migrated},
			checks: component(fractalv1.HealthCheck_STATUS_UNSPECIFIED),
			want:   "unready database=OK migrations=OK storage:ssd=STATUS_UNSPECIFIED",
			called: true,
		},
		{
			name:   "database down",
			db:     fakeDatabase{status: migrated, ping: errors.New("disk /secret/path is gone")},
			want:   "unready database=FAILED migrations=OK",
			called: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var log bytes.Buffer
			rd := NewReadiness(&test.db, slog.New(slog.NewTextHandler(&log, nil)))
			called := false
			rd.Register(func(ctx context.Context) []*fractalv1.HealthCheck {
				called = true
				if _, ok := ctx.Deadline(); !ok {
					t.Error("check has no deadline")
				}
				return test.checks
			})
			w := serveRequest(t, Root(Options{Readiness: rd}, NewRouter()), "GET", "/readyz")
			if got := summary(t, w); got != test.want {
				t.Errorf("got  %s\nwant %s", got, test.want)
			}
			if called != test.called {
				t.Errorf("registered check called = %t", called)
			}
			if strings.Contains(w.Body.String(), "secret") {
				t.Errorf("the response leaks the error: %s", w.Body)
			}
			if failed := test.db.ping != nil; failed != strings.Contains(log.String(), "/secret/path") {
				t.Errorf("log = %q", log.String())
			}
			for name, want := range map[string]string{
				"Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store", "X-Content-Type-Options": "nosniff",
			} {
				if got := w.Header().Get(name); got != want {
					t.Errorf("%s = %q", name, got)
				}
			}
		})
	}
}

func TestReadinessRoute(t *testing.T) {
	rd := NewReadiness(&fakeDatabase{status: migrated}, nil)
	var log bytes.Buffer
	ui := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := Root(Options{Readiness: rd, UI: ui, Log: slog.New(slog.NewTextHandler(&log, nil))}, NewRouter())

	if w := serveRequest(t, h, "HEAD", "/readyz"); w.Code != http.StatusOK {
		t.Errorf("HEAD = %d", w.Code)
	}
	w := serveRequest(t, h, "POST", "/readyz")
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("POST = %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}
	for _, path := range []string{"/readyz/", "/readyz/x"} {
		if w := serveRequest(t, h, "GET", path); w.Code != http.StatusNotFound {
			t.Errorf("%s = %d", path, w.Code)
		}
	}
	// Probes do not flood the log, whatever they are told.
	log.Reset()
	starting := Root(Options{Readiness: NewReadiness(&fakeDatabase{}, nil), Log: slog.New(slog.NewTextHandler(&log, nil))}, NewRouter())
	serveRequest(t, starting, "GET", "/readyz")
	serveRequest(t, starting, "GET", "/healthz")
	if log.Len() != 0 {
		t.Errorf("logged above Debug: %s", log.String())
	}
}

func TestStartingGate(t *testing.T) {
	db := &fakeDatabase{status: store.MigrationStatus{Total: 1}}
	rt := NewRouter()
	calls := 0
	serve := Unary(NoBody, func(*http.Request, *emptypb.Empty) (*emptypb.Empty, error) {
		calls++
		return &emptypb.Empty{}, nil
	})
	rt.Handle("GET", "/v1/things", serve)
	rt.Handle("GET", "/v1/bytes", serve, Bare())
	h := Root(Options{Readiness: NewReadiness(db, nil), CORSOrigins: []string{"*"}}, rt)

	w := serveRequest(t, h, "GET", "/v1/things")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"status":"UNAVAILABLE"`) {
		t.Errorf("starting: %d %s", w.Code, w.Body)
	}
	if w := serveRequest(t, h, "GET", "/v1/bytes"); w.Code != http.StatusServiceUnavailable || w.Body.Len() != 0 {
		t.Errorf("starting, bare: %d %q", w.Code, w.Body)
	}
	// Preflights are answered, or a browser could not read the 503.
	preflight := httptest.NewRequestWithContext(t.Context(), "OPTIONS", "/v1/things", nil)
	preflight.Header.Set("Origin", "http://example.com")
	preflight.Header.Set("Access-Control-Request-Method", "GET")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, preflight)
	if w.Code != http.StatusNoContent {
		t.Errorf("preflight = %d", w.Code)
	}
	if calls != 0 {
		t.Errorf("%d calls got through", calls)
	}

	db.status = migrated
	for _, path := range []string{"/v1/things", "/v1/bytes"} {
		if w := serveRequest(t, h, "GET", path); w.Code != http.StatusOK {
			t.Errorf("%s = %d", path, w.Code)
		}
	}
	if calls != 2 {
		t.Errorf("calls = %d", calls)
	}
}

func TestReadinessStarting(t *testing.T) {
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	rd := NewReadiness(&fakeDatabase{status: migrated}, logger)
	done := rd.Starting("operations")
	rt := NewRouter()
	rt.Handle("GET", "/v1/things", Unary(NoBody, func(*http.Request, *emptypb.Empty) (*emptypb.Empty, error) {
		return &emptypb.Empty{}, nil
	}))
	h := Root(Options{Readiness: rd}, rt)

	if got := summary(t, serveRequest(t, rd, "GET", "/readyz")); got != "unready database=OK migrations=OK operations=RUNNING" {
		t.Error(got)
	}
	if w := serveRequest(t, h, "GET", "/v1/things"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"status":"UNAVAILABLE"`) {
		t.Errorf("while starting: %d %s", w.Code, w.Body)
	}
	done(nil)
	if got := summary(t, serveRequest(t, rd, "GET", "/readyz")); got != "ready database=OK migrations=OK operations=OK" {
		t.Error(got)
	}
	if w := serveRequest(t, h, "GET", "/v1/things"); w.Code != http.StatusOK {
		t.Errorf("after: %d %s", w.Code, w.Body)
	}

	log.Reset()
	failing := NewReadiness(&fakeDatabase{status: migrated}, logger)
	failing.Starting("operations")(errors.New("disk on fire"))
	w := serveRequest(t, failing, "GET", "/readyz")
	if got := summary(t, w); got != "unready database=OK migrations=OK operations=FAILED" {
		t.Error(got)
	}
	if strings.Contains(w.Body.String(), "disk") || !strings.Contains(log.String(), "disk on fire") {
		t.Errorf("detail shown: %s; logged: %s", w.Body, log.String())
	}
	h = Root(Options{Readiness: failing}, rt)
	if w := serveRequest(t, h, "GET", "/v1/things"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("after a failed step: %d", w.Code)
	}
}

// With the real database, from before its migration to after it is closed.
func TestReadinessWithStore(t *testing.T) {
	db := storetest.Open(t)
	h := NewReadiness(db, nil)
	if got := summary(t, serveRequest(t, h, "GET", "/readyz")); got != "ready database=OK migrations=OK" {
		t.Error(got)
	}

	fresh, err := store.Open(t.Context(), t.TempDir()+"/fractal.db")
	if err != nil {
		t.Fatal(err)
	}
	h = NewReadiness(fresh, nil)
	if got := summary(t, serveRequest(t, h, "GET", "/readyz")); got != "unready database=OK migrations=RUNNING(0 of 0)" {
		t.Error(got)
	}
	if err := fresh.Close(); err != nil {
		t.Fatal(err)
	}
	w := serveRequest(t, h, "GET", "/readyz")
	if got := summary(t, w); !slices.Contains(strings.Split(got, " "), "database=FAILED") {
		t.Error(got)
	}
}
