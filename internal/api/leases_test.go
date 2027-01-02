package api

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// software is a worker that encodes in software.
const software = `,"capabilities":{"videoEncoders":["libx264"],"audioEncoders":["aac"],"supportsRendition":true,
	"supportsAudioRendition":true,"supportsTrickplay":true,"supportsTranscription":true,"whisperModels":["base"]}`

type leaseEnv struct {
	*jobEnv
	movies map[string]string
}

func newLeaseEnv(t *testing.T, files ...string) *leaseEnv {
	t.Helper()
	e := &leaseEnv{jobEnv: newJobEnv(t)}
	if len(files) == 0 {
		files = []string{"Arrival (2016).mkv"}
	}
	e.movies = e.library("films", "MOVIES", files...)
	e.location("ssd", 1<<40)
	return e
}

// agent registers a persistent worker and sends its first heartbeat.
func (e *leaseEnv) agent(id, capabilities string) *fractalv1.RegisterWorkerResponse {
	e.t.Helper()
	body := fmt.Sprintf(`{"token":%q,"maxConcurrentTasks":8%s}`, e.persistent(e.token, id), capabilities)
	r := decode(e.authEnv, e.post("/v1/workers:register", "", body), &fractalv1.RegisterWorkerResponse{})
	e.heartbeat(r)
	return r
}

// queue makes a job of one video and one audio profile for a movie, which has
// two audio languages.
func (e *leaseEnv) queue(file, extra string) *fractalv1.TranscodeJob {
	e.t.Helper()
	return e.job("/v1/transcodeJobs", fmt.Sprintf(`{"movieId":%q,"profileIds":["720p-h264","aac-stereo"],"includeTrickplay":false,"includeMarkerDetection":false%s}`, e.movies[file], extra))
}

func (e *leaseEnv) leaseTask(w *fractalv1.RegisterWorkerResponse, body string) []*fractalv1.TaskLease {
	e.t.Helper()
	return decode(e.authEnv, e.post("/v1/workers/"+w.Worker.Id+":leaseTask", w.WorkerToken, body),
		&fractalv1.LeaseTaskResponse{}).Leases
}

func leasePath(l *fractalv1.TaskLease, verb string) string {
	return "/v1/workers/" + l.WorkerId + "/leases/" + l.Id + ":" + verb
}

func (e *leaseEnv) task(l *fractalv1.TaskLease) *fractalv1.TranscodeTask {
	e.t.Helper()
	return decode(e.authEnv, e.get("/v1/transcodeJobs/"+l.JobId+"/tasks/"+l.TaskId, e.token), &fractalv1.TranscodeTask{})
}

// completion is the body of a rendition's completion, with so many segments.
func completion(l *fractalv1.TaskLease, segments int) string {
	durations := strings.TrimSuffix(strings.Repeat(`"6s",`, segments), ",")
	output := `"renditionOutput":{"videoCodec":"h264","width":1280,"height":720}`
	if l.Task.Type == fractalv1.TranscodeTask_AUDIO_RENDITION {
		output = `"audioRenditionOutput":{"codec":"aac","channels":2}`
	}
	return "{" + output + `,"segmentDurations":[` + durations + "]}"
}

// stage uploads an output of one segment and finalizes it, as far as the lease
// still lets it.
func (e *leaseEnv) stage(w *fractalv1.RegisterWorkerResponse, l *fractalv1.TaskLease) {
	e.t.Helper()
	base := "/v1/transcodeJobs/" + l.JobId + "/tasks/" + l.TaskId
	for _, file := range []string{"init.mp4", "seg-00001.m4s"} {
		e.post(base+"/output/"+file, w.WorkerToken, "data")
	}
	e.post(base+"/output:finalize", w.WorkerToken, `{}`)
}

// reasons is the scheduling reason of each task of a job.
func (e *leaseEnv) reasons(jobID string) string {
	e.t.Helper()
	var out []string
	for _, t := range e.tasks(jobID) {
		out = append(out, t.Type.String()+":"+t.SchedulingReason)
	}
	return strings.Join(out, " ")
}

func TestLeaseLifecycle(t *testing.T) {
	e := newLeaseEnv(t)
	job := e.queue("Arrival (2016).mkv", "")
	w := e.agent("tower", software)

	leases := e.leaseTask(w, `{}`)
	if len(leases) != 1 {
		t.Fatalf("leases: %v", leases)
	}
	l := leases[0]
	if !strings.HasPrefix(l.Id, "l_") || l.JobId != job.Id || l.DispatchTier != fractalv1.TranscodeTask_UNPINNED ||
		l.Task.Type != fractalv1.TranscodeTask_AUDIO_RENDITION || l.Task.State != fractalv1.TranscodeTask_LEASED ||
		l.Input.Url != "/v1/transcodeJobs/"+job.Id+"/tasks/"+l.TaskId+"/input" || l.Input.SizeBytes == 0 ||
		l.Output.ExpectedLayout != l.Task.OutputPath || !l.LeaseExpireTime.AsTime().Equal(e.clock.Now().Add(time.Minute)) {
		t.Errorf("lease: %v", l)
	}
	got := decode(e.authEnv, e.get("/v1/transcodeJobs/"+job.Id, e.token), &fractalv1.TranscodeJob{})
	if got.State != fractalv1.TranscodeJob_RUNNING || got.PinnedWorkerId != "tower" || !got.PinnedWorkerOnline || got.StartTime == nil {
		t.Errorf("job: %v", got)
	}
	listed := decode(e.authEnv, e.get("/v1/workers/tower/leases", e.token), &fractalv1.ListWorkerLeasesResponse{})
	all := decode(e.authEnv, e.get("/v1/workers/-/leases", e.token), &fractalv1.ListWorkerLeasesResponse{})
	if listed.GetTotalSize() != 1 || all.GetTotalSize() != 1 || listed.Leases[0].Id != l.Id {
		t.Errorf("listed: %v %v", listed, all)
	}
	e.errStatus(e.get("/v1/workers/nobody/leases", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/workers/tower/leases", w.WorkerToken), 403, "PERMISSION_DENIED")

	// Extending keeps it and reports progress.
	e.clock.Advance(50 * time.Second)
	e.heartbeat(w)
	extended := decode(e.authEnv, e.post(leasePath(l, "extend"), w.WorkerToken,
		`{"progress":{"percent":40,"speedFactor":2,"outputSizeBytes":"1000"}}`), &fractalv1.TaskLease{})
	if extended.Task.State != fractalv1.TranscodeTask_RUNNING || extended.Task.Progress.GetPercent() != 40 ||
		!extended.LeaseExpireTime.AsTime().Equal(e.clock.Now().Add(time.Minute)) {
		t.Errorf("extended: %v", extended)
	}
	e.errField(e.post(leasePath(l, "extend"), w.WorkerToken, `{"progress":{"percent":101}}`), "progress.percent")
	e.errStatus(e.post("/v1/workers/tower/leases/l_nope:extend", w.WorkerToken, `{}`), 409, "ABORTED")
	e.errStatus(e.post(leasePath(l, "extend"), e.token, `{}`), 403, "PERMISSION_DENIED")

	// Releasing uses no attempt.
	released := decode(e.authEnv, e.post(leasePath(l, "release"), w.WorkerToken, ""), &fractalv1.TranscodeTask{})
	if released.State != fractalv1.TranscodeTask_QUEUED || released.AttemptCount != 0 || released.LeaseId != "" ||
		released.Progress != nil || released.SchedulingReason != "WAITING_IN_QUEUE" {
		t.Errorf("released: %v", released)
	}
	e.errStatus(e.post(leasePath(l, "release"), w.WorkerToken, ""), 409, "ABORTED")

	// An expired lease cannot be completed, swept or not.
	l = e.leaseTask(w, `{}`)[0]
	if l.DispatchTier != fractalv1.TranscodeTask_PINNED_OWN {
		t.Errorf("tier: %v", l.DispatchTier)
	}
	e.clock.Advance(61 * time.Second)
	e.errStatus(e.post(leasePath(l, "complete"), w.WorkerToken, completion(l, 1)), 409, "ABORTED")
	e.errStatus(e.post(leasePath(l, "extend"), w.WorkerToken, `{}`), 409, "ABORTED")
	e.heartbeat(w)
	e.sweep()
	task := e.task(l)
	if task.State != fractalv1.TranscodeTask_QUEUED || task.AttemptCount != 1 || task.Error.GetMessage() != "the lease expired" {
		t.Errorf("expired: %v", task)
	}
	if got := e.worker(e.token, "tower"); got.Stats.LeasesExpired != 1 || got.State != fractalv1.Worker_IDLE {
		t.Errorf("worker: %v", got)
	}

	// Completing.
	l = e.leaseTask(w, `{}`)[0]
	e.errField(e.post(leasePath(l, "complete"), w.WorkerToken, `{"transcriptOutput":{}}`), "transcriptOutput")
	e.errField(e.post(leasePath(l, "complete"), w.WorkerToken, `{}`), "output")
	e.clock.Advance(30 * time.Second)
	e.errStatus(e.post(leasePath(l, "complete"), w.WorkerToken, completion(l, 1)), 400, "FAILED_PRECONDITION")
	e.stage(w, l)
	e.errField(e.post(leasePath(l, "complete"), w.WorkerToken, completion(l, 2)), "segmentDurations")
	done := decode(e.authEnv, e.post(leasePath(l, "complete"), w.WorkerToken, completion(l, 1)), &fractalv1.TranscodeTask{})
	if done.State != fractalv1.TranscodeTask_SUCCEEDED || done.AudioRenditionOutput == nil || done.Error != nil ||
		done.EndTime == nil {
		t.Errorf("done: %v", done)
	}
	stats := e.worker(e.token, "tower").Stats
	if stats.TasksSucceeded != 1 || stats.TotalProcessingTime.GetSeconds() != 30 || stats.TotalMediaDuration.GetSeconds() != 5400 ||
		stats.AverageSpeedFactor != 180 {
		t.Errorf("stats: %v", stats)
	}

	// Failing: retryable until the attempts are used, or not at all.
	const broke = `{"error":{"code":13,"message":"ffmpeg broke"},"retryable":true}`
	for attempt := 1; attempt <= 3; attempt++ {
		l = e.leaseTask(w, `{}`)[0]
		failed := decode(e.authEnv, e.post(leasePath(l, "fail"), w.WorkerToken, broke), &fractalv1.TranscodeTask{})
		want := fractalv1.TranscodeTask_QUEUED
		if attempt == 3 {
			want = fractalv1.TranscodeTask_FAILED
		}
		if failed.State != want || failed.AttemptCount != int32(attempt) || failed.Error.GetMessage() != "ffmpeg broke" {
			t.Errorf("attempt %d: %v", attempt, failed)
		}
	}
	l = e.leaseTask(w, `{}`)[0]
	e.errField(e.post(leasePath(l, "fail"), w.WorkerToken, `{}`), "error.code")
	failed := decode(e.authEnv, e.post(leasePath(l, "fail"), w.WorkerToken, `{"error":{"code":3,"message":"no"}}`),
		&fractalv1.TranscodeTask{})
	if failed.State != fractalv1.TranscodeTask_FAILED || failed.AttemptCount != 1 {
		t.Errorf("not retryable: %v", failed)
	}
	got = decode(e.authEnv, e.get("/v1/transcodeJobs/"+job.Id, e.token), &fractalv1.TranscodeJob{})
	if got.State != fractalv1.TranscodeJob_FAILED || got.SucceededTaskCount != 1 || got.FailedTaskCount != 2 {
		t.Errorf("job: %v", got)
	}
}

func TestLeaseExtensionLimit(t *testing.T) {
	e := newLeaseEnv(t)
	e.status(e.patch("/v1/settings?updateMask=workers.maxLeaseExtensions", e.token, `{"workers":{"maxLeaseExtensions":1}}`), 200)
	e.queue("Arrival (2016).mkv", "")
	w := e.agent("tower", software)
	l := e.leaseTask(w, `{}`)[0]
	e.status(e.post(leasePath(l, "extend"), w.WorkerToken, `{}`), 200)
	e.errStatus(e.post(leasePath(l, "extend"), w.WorkerToken, `{}`), 409, "ABORTED")
	if task := e.task(l); task.State != fractalv1.TranscodeTask_QUEUED || task.AttemptCount != 1 {
		t.Errorf("task: %v", task)
	}
}

// A rung without a hardware override of its own follows the server's setting
// until it is leased.
func TestLeaseServerHardware(t *testing.T) {
	e := newLeaseEnv(t)
	server := func(mode string) {
		e.status(e.patch("/v1/settings?updateMask=transcoding.hardwareAcceleration.mode", e.token,
			`{"transcoding":{"hardwareAcceleration":{"mode":"`+mode+`"}}}`), 200)
	}
	e.status(e.patch("/v1/transcodeProfiles/480p-h264?updateMask=hardwareAccelerationOverride", e.token,
		`{"hardwareAccelerationOverride":{"mode":"DISABLED"}}`), 200)
	server("DISABLED")
	job := e.job("/v1/transcodeJobs", fmt.Sprintf(`{"movieId":%q,"profileIds":["720p-h264","480p-h264"],`+
		`"includeTrickplay":false,"includeMarkerDetection":false}`, e.movies["Arrival (2016).mkv"]))
	modes := func() map[string]fractalv1.HardwareAccelerationSettings_Mode {
		out := map[string]fractalv1.HardwareAccelerationSettings_Mode{}
		for _, task := range e.tasks(job.Id) {
			out[task.ProfileId] = task.ProfileSpec.GetHardwareAcceleration().GetMode()
		}
		return out
	}
	expect := func(when string, own, override fractalv1.HardwareAccelerationSettings_Mode) {
		t.Helper()
		if got := modes(); got["720p-h264"] != own || got["480p-h264"] != override {
			t.Errorf("%s: %v", when, got)
		}
	}
	const (
		disabled  = fractalv1.HardwareAccelerationSettings_DISABLED
		preferred = fractalv1.HardwareAccelerationSettings_PREFERRED
		required  = fractalv1.HardwareAccelerationSettings_REQUIRED
	)
	w := e.agent("tower", software)

	server("REQUIRED")
	expect("queued", required, disabled)
	// The worker has no accelerator, so only the overridden rung is its to take.
	l := e.leaseTask(w, `{}`)[0]
	if l.Task.ProfileId != "480p-h264" {
		t.Fatalf("leased %s", l.Task.ProfileId)
	}
	if got := e.reasons(job.Id); !strings.Contains(got, "NO_MATCHING_WORKER") {
		t.Errorf("reasons: %s", got)
	}
	e.status(e.post(leasePath(l, "release"), w.WorkerToken, ""), 200)

	// Leasing the released rung again leaves the other one to be leased next.
	e.leaseTask(w, `{}`)
	server("PREFERRED")
	own := e.leaseTask(w, `{}`)[0]
	if own.Task.ProfileId != "720p-h264" || own.Task.ProfileSpec.GetHardwareAcceleration().GetMode() != preferred {
		t.Fatalf("leased %v", own.Task)
	}
	server("REQUIRED")
	expect("leased", preferred, disabled)

	// Back in the queue it follows the server again.
	e.status(e.post(leasePath(own, "release"), w.WorkerToken, ""), 200)
	expect("requeued", required, disabled)
}

// Many workers asking at once never share a task, and each job is pinned once.
func TestConcurrentLeasing(t *testing.T) {
	var files []string
	for i := range 6 {
		files = append(files, fmt.Sprintf("Film %d (2000).mkv", i))
	}
	e := newLeaseEnv(t, files...)
	var jobs []*fractalv1.TranscodeJob
	total := 0
	for _, f := range files {
		job := e.queue(f, "")
		jobs, total = append(jobs, job), total+int(job.TaskCount)
	}
	var workers []*fractalv1.RegisterWorkerResponse
	for i := range 8 {
		workers = append(workers, e.agent(fmt.Sprintf("w%d", i), software))
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		seen = map[string]string{}
	)
	for _, w := range workers {
		wg.Go(func() {
			for {
				res := e.post("/v1/workers/"+w.Worker.Id+":leaseTask", w.WorkerToken, `{"maxTasks":2}`)
				out := &fractalv1.LeaseTaskResponse{}
				if err := protojson.Unmarshal(res.Body.Bytes(), out); err != nil || res.Code != 200 {
					t.Error(res.Code, res.body(), err)
					return
				}
				if len(out.Leases) == 0 {
					return
				}
				mu.Lock()
				for _, l := range out.Leases {
					if other, ok := seen[l.TaskId]; ok {
						t.Errorf("task %s leased to %s and %s", l.TaskId, other, l.WorkerId)
					}
					seen[l.TaskId] = l.WorkerId
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(seen) != total {
		t.Errorf("leased %d of %d", len(seen), total)
	}
	for _, job := range jobs {
		pin := decode(e.authEnv, e.get("/v1/transcodeJobs/"+job.Id, e.token), &fractalv1.TranscodeJob{}).PinnedWorkerId
		pinning := 0
		for _, task := range e.tasks(job.Id) {
			switch {
			case task.DispatchTier == fractalv1.TranscodeTask_UNPINNED:
				pinning++
				if task.AssignedWorkerId != pin {
					t.Errorf("job %s is pinned to %s, not %s", job.Id, pin, task.AssignedWorkerId)
				}
			case task.AssignedWorkerId == pin && task.DispatchTier != fractalv1.TranscodeTask_PINNED_OWN,
				task.AssignedWorkerId != pin && task.DispatchTier != fractalv1.TranscodeTask_ASSISTED:
				t.Errorf("tier %v by %s, pinned to %s", task.DispatchTier, task.AssignedWorkerId, pin)
			}
		}
		if pin == "" || pinning != 1 {
			t.Errorf("job %s: pin %q set by %d tasks", job.Id, pin, pinning)
		}
	}
}

// Own pinned work comes first, then unpinned, then helping others, each by
// priority and age.
func TestDispatchOrder(t *testing.T) {
	e := newLeaseEnv(t, "A (2000).mkv", "B (2000).mkv", "C (2000).mkv")
	mine, theirs := e.agent("mine", software), e.agent("theirs", software)
	a := e.queue("A (2000).mkv", `,"priority":-5`)
	first := e.leaseTask(mine, `{}`)[0]
	b := e.queue("B (2000).mkv", `,"priority":50`)
	other := e.leaseTask(theirs, `{}`)[0]
	c := e.queue("C (2000).mkv", "")
	if first.JobId != a.Id || other.JobId != b.Id {
		t.Fatalf("first leases: %v %v", first, other)
	}
	var got []string
	for range 10 {
		leases := e.leaseTask(mine, `{}`)
		if len(leases) == 0 {
			break
		}
		got = append(got, leases[0].JobId+" "+leases[0].DispatchTier.String())
	}
	// A is mine; C is nobody's until I take it; B is theirs.
	want := []string{a.Id + " PINNED_OWN", a.Id + " PINNED_OWN", c.Id + " UNPINNED", c.Id + " PINNED_OWN", c.Id + " PINNED_OWN",
		b.Id + " ASSISTED", b.Id + " ASSISTED"}
	if !slices.Equal(got, want) {
		t.Errorf("order:\n%v\nwant\n%v", got, want)
	}
}

func TestSchedulingReasons(t *testing.T) {
	e := newLeaseEnv(t, "Arrival (2016).mkv", "B (2000).mkv")
	job := e.queue("Arrival (2016).mkv", `,"includeTranscription":true`)
	want := func(reasons string) {
		t.Helper()
		if got := e.reasons(job.Id); got != reasons {
			t.Errorf("reasons: %s\nwant %s", got, reasons)
		}
	}
	all := func(rendition, audio, transcription string) string {
		return fmt.Sprintf("AUDIO_RENDITION:%s AUDIO_RENDITION:%s RENDITION:%s TRANSCRIPTION:%s", audio, audio, rendition, transcription)
	}
	const none, queued, busy = "NO_MATCHING_WORKER", "WAITING_IN_QUEUE", "WORKERS_BUSY"
	want(all(none, none, none))

	// A worker that can encode audio, and transcribe with another model.
	audio := e.agent("audio", `,"capabilities":{"audioEncoders":["aac"],"supportsAudioRendition":true,
		"supportsTranscription":true,"whisperModels":["tiny"]}`)
	want(all(none, queued, "MODEL_UNAVAILABLE"))

	// The server's own caps.
	e.status(e.patch("/v1/settings?updateMask=transcoding.maxConcurrentTasks", e.token, `{"transcoding":{"maxConcurrentTasks":1}}`), 200)
	if got := e.leaseTask(audio, `{"maxTasks":4}`); len(got) != 1 {
		t.Fatalf("capped at one: %v", got)
	}
	want("AUDIO_RENDITION: AUDIO_RENDITION:WAITING_IN_QUEUE RENDITION:NO_MATCHING_WORKER TRANSCRIPTION:MODEL_UNAVAILABLE")
	e.status(e.patch("/v1/settings?updateMask=transcoding.maxConcurrentTasks,transcoding.maxConcurrentJobs", e.token,
		`{"transcoding":{"maxConcurrentJobs":1}}`), 200)
	other := e.queue("B (2000).mkv", "")
	if got := e.leaseTask(audio, `{"maxTasks":8}`); len(got) != 1 || got[0].JobId != job.Id {
		t.Errorf("one job at a time: %v", got)
	}
	e.status(e.patch("/v1/settings?updateMask=transcoding.maxConcurrentJobs", e.token, `{"transcoding":{}}`), 200)
	if got := e.leaseTask(audio, `{"maxTasks":8,"acceptTypes":["TRANSCRIPTION"]}`); len(got) != 0 {
		t.Errorf("accept: %v", got)
	}

	// Its own limit: WORKERS_BUSY.
	e.status(e.patch("/v1/workers/audio?updateMask=maxConcurrentTasks", e.token, `{"maxConcurrentTasks":2}`), 200)
	if got := e.reasons(other.Id); !strings.Contains(got, "AUDIO_RENDITION:"+busy) {
		t.Errorf("busy: %s", got)
	}

	// A location that cannot be written.
	e.status(e.patch("/v1/storageLocations/ssd?updateMask=enabled", e.token, `{"enabled":false}`), 200)
	want("AUDIO_RENDITION: AUDIO_RENDITION: RENDITION:STORAGE_UNAVAILABLE TRANSCRIPTION:STORAGE_UNAVAILABLE")
	cpu := e.agent("cpu", software)
	if got := e.leaseTask(cpu, `{}`); len(got) != 0 {
		t.Errorf("leased without storage: %v", got)
	}

	e.errField(e.post("/v1/workers/cpu:leaseTask", cpu.WorkerToken, `{"maxTasks":-1}`), "maxTasks")
	e.errField(e.post("/v1/workers/cpu:leaseTask", cpu.WorkerToken, `{"wait":"-1s"}`), "wait")
	e.errStatus(e.post("/v1/workers/audio:leaseTask", cpu.WorkerToken, `{}`), 403, "PERMISSION_DENIED")
}

// A waiting request is answered as soon as there is work.
func TestLeaseLongPoll(t *testing.T) {
	e := newLeaseEnv(t)
	w := e.agent("tower", software)
	got := make(chan response, 1)
	go func() { got <- e.post("/v1/workers/tower:leaseTask", w.WorkerToken, `{"wait":"20s"}`) }()
	select {
	case r := <-got:
		t.Fatalf("answered with nothing to do: %s", r.body())
	case <-time.After(100 * time.Millisecond):
	}
	e.queue("Arrival (2016).mkv", "")
	select {
	case r := <-got:
		if !strings.Contains(r.body(), `"l_`) {
			t.Errorf("no lease: %s", r.body())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("the request was not woken")
	}
}

// Progress is a sample on the job's own topic: it starts the task once, as a
// change, and is not one after that.
func TestTaskProgressEvents(t *testing.T) {
	e := newLeaseEnv(t)
	job := e.queue("Arrival (2016).mkv", "")
	w := e.agent("box", software)
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	states, _ := subscribe(t, srv, "topics=transcodeTasks", e.token)
	states.expect("ACK", "")
	one, _ := subscribe(t, srv, "topics=transcodeJobs/"+job.Id, e.token)
	one.expect("ACK", "")

	l := e.leaseTask(w, `{}`)[0]
	states.expect("RESOURCE_UPDATED", "transcodeTasks")
	one.expect("RESOURCE_UPDATED", "") // the task
	one.expect("RESOURCE_UPDATED", "") // the job
	e.status(e.post(leasePath(l, "extend"), w.WorkerToken, `{"progress":{"percent":10}}`), 200)
	if f := states.expect("RESOURCE_UPDATED", "transcodeTasks"); f.Payload["state"] != "RUNNING" {
		t.Errorf("started: %v", f.Payload)
	}
	one.expect("RESOURCE_UPDATED", "")
	one.expect("RESOURCE_UPDATED", "")

	e.status(e.post(leasePath(l, "extend"), w.WorkerToken, `{"progress":{"percent":60,"speedFactor":2}}`), 200)
	f := one.expect("PROGRESS", "transcodeJobs/"+job.Id)
	progress, _ := f.Payload["progress"].(map[string]any)
	if f.ResourceType != "TranscodeTask" || f.ResourceID != l.TaskId || f.Payload["jobId"] != job.Id ||
		f.Payload["state"] != "RUNNING" || f.Payload["workerId"] != w.Worker.Id || progress["percent"] != float64(60) ||
		f.Payload["jobProgressPercent"] == float64(0) {
		t.Errorf("progress: %+v", f)
	}
	// Nothing of it reached the topic for changes of state: the next thing
	// there is the cancellation.
	e.status(e.post("/v1/transcodeJobs/"+job.Id+":cancel", e.token, ""), 200)
	if f := states.expect("RESOURCE_UPDATED", "transcodeTasks"); f.Payload["state"] != "CANCELLED" {
		t.Errorf("after progress: %v", f.Payload)
	}
}

// A worker gets the tasks of a source it holds before any other, whatever the
// pins and priorities say, so that it downloads the file once.
func TestLeaseHeldSources(t *testing.T) {
	const arrival, dune = "Arrival (2016).mkv", "Dune (2021).mkv"
	e := newLeaseEnv(t, arrival, dune)
	low := e.queue(arrival, "")
	high := e.queue(dune, `,"priority":50`)
	tower, spare := e.agent("tower", software), e.agent("spare", software)

	// next is the task a worker holding these would be given, put back.
	next := func(w *fractalv1.RegisterWorkerResponse, held ...string) *fractalv1.TaskLease {
		t.Helper()
		body, err := protojson.Marshal(&fractalv1.LeaseTaskRequest{HeldSourceIds: held})
		if err != nil {
			t.Fatal(err)
		}
		leases := e.leaseTask(w, string(body))
		if len(leases) != 1 {
			t.Fatalf("leases: %v", leases)
		}
		e.status(e.post(leasePath(leases[0], "release"), w.WorkerToken, ""), 200)
		return leases[0]
	}
	first := next(tower) // pins the urgent job to tower
	other := next(spare) // and the other to spare
	urgent, waiting := first.Input.SourceId, other.Input.SourceId
	if first.JobId != high.Id || other.JobId != low.Id || urgent == "" || waiting == "" || urgent == waiting {
		t.Fatalf("leases: %v %v", first, other)
	}

	if l := next(tower, waiting); l.JobId != low.Id || l.DispatchTier != fractalv1.TranscodeTask_ASSISTED {
		t.Errorf("holding the other source: %v", l)
	}
	for _, held := range [][]string{nil, {"unknown"}, {waiting, urgent}} {
		if l := next(tower, held...); l.JobId != high.Id {
			t.Errorf("holding %v: %v", held, l)
		}
	}

	// Another job for the same file names the same source.
	again := e.job("/v1/transcodeJobs", fmt.Sprintf(`{"movieId":%q,"profileIds":["1080p-h264"],"includeTrickplay":false,"includeMarkerDetection":false}`, e.movies[arrival]))
	leases := e.leaseTask(tower, fmt.Sprintf(`{"maxTasks":16,"heldSourceIds":[%q]}`, waiting))
	var jobs []string
	for _, l := range leases {
		if want := map[bool]string{true: urgent, false: waiting}[l.JobId == high.Id]; l.Input.SourceId != want {
			t.Errorf("source of %s: %q, want %q", l.JobId, l.Input.SourceId, want)
		}
		jobs = append(jobs, l.JobId)
	}
	// All of the held file's tasks, the unpinned job's first, then the rest.
	if got, want := slices.Compact(jobs), []string{again.Id, low.Id, high.Id}; !slices.Equal(got, want) {
		t.Errorf("jobs in order: %v, want %v", got, want)
	}

	path := "/v1/workers/tower:leaseTask"
	e.errField(e.post(path, tower.WorkerToken, fmt.Sprintf(`{"heldSourceIds":[%q]}`, strings.Repeat("x", 201))), "heldSourceIds")
	many := strings.TrimSuffix(strings.Repeat(`"x",`, 65), ",")
	e.errField(e.post(path, tower.WorkerToken, `{"heldSourceIds":[`+many+`]}`), "heldSourceIds")
}
