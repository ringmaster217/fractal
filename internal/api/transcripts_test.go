package api

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const spoken = `{"languageCode":"en","segments":[
	{"startTime":"1s","endTime":"2.500s","text":"Fish & <chips>.","words":[
		{"startTime":"1s","endTime":"1.400s","text":"Fish","confidence":0.9},
		{"startTime":"1.500s","endTime":"1.600s","text":"&","confidence":0.8},
		{"startTime":"1.700s","endTime":"2.500s","text":"<chips>.","confidence":0.7}]},
	{"startTime":"3s","endTime":"4s","text":"Again."}]}`

// transcribe leases the transcription task, uploads a transcript and returns
// the lease to complete.
func (e *leaseEnv) transcribed(w *fractalv1.RegisterWorkerResponse, content string) *fractalv1.TaskLease {
	e.t.Helper()
	leases := e.leaseTask(w, `{}`)
	if len(leases) != 1 || leases[0].Task.Type != fractalv1.TranscodeTask_TRANSCRIPTION {
		e.t.Fatalf("leases: %v", leases)
	}
	base := "/v1/transcodeJobs/" + leases[0].JobId + "/tasks/" + leases[0].TaskId
	e.status(e.post(base+"/output/transcript.json", w.WorkerToken, content), 200)
	e.status(e.post(base+"/output:finalize", w.WorkerToken, `{}`), 200)
	return leases[0]
}

const said = `{"transcriptOutput":{"languageCode":"en","languageConfidence":0.75,"model":"base","engineVersion":"whisper.cpp 1.0"}}`

func TestTranscripts(t *testing.T) {
	e := newLeaseEnv(t, "Arrival (2016).mkv", "Heat (1995).mkv")
	episode := e.library("shows", "TV_SHOWS", "Show/Season 1/Show S01E01.mkv")["Show S01E01.mkv"]
	movie := e.movies["Arrival (2016).mkv"]
	out := filepath.Join(e.root, "out", "ssd")
	e.createUser(e.token, "gus", "GUEST")
	guest := e.signInAs("gus").AccessToken
	kid := e.createUser(e.token, "kid", "GUEST")
	e.status(e.patch("/v1/users/"+kid.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["shows"]}`), 200)
	restricted := e.signInAs("kid").AccessToken

	path := "/v1/movies/" + movie
	resource := path + "/transcript"
	get := func() *fractalv1.Transcript {
		t.Helper()
		return decode(e.authEnv, e.get(resource, guest), &fractalv1.Transcript{})
	}
	if got := get(); got.State != fractalv1.Transcript_ABSENT || got.GetMovieId() != movie || got.ContentPath != "" {
		t.Errorf("before: %v", got)
	}
	other := decode(e.authEnv, e.get("/v1/episodes/"+episode+"/transcript", e.token), &fractalv1.Transcript{})
	if other.GetEpisodeId() != episode || other.State != fractalv1.Transcript_ABSENT {
		t.Errorf("episode: %v", other)
	}
	e.errStatus(e.get(resource, ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.get(resource, restricted), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/movies/m_nope/transcript", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/movies/"+episode+"/transcript", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/episodes/"+movie+"/transcript", e.token), 404, "NOT_FOUND")
	e.status(e.get(resource+"/content", e.token), 404)

	// No worker has the model, so the task waits.
	transcribe := func(body string) *fractalv1.TranscodeJob {
		t.Helper()
		return e.job(path+":transcribe", body)
	}
	e.errStatus(e.post(path+":transcribe", guest, `{}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post(path+":transcribe", e.token, `{"transcriptionOverride":{"model":"CUSTOM"}}`), 400, "INVALID_ARGUMENT")
	e.errField(e.post(path+":transcribe", e.token, `{"transcriptionOverride":{"model":"CUSTOM","customModelId":"../base"}}`),
		"transcriptionOverride.customModelId")
	e.errField(e.do("PATCH", "/v1/settings?updateMask=transcription.customModelId", e.token,
		`{"transcription":{"customModelId":"/srv/model.bin"}}`, ""), "settings.transcription.customModelId")

	small := e.agent("small", `,"capabilities":{"supportsTranscription":true,"whisperModels":["tiny","mine"]}`)
	job := transcribe(`{}`)
	task := func() *fractalv1.TranscodeTask { t.Helper(); return e.tasks(job.Id)[0] }
	if got := task(); got.Type != fractalv1.TranscodeTask_TRANSCRIPTION || got.OutputPath != movie+"/transcript/" ||
		got.TranscriptionSpec.GetDevice() != fractalv1.TranscriptionSettings_AUTO {
		t.Fatalf("task: %v", got)
	}
	if leases := e.leaseTask(small, `{}`); len(leases) != 0 {
		t.Fatalf("leased without the model: %v", leases)
	}
	if got := task(); got.State != fractalv1.TranscodeTask_QUEUED || got.SchedulingReason != "MODEL_UNAVAILABLE" {
		t.Errorf("waiting: %v", got)
	}
	if got := get(); got.State != fractalv1.Transcript_QUEUED || got.ProducedByTaskId != task().Id {
		t.Errorf("queued: %v", got)
	}
	// A worker that has it takes the task; a custom model goes by the name of
	// its file.
	custom := e.job("/v1/movies/"+e.movies["Heat (1995).mkv"]+":transcribe",
		`{"transcriptionOverride":{"model":"CUSTOM","customModelId":"ggml-mine.bin"}}`)
	mine := e.leaseTask(small, `{}`)
	if len(mine) != 1 || mine[0].JobId != custom.Id {
		t.Fatalf("custom model: %v", mine)
	}
	e.status(e.post(leasePath(mine[0], "release"), small.WorkerToken, `{}`), 200)
	e.status(e.post("/v1/transcodeJobs/"+custom.Id+":cancel", e.token, `{}`), 200)

	w := e.agent("box", software)
	srv := httptest.NewServer(e.h)
	t.Cleanup(srv.Close)
	ws, _ := subscribe(t, srv, "topics=movies/"+movie, e.token)
	ws.expect("ACK", "")

	// What is not a transcript is refused.
	l := e.transcribed(w, `{"segments":[{"startTime":"2s","endTime":"1s","text":"x"}]}`)
	e.errStatus(e.post(leasePath(l, "complete"), w.WorkerToken, `{"trickplayOutput":{}}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post(leasePath(l, "complete"), w.WorkerToken, said), 400, "FAILED_PRECONDITION")
	e.status(e.post(leasePath(l, "release"), w.WorkerToken, `{}`), 200)

	l = e.transcribed(w, spoken)
	done := decode(e.authEnv, e.post(leasePath(l, "complete"), w.WorkerToken, said), &fractalv1.TranscodeTask{})
	ws.expect("RESOURCE_UPDATED", "movies/"+movie)
	if o := done.TranscriptOutput; o.GetSegmentCount() != 2 || o.WordCount != 4 || !o.HasWordTimestamps || o.Model != "base" {
		t.Errorf("task: %v", done)
	}
	got := get()
	if got.State != fractalv1.Transcript_SUCCEEDED || got.LanguageCode != "en" || got.LanguageConfidence != 0.75 ||
		got.Model != "base" || got.EngineVersion != "whisper.cpp 1.0" || got.Duration.AsDuration().Minutes() != 90 ||
		got.SegmentCount != 2 || got.WordCount != 4 || !got.HasWordTimestamps || got.SizeBytes != int64(len(spoken)) ||
		got.ContentPath != resource+"/content" || got.ProducedByTaskId != l.TaskId || got.CreateTime == nil || got.CompleteTime == nil {
		t.Errorf("transcript: %v", got)
	}
	m := decode(e.authEnv, e.get(path, e.token), &fractalv1.Movie{})
	if !m.Playback.HasTranscript {
		t.Errorf("movie: %v", m.Playback)
	}
	if location := decode(e.authEnv, e.get("/v1/storageLocations/ssd", e.token), &fractalv1.StorageLocation{}); location.UsedBytes != got.SizeBytes {
		t.Errorf("location: %v", location)
	}

	// The four formats.
	content := func(format, contentType string) string {
		t.Helper()
		r := e.get(resource+"/content"+format, guest)
		e.status(r, 200)
		if r.Header().Get("Content-Type") != contentType || r.Header().Get("Cache-Control") != "private, max-age=60" {
			t.Errorf("%s: %v", format, r.Header())
		}
		return r.Body.String()
	}
	var parsed fractalv1.TranscriptContent
	if err := protojson.Unmarshal([]byte(content("", "application/json")), &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Segments) != 2 || len(parsed.Segments[0].Words) != 3 || parsed.Segments[0].Text != "Fish & <chips>." {
		t.Errorf("json: %v", &parsed)
	}
	content("?format=JSON", "application/json")
	if want := "WEBVTT\n\n00:00:01.000 --> 00:00:02.500\nFish &amp; &lt;chips&gt;.\n\n00:00:03.000 --> 00:00:04.000\nAgain.\n"; content(
		"?format=VTT", "text/vtt; charset=utf-8") != want {
		t.Errorf("vtt: %q", content("?format=VTT", "text/vtt; charset=utf-8"))
	}
	if want := "1\n00:00:01,000 --> 00:00:02,500\nFish & <chips>.\n\n2\n00:00:03,000 --> 00:00:04,000\nAgain.\n"; content(
		"?format=SRT", "application/x-subrip; charset=utf-8") != want {
		t.Errorf("srt: %q", content("?format=SRT", "application/x-subrip; charset=utf-8"))
	}
	if got := content("?format=TEXT", "text/plain; charset=utf-8"); got != "Fish & <chips>.\nAgain.\n" {
		t.Errorf("text: %q", got)
	}
	e.status(e.get(resource+"/content?format=PDF", e.token), 400)
	e.status(e.get(resource+"/content", ""), 401)
	e.status(e.get(resource+"/content", restricted), 404)

	// What there is is not made again; a longer limit is needed for a film
	// that is too long.
	made := func() (tasks int) {
		t.Helper()
		got := decode(e.authEnv, e.post("/v1/movies:transcode", e.token, `{"skipExisting":true,"validateOnly":true,
			"includeTrickplay":false,"includeTranscription":true,"includeMarkerDetection":false}`), &fractalv1.TranscodeFanOutResponse{})
		for _, job := range got.TranscodeJobs {
			if job.GetMovieId() == movie && job.IncludeTranscription {
				tasks++
			}
		}
		return tasks
	}
	if n := made(); n != 0 {
		t.Errorf("made again: %d", n)
	}
	e.status(e.patch("/v1/settings?updateMask=transcription.maxSourceDuration", e.token,
		`{"transcription":{"maxSourceDuration":"3600s"}}`), 200)
	job = transcribe(`{}`)
	if got := task(); got.State != fractalv1.TranscodeTask_SKIPPED || got.SkipReason != "SOURCE_TOO_LONG" {
		t.Errorf("too long: %v", got)
	}
	e.status(e.patch("/v1/settings?updateMask=transcription.maxSourceDuration", e.token,
		`{"transcription":{"maxSourceDuration":"21600s"}}`), 200)

	// A failure leaves the transcript there was; without one it shows.
	job = transcribe(`{}`)
	if got := get(); got.State != fractalv1.Transcript_SUCCEEDED {
		t.Errorf("while being made again: %v", got)
	}
	l = e.leaseTask(w, `{}`)[0]
	e.status(e.post(leasePath(l, "extend"), w.WorkerToken, `{"progress":{"percent":10}}`), 200)

	// Deleting.
	e.errStatus(e.do("DELETE", resource, guest, "", ""), 403, "PERMISSION_DENIED")
	e.errStatus(e.do("DELETE", "/v1/movies/m_nope/transcript", e.token, "", ""), 404, "NOT_FOUND")
	e.errStatus(e.do("DELETE", "/v1/episodes/"+movie+"/transcript", e.token, "", ""), 404, "NOT_FOUND")
	e.errStatus(e.do("DELETE", "/v1/episodes/"+episode+"/transcript", e.token, "", ""), 404, "NOT_FOUND")
	file := filepath.Join(out, movie, "transcript", "transcript.json")
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	e.status(e.do("DELETE", resource, e.token, "", ""), 200)
	ws.expect("RESOURCE_UPDATED", "movies/"+movie)
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
	if got := get(); got.State != fractalv1.Transcript_RUNNING {
		t.Errorf("running: %v", got)
	}
	e.errStatus(e.do("DELETE", resource, e.token, "", ""), 404, "NOT_FOUND")
	e.status(e.post(leasePath(l, "fail"), w.WorkerToken, `{"error":{"code":13,"message":"no good"}}`), 200)
	if got := get(); got.State != fractalv1.Transcript_FAILED || !strings.Contains(got.Error.GetMessage(), "no good") {
		t.Errorf("failed: %v", got)
	}

	// Deleting the movie takes its transcript with it.
	transcribe(`{}`)
	l = e.transcribed(w, spoken)
	e.status(e.post(leasePath(l, "complete"), w.WorkerToken, said), 200)
	e.status(e.do("DELETE", path, e.token, "", ""), 200)
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
}
