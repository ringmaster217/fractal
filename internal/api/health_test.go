package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

func (e *authEnv) health(token string) *fractalv1.Health {
	e.t.Helper()
	return decode(e, e.get("/v1/health", token), &fractalv1.Health{})
}

// checks is a report as "name=STATUS ...".
func checks(list []*fractalv1.HealthCheck) string {
	var out []string
	for _, c := range list {
		out = append(out, c.Name+"="+c.Status.String())
	}
	return strings.Join(out, " ")
}

func TestHealth(t *testing.T) {
	e := newPlayEnv(t)
	e.location("ssd", 1<<40)
	got := e.health(e.token)
	if got.Status != fractalv1.HealthCheck_OK ||
		checks(got.Checks) != "database=OK migrations=OK storage:ssd=OK imageCache=OK" ||
		got.Checks[2].GetAvailableBytes() != 1<<40 || got.DatabaseLatency == nil || got.OnlineWorkerCount != 0 ||
		got.OfflineWorkerCount != 0 || len(got.QueueDepths) != 0 || got.ActivePlaybackSessionCount != 0 || got.EventConnectionCount != 0 {
		t.Fatalf("idle: %v", got)
	}

	// Every figure.
	e.job("/v1/transcodeJobs", fmt.Sprintf(`{"movieId":%q,"profileIds":["720p-h264","aac-stereo"],"includeTrickplay":true,"includeMarkerDetection":false}`, e.arrival))
	queued := e.health(e.token).QueueDepths
	if len(queued) == 0 {
		t.Fatal("nothing queued")
	}
	total := 0
	for _, q := range queued {
		total += int(q.TaskCount)
		if q.SchedulingReason == "" || q.Type == fractalv1.TranscodeTask_TYPE_UNSPECIFIED {
			t.Errorf("queue: %v", q)
		}
	}
	if total != 4 { // a video, two audio and the trickplay
		t.Errorf("queued: %v", queued)
	}
	agent := decode(e.authEnv, e.post("/v1/workers:register", "", registration(e.persistent(e.token, "box"), software)),
		&fractalv1.RegisterWorkerResponse{})
	e.heartbeat(agent)
	e.persistent(e.token, "away")
	e.create(e.token, e.arrival, "tv")
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	c, _ := subscribe(t, srv, "topics=libraries", e.token)
	c.expect("ACK", "")

	got = e.health(e.token)
	if got.OnlineWorkerCount != 1 || got.OfflineWorkerCount != 1 || got.ActivePlaybackSessionCount != 1 ||
		got.EventConnectionCount != 1 {
		t.Errorf("busy: %v", got)
	}
}

func TestHealthFailures(t *testing.T) {
	e := newPlayEnv(t)

	// A drive that is not there.
	e.location("ssd", 1<<40)
	e.disks.state["tape"] = fractalv1.StorageLocation_UNREACHABLE
	e.location("tape", 0)
	e.disks.state["slow"] = fractalv1.StorageLocation_DEGRADED
	e.location("slow", 1)
	got := e.health(e.token)
	if got.Status != fractalv1.HealthCheck_FAILED ||
		checks(got.Checks) != "database=OK migrations=OK storage:slow=DEGRADED storage:ssd=OK storage:tape=FAILED imageCache=OK" {
		t.Errorf("storage: %v", got)
	}
	e.status(e.del("/v1/storageLocations/tape", e.token), 200)
	if got = e.health(e.token); got.Status != fractalv1.HealthCheck_DEGRADED {
		t.Errorf("degraded: %v", got)
	}
	e.status(e.get("/readyz", ""), 200)

	// An image cache that cannot be written: a file is in the way.
	blocked := filepath.Join(e.root, "blocked")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e.status(e.patchSettings(e.token, "imageCache.path", fmt.Sprintf(`{"imageCache":{"path":%q}}`, filepath.Join(blocked, "images"))), 200)
	got = e.health(e.token)
	if got.Status != fractalv1.HealthCheck_FAILED || !strings.HasSuffix(checks(got.Checks), "imageCache=FAILED") {
		t.Errorf("image cache: %v", got)
	}
	r := e.get("/readyz", "")
	if r.Code != http.StatusServiceUnavailable || strings.Contains(r.body(), blocked) {
		t.Errorf("readyz: %d %s", r.Code, r.body())
	}

	// Only for those who run the server.
	e.createUser(e.token, "mary", "MEMBER")
	e.errStatus(e.get("/v1/health", e.signInAs("mary").AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/health", ""), 401, "UNAUTHENTICATED")
}

// The database and start-up cannot be broken under a running server and still
// sign its administrator in, so these are reported from stand-ins.
func TestHealthOfDatabaseAndStartup(t *testing.T) {
	for name, c := range map[string]struct {
		db      *fakeDatabase
		startup error
		want    string
		status  fractalv1.HealthCheck_Status
	}{
		"unreachable": {
			&fakeDatabase{ping: errors.New("gone"), status: migrated}, nil,
			"database=FAILED migrations=OK operations=OK", fractalv1.HealthCheck_FAILED,
		},
		"migrating": {
			&fakeDatabase{status: store.MigrationStatus{Applied: 3, Total: 5}}, nil,
			"database=OK migrations=RUNNING", fractalv1.HealthCheck_RUNNING,
		},
		"migration failed": {
			&fakeDatabase{status: store.MigrationStatus{Failed: true}}, nil,
			"database=OK migrations=FAILED", fractalv1.HealthCheck_FAILED,
		},
		"recovery failed": {
			&fakeDatabase{status: migrated}, errors.New("broken"),
			"database=OK migrations=OK operations=FAILED", fractalv1.HealthCheck_FAILED,
		},
	} {
		rd := NewReadiness(c.db, nil)
		rd.Starting("operations")(c.startup)
		got := health(t.Context(), Options{Readiness: rd})
		if checks(got.Checks) != c.want || got.Status != c.status {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestHealthzTouchesNothing(t *testing.T) {
	// A server whose database fails every time it is asked.
	db := &fakeDatabase{ping: errors.New("gone")}
	rd := NewReadiness(db, nil)
	rd.Register(nil) // calling it would panic
	h := Root(Options{Readiness: rd}, NewRouter())
	if w := serveRequest(t, h, "GET", "/healthz"); w.Code != http.StatusOK || w.Body.String() != "ok" {
		t.Errorf("healthz: %d %s", w.Code, w.Body)
	}
}
