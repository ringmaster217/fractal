package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The clock of the test server starts well before the real one, so that what
// NewWorkers took for its start is not after it.
func newWorkerEnv(t *testing.T) (*authEnv, string) {
	t.Helper()
	e := newAuthEnv(t, envOptions{})
	return e, e.setup().AccessToken
}

func (e *authEnv) pool(token, id, body string) *fractalv1.WorkerPool {
	e.t.Helper()
	return decode(e, e.post("/v1/workerPools?id="+id, token, body), &fractalv1.WorkerPool{})
}

func (e *authEnv) persistent(token, id string) string {
	e.t.Helper()
	out := decode(e, e.post("/v1/workers?id="+id, token, `{"workerClass":"PERSISTENT"}`), &fractalv1.CreatePersistentWorkerResponse{})
	return out.RegistrationToken
}

func registration(token, extra string) string {
	return fmt.Sprintf(`{"token":%q,"hostname":"box","maxConcurrentTasks":2%s}`, token, extra)
}

const nvenc = `,"capabilities":{"accelerators":[{"backend":"NVENC","name":"RTX","encodeCodecs":["h264","av1"],"maxSessions":8}],
	"videoEncoders":["libx264","h264_nvenc"],"audioEncoders":["aac"],"supportsRendition":true,"supportsTrickplay":true}`

func (e *authEnv) register(token, extra string) *fractalv1.RegisterWorkerResponse {
	e.t.Helper()
	return decode(e, e.post("/v1/workers:register", "", registration(token, extra)), &fractalv1.RegisterWorkerResponse{})
}

func (e *authEnv) heartbeat(r *fractalv1.RegisterWorkerResponse) *fractalv1.HeartbeatResponse {
	e.t.Helper()
	return decode(e, e.post("/v1/workers/"+r.Worker.Id+":heartbeat", r.WorkerToken, "{}"), &fractalv1.HeartbeatResponse{})
}

func (e *authEnv) worker(token, id string) *fractalv1.Worker {
	e.t.Helper()
	return decode(e, e.get("/v1/workers/"+id, token), &fractalv1.Worker{})
}

func (e *authEnv) sweep() {
	e.t.Helper()
	if err := e.workers.Sweep(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func TestPersistentWorker(t *testing.T) {
	e, admin := newWorkerEnv(t)
	reg := e.persistent(admin, "tower")
	if !strings.HasPrefix(reg, "wrt_") {
		t.Fatalf("token %q", reg)
	}
	if w := e.worker(admin, "tower"); w.State != fractalv1.Worker_OFFLINE || !w.Enabled || w.DisplayName != "tower" {
		t.Errorf("new: %v", w)
	}

	first := e.register(reg, nvenc)
	if first.Worker.State != fractalv1.Worker_REGISTERING || !strings.HasPrefix(first.WorkerToken, "wtk_") ||
		first.HeartbeatInterval.GetSeconds() != 15 || first.LeaseDuration.GetSeconds() != 60 || first.Worker.MaxConcurrentTasks != 2 {
		t.Errorf("registration: %v", first)
	}
	e.heartbeat(first)
	if w := e.worker(admin, "tower"); w.State != fractalv1.Worker_IDLE || w.Hostname != "box" || w.IpAddress != "192.0.2.1" ||
		len(w.Capabilities.GetAccelerators()) != 1 {
		t.Errorf("after a heartbeat: %v", w)
	}

	// One live registration at a time, unless it is taken over.
	e.errStatus(e.post("/v1/workers:register", "", registration(reg, "")), 409, "ALREADY_EXISTS")
	second := e.register(reg, `,"takeover":true`)
	e.errStatus(e.post("/v1/workers/tower:heartbeat", first.WorkerToken, "{}"), 401, "UNAUTHENTICATED")
	e.heartbeat(second)

	// One that stopped calling is taken over without asking.
	e.clock.Advance(time.Minute)
	e.sweep()
	if w := e.worker(admin, "tower"); w.State != fractalv1.Worker_OFFLINE {
		t.Errorf("quiet: %v", w.State)
	}
	third := e.register(reg, "")
	e.heartbeat(third)

	// The token is renewed once half spent, and the old one works until it ends.
	e.clock.Advance(31 * time.Minute)
	beat := e.heartbeat(third)
	if beat.WorkerToken == "" || beat.WorkerToken == third.WorkerToken {
		t.Fatalf("not rotated: %v", beat)
	}
	e.status(e.post("/v1/workers/tower:heartbeat", third.WorkerToken, "{}"), 200)
	e.clock.Advance(30 * time.Minute)
	e.errStatus(e.post("/v1/workers/tower:heartbeat", third.WorkerToken, "{}"), 401, "UNAUTHENTICATED")
	// Sessions live in admin tokens too: sign in again.
	admin = e.signInOK().AccessToken
	third.WorkerToken = beat.WorkerToken
	e.heartbeat(third)

	// Drain, by the worker itself, and resume.
	drained := decode(e, e.post("/v1/workers/tower:drain", third.WorkerToken, ""), &fractalv1.Worker{})
	if drained.State != fractalv1.Worker_DRAINING || !e.heartbeat(third).DrainRequested {
		t.Errorf("drain: %v", drained)
	}
	if got := decode(e, e.post("/v1/workers/tower:resume", admin, ""), &fractalv1.Worker{}); got.State != fractalv1.Worker_IDLE {
		t.Errorf("resume: %v", got.State)
	}

	// Disabled and renamed.
	got := decode(e, e.patch("/v1/workers/tower?updateMask=enabled,displayName,maxConcurrentTasks", admin,
		`{"enabled":false,"displayName":"Tower","maxConcurrentTasks":4}`), &fractalv1.Worker{})
	if got.State != fractalv1.Worker_DISABLED || got.DisplayName != "Tower" || got.MaxConcurrentTasks != 4 {
		t.Errorf("update: %v", got)
	}
	e.errField(e.patch("/v1/workers/tower?updateMask=maxConcurrentTasks", admin, `{"maxConcurrentTasks":100}`), "worker.maxConcurrentTasks")
	e.errStatus(e.del("/v1/workers/tower", admin), 400, "FAILED_PRECONDITION")

	// Deregistering leaves it offline.
	e.status(e.post("/v1/workers/tower:deregister", third.WorkerToken, ""), 200)
	e.errStatus(e.post("/v1/workers/tower:heartbeat", third.WorkerToken, "{}"), 401, "UNAUTHENTICATED")

	// A new registration token, with and without grace.
	rotated := decode(e, e.post("/v1/workers/tower:rotateRegistrationToken", admin, `{"graceSeconds":60}`),
		&fractalv1.RotateWorkerTokenResponse{})
	e.register(reg, `,"takeover":true`)
	e.clock.Advance(2 * time.Minute)
	e.errStatus(e.post("/v1/workers:register", "", registration(reg, "")), 401, "UNAUTHENTICATED")
	e.register(rotated.RegistrationToken, `,"takeover":true`)

	admin = e.signInOK().AccessToken
	e.status(e.do("DELETE", "/v1/workers/tower?force=true", admin, "", ""), 200)
	e.errStatus(e.get("/v1/workers/tower", admin), 404, "NOT_FOUND")
}

func TestWorkerPool(t *testing.T) {
	e, admin := newWorkerEnv(t)
	pool := e.pool(admin, "k8s", `{"displayName":"Cluster","maxWorkers":1,"defaultLabels":{"zone":"rack1"},"registrationTtl":"60s"}`)
	if !strings.HasPrefix(pool.EnrollmentToken, "wet_") || !strings.HasPrefix(pool.EnrollmentToken, pool.EnrollmentTokenPrefix) ||
		!pool.Enabled {
		t.Fatalf("pool: %v", pool)
	}
	if got := decode(e, e.get("/v1/workerPools/k8s", admin), &fractalv1.WorkerPool{}); got.EnrollmentToken != "" {
		t.Errorf("the token is shown again")
	}
	// An enrollment token is not a bearer token.
	e.errStatus(e.get("/v1/workerPools", pool.EnrollmentToken), 401, "UNAUTHENTICATED")

	w := e.register(pool.EnrollmentToken, nvenc+`,"requestId":"7b4e28ba-2fa1-11d2-883f-0016d3cca427"`)
	if !strings.HasPrefix(w.Worker.Id, "w_") || w.Worker.PoolId != "k8s" || w.Worker.Labels["zone"] != "rack1" ||
		w.Worker.DisplayName != "box" || !w.Worker.ExpireTime.AsTime().Equal(e.clock.Now().Add(time.Minute)) {
		t.Errorf("enrolled: %v", w.Worker)
	}
	if again := e.register(pool.EnrollmentToken, nvenc+`,"requestId":"7b4e28ba-2fa1-11d2-883f-0016d3cca427"`); again.Worker.Id != w.Worker.Id {
		t.Errorf("repeat: %v", again.Worker.Id)
	}
	e.errStatus(e.post("/v1/workers:register", "", registration(pool.EnrollmentToken, "")), 429, "RESOURCE_EXHAUSTED")
	e.heartbeat(w)

	listed := decode(e, e.get("/v1/workers?filter=state+%3D+IDLE+AND+capabilities.accelerators.backend+%3D+NVENC", admin),
		&fractalv1.ListWorkersResponse{})
	if listed.GetTotalSize() != 1 {
		t.Errorf("listed: %v", listed)
	}
	// A worker token is for the worker plane, and for its own worker.
	e.errStatus(e.get("/v1/workers", w.WorkerToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/workers/other:heartbeat", w.WorkerToken, "{}"), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/workers/other:drain", w.WorkerToken, ""), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/workers/"+w.Worker.Id+":heartbeat", admin, "{}"), 403, "PERMISSION_DENIED")

	caps := func(query string) *fractalv1.TranscodeCapabilities {
		t.Helper()
		return decode(e, e.get("/v1/transcodeCapabilities"+query, admin), &fractalv1.TranscodeCapabilities{})
	}
	online := caps("")
	if online.OnlineWorkerCount != 1 || online.OnlineTaskCapacity != 2 || len(online.Accelerators) != 1 ||
		online.Accelerators[0].Availability != fractalv1.TranscodeCapabilities_ONLINE || !online.SupportsTrickplay ||
		len(online.VideoEncoders) != 2 {
		t.Errorf("online: %v", online)
	}

	// Past its TTL the worker is gone, and the pool remembers.
	e.clock.Advance(2 * time.Minute)
	e.sweep()
	e.errStatus(e.get("/v1/workers/"+w.Worker.Id, admin), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/workers/"+w.Worker.Id+":heartbeat", w.WorkerToken, "{}"), 401, "UNAUTHENTICATED")
	stale := caps("")
	if stale.OnlineWorkerCount != 0 || len(stale.Accelerators) != 1 ||
		stale.Accelerators[0].Availability != fractalv1.TranscodeCapabilities_STALE ||
		len(stale.Accelerators[0].SourcePoolIds) != 1 || stale.Accelerators[0].LastSeenTime == nil ||
		stale.VideoEncoders[0].Availability != fractalv1.TranscodeCapabilities_STALE {
		t.Errorf("stale: %v", stale)
	}
	if got := caps("?availability=ONLINE"); len(got.Accelerators) != 0 || len(got.VideoEncoders) != 0 {
		t.Errorf("online only: %v", got)
	}
	got := decode(e, e.get("/v1/workerPools/k8s", admin), &fractalv1.WorkerPool{})
	if got.ActiveWorkerCount != 0 || got.LifetimeWorkerCount != 1 || got.LastKnownCapabilities == nil || got.LastEnrollmentTime == nil {
		t.Errorf("pool after: %v", got)
	}

	// Rotation.
	rotated := decode(e, e.post("/v1/workerPools/k8s:rotateEnrollmentToken", admin, `{"graceSeconds":30}`), &fractalv1.WorkerPool{})
	again := e.register(pool.EnrollmentToken, "")
	e.status(e.post("/v1/workers/"+again.Worker.Id+":deregister", again.WorkerToken, ""), 200)
	e.clock.Advance(time.Minute)
	e.errStatus(e.post("/v1/workers:register", "", registration(pool.EnrollmentToken, "")), 401, "UNAUTHENTICATED")
	last := e.register(rotated.EnrollmentToken, "")
	e.errField(e.post("/v1/workerPools/k8s:rotateEnrollmentToken", admin, `{"graceSeconds":-1}`), "graceSeconds")

	// Updating, and deleting with workers.
	if p := decode(e, e.patch("/v1/workerPools/k8s?updateMask=maxWorkers", admin, `{"maxWorkers":5}`), &fractalv1.WorkerPool{}); p.MaxWorkers != 5 {
		t.Errorf("update: %v", p)
	}
	e.errField(e.patch("/v1/workerPools/k8s?updateMask=maxWorkers", admin, `{"maxWorkers":-1}`), "workerPool.maxWorkers")
	e.errStatus(e.del("/v1/workerPools/k8s", admin), 400, "FAILED_PRECONDITION")
	e.status(e.del("/v1/workerPools/k8s?force=true", admin), 200)
	if !e.heartbeat(last).DrainRequested {
		t.Errorf("the pool's worker is not told to drain")
	}
	e.errStatus(e.get("/v1/workerPools/k8s", admin), 404, "NOT_FOUND")

	e.errStatus(e.post("/v1/workerPools?id=k8s", admin, `{}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post("/v1/workers:register", "", `{"token":"wet_nope"}`), 401, "UNAUTHENTICATED")
	e.createUser(admin, "mia", "MEMBER")
	member := e.signInAs("mia").AccessToken
	e.errStatus(e.get("/v1/workers", member), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/workerPools", member), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/workerPools?id=x", member, `{"displayName":"x"}`), 403, "PERMISSION_DENIED")
	e.status(e.get("/v1/transcodeCapabilities", member), 200)
}

func TestWorkerEvents(t *testing.T) {
	e, admin := newWorkerEnv(t)
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	c, _ := subscribe(t, srv, "topics=workers", admin)
	c.expect("ACK", "")
	reg := e.persistent(admin, "tower")
	c.expect("RESOURCE_CREATED", "workers")
	e.register(reg, "")
	if f := c.expect("RESOURCE_UPDATED", "workers"); f.Payload["state"] != "REGISTERING" {
		t.Errorf("registered: %+v", f)
	}
}

// What a worker holds goes back in the queue when its session ends.
func TestWorkerSessionEndRequeues(t *testing.T) {
	e := newJobEnv(t)
	ids := e.library("films", "MOVIES", "Arrival (2016).mkv")
	e.location("ssd", 1<<40)
	job := e.job("/v1/transcodeJobs", fmt.Sprintf(`{"movieId":%q,"profileIds":["720p-h264"]}`, ids["Arrival (2016).mkv"]))
	reg := e.persistent(e.token, "tower")
	lease := func() {
		t.Helper()
		e.exec("UPDATE transcode_tasks SET state = 2, lease_id = 'l_' || id, assigned_worker_id = 'tower' WHERE job_id = ?", job.Id)
		e.exec("UPDATE transcode_jobs SET pinned_worker_id = 'tower' WHERE id = ?", job.Id)
	}
	held := func(attempts int, state fractalv1.TranscodeTask_State) {
		t.Helper()
		task := e.tasks(job.Id)[0]
		if task.State != state || task.AttemptCount != int32(attempts) || task.LeaseId != "" {
			t.Errorf("task: %v", task)
		}
	}

	r := e.register(reg, "")
	lease()
	e.heartbeat(r)
	if w := e.worker(e.token, "tower"); w.State != fractalv1.Worker_BUSY || w.ActiveTaskCount != 3 || len(w.ActiveLeaseIds) != 3 || w.PinnedJobCount != 1 {
		t.Errorf("busy: %v", w)
	}
	got := decode(e.authEnv, e.get("/v1/transcodeJobs/"+job.Id, e.token), &fractalv1.TranscodeJob{})
	if !got.PinnedWorkerOnline {
		t.Errorf("the pinned worker is online: %v", got)
	}
	e.errViolation(e.do("DELETE", "/v1/workers/tower", e.token, "", ""), "WORKER_ACTIVE")

	// Leaving does not use an attempt; being taken over does.
	e.status(e.post("/v1/workers/tower:deregister", r.WorkerToken, ""), 200)
	held(0, fractalv1.TranscodeTask_QUEUED)
	e.register(reg, "")
	lease()
	e.register(reg, `,"takeover":true`)
	held(1, fractalv1.TranscodeTask_QUEUED)

	// Deleting the worker takes its pins with it.
	e.status(e.do("DELETE", "/v1/workers/tower?force=true", e.token, "", ""), 200)
	if n := e.count("SELECT count(*) FROM transcode_jobs WHERE pinned_worker_id != ''"); n != 0 {
		t.Errorf("pins left: %d", n)
	}
}
