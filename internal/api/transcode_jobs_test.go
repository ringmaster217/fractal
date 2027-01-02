package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/storage"
)

// fakeDisks says how full each storage location is, by the name of its
// directory.
type fakeDisks struct {
	mu    sync.Mutex
	free  map[string]int64
	state map[string]fractalv1.StorageLocation_State
}

func (d *fakeDisks) probe(_ context.Context, _, path string) storage.Health {
	d.mu.Lock()
	defer d.mu.Unlock()
	name := filepath.Base(path)
	state, ok := d.state[name]
	if !ok {
		state = fractalv1.StorageLocation_OK
	}
	return storage.Health{State: state, CapacityBytes: 1 << 50, AvailableBytes: d.free[name]}
}

type jobEnv struct {
	*authEnv
	root  string
	token string
	disks *fakeDisks
}

// twoLanguages is a 1080p film with English, Japanese and a commentary.
func twoLanguages(width, height int32) *media.Result {
	audio := func(index int32, lang, title string, def bool) *fractalv1.AudioStream {
		return &fractalv1.AudioStream{Codec: "ac3", Channels: 6, LanguageCode: lang, Title: title, IsDefault: def, StreamIndex: index}
	}
	return &media.Result{Source: &fractalv1.MediaSource{
		Container: "matroska",
		Duration:  durationpb.New(90 * time.Minute),
		Video:     &fractalv1.VideoStream{Codec: "h264", Width: width, Height: height, FrameRate: 24},
		Audio: []*fractalv1.AudioStream{
			audio(1, "en", "", true), audio(2, "ja", "", false), audio(3, "en", "Director's Commentary", false),
		},
	}}
}

func newJobEnv(t *testing.T) *jobEnv {
	t.Helper()
	root := t.TempDir()
	disks := &fakeDisks{free: map[string]int64{}, state: map[string]fractalv1.StorageLocation_State{}}
	probe := func(_ context.Context, path string) (*media.Result, error) {
		if strings.Contains(path, "SD") {
			return twoLanguages(720, 480), nil
		}
		return twoLanguages(1920, 1080), nil
	}
	e := &jobEnv{authEnv: newAuthEnv(t, envOptions{browseRoots: []string{root}, probe: probe, diskProbe: disks.probe}), root: root, disks: disks}
	e.token = e.setup().AccessToken
	return e
}

func (e *jobEnv) location(name string, free int64) string {
	e.t.Helper()
	dir := filepath.Join(e.root, "out", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatal(err)
	}
	e.disks.free[name] = free
	w := e.post("/v1/storageLocations?id="+name, e.token, fmt.Sprintf(`{"path":%q,"enabled":true}`, dir))
	e.status(w, 200)
	return name
}

func (e *jobEnv) library(id, typ string, files ...string) map[string]string {
	e.t.Helper()
	dir := filepath.Join(e.root, id)
	for _, f := range files {
		path := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			e.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(f), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	e.status(e.post("/v1/libraries?id="+id, e.token,
		fmt.Sprintf(`{"displayName":%q,"contentType":%q,"directories":[%q],"enabled":true}`, id, typ, dir)), 200)
	op := decode(e.authEnv, e.post("/v1/libraries/"+id+":scan", e.token, ""), &fractalv1.Operation{})
	e.wait(op.Id)
	rows, err := e.db.Reader().QueryContext(e.t.Context(), "SELECT id, file_path FROM items WHERE library_id = ?", id)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var itemID, path string
		if err := rows.Scan(&itemID, &path); err != nil {
			e.t.Fatal(err)
		}
		out[filepath.Base(path)] = itemID
	}
	return out
}

func (e *jobEnv) job(path, body string) *fractalv1.TranscodeJob {
	e.t.Helper()
	return decode(e.authEnv, e.post(path, e.token, body), &fractalv1.TranscodeJob{})
}

func (e *jobEnv) tasks(jobID string) []*fractalv1.TranscodeTask {
	e.t.Helper()
	return decode(e.authEnv, e.get("/v1/transcodeJobs/"+jobID+"/tasks", e.token), &fractalv1.ListTranscodeTasksResponse{}).Tasks
}

// describe is each task as "TYPE profile stream STATE".
func describe(tasks []*fractalv1.TranscodeTask) string {
	var out []string
	for _, t := range tasks {
		s := t.Type.String()
		if t.ProfileId != "" {
			s += " " + t.ProfileId
		}
		if t.SourceAudioStreamIndex != 0 {
			s += fmt.Sprintf(" #%d", t.SourceAudioStreamIndex)
		}
		if t.State != fractalv1.TranscodeTask_QUEUED {
			s += " " + t.State.String()
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

const exampleJob = `{"movieId":%q,"profileIds":["1080p-h264","720p-h264","480p-h264","aac-stereo"],
	"includeTranscription":true,"includeTrickplay":true,"includeMarkerDetection":true,
	"transcriptionOverride":{"model":"LARGE_V3","wordTimestamps":true},"priority":10,
	"requestId":"1b4e28ba-2fa1-11d2-883f-0016d3cca427"}`

func TestCreateTranscodeJob(t *testing.T) {
	e := newJobEnv(t)
	ids := e.library("films", "MOVIES", "Arrival (2016).mkv", "SD (1999).mkv")
	arrival, sd := ids["Arrival (2016).mkv"], ids["SD (1999).mkv"]

	// Nowhere to put anything.
	body := fmt.Sprintf(exampleJob, arrival)
	e.errViolation(e.post("/v1/transcodeJobs", e.token, body), "NO_STORAGE_LOCATION")
	e.location("ssd", 1<<40)

	dry := e.job("/v1/transcodeJobs", strings.Replace(body, `{`, `{"validateOnly":true,`, 1))
	if dry.TaskCount != 8 || e.count("SELECT count(*) FROM transcode_jobs") != 0 {
		t.Fatalf("dry run: %v", dry)
	}

	job := e.job("/v1/transcodeJobs", body)
	want := `AUDIO_RENDITION aac-stereo #1
AUDIO_RENDITION aac-stereo #2
RENDITION 480p-h264
RENDITION 720p-h264
RENDITION 1080p-h264
TRANSCRIPTION
TRICKPLAY
MARKER_DETECTION`
	tasks := e.tasks(job.Id)
	if got := describe(tasks); got != want {
		t.Errorf("tasks:\n%s", got)
	}
	if job.State != fractalv1.TranscodeJob_QUEUED || job.TaskCount != 8 || job.StorageLocationId != "ssd" ||
		job.PinnedWorkerId != "" || job.EstimatedOutputBytes <= 0 || job.Priority != 10 || job.CreatorId == "" ||
		job.SourceSummary.GetTitle() != "Arrival" || job.SourceSummary.GetDuration().GetSeconds() != 5400 {
		t.Errorf("job: %v", job)
	}
	if s := tasks[5].TranscriptionSpec; s.GetModel() != fractalv1.TranscriptionSettings_LARGE_V3 || !s.GetWordTimestamps() {
		t.Errorf("transcription: %v", s)
	}
	if s := tasks[4]; s.ProfileSpec.GetVideo().GetWidth() != 1920 || s.ProfileSpec.GetSegmentDuration().GetSeconds() != 6 ||
		s.OutputPath != arrival+"/1080p-h264/" || s.MaxAttempts != 3 {
		t.Errorf("rendition: %v", s)
	}
	if got := tasks[0].OutputPath; got != arrival+"/aac-stereo-a1/" {
		t.Errorf("audio output: %s", got)
	}

	// A repeat of the request is the same job, a different one is refused.
	if again := e.job("/v1/transcodeJobs", body); again.Id != job.Id || e.count("SELECT count(*) FROM transcode_jobs") != 1 {
		t.Errorf("repeat: %v", again)
	}
	e.errField(e.post("/v1/transcodeJobs", e.token, strings.Replace(body, `"priority":10`, `"priority":11`, 1)), "requestId")

	// Smaller sources skip the rungs that would not add to them.
	small := e.job("/v1/movies/"+sd+":transcode", `{"includeTrickplay":false,"includeMarkerDetection":false}`)
	if got := describe(e.tasks(small.Id)); got != `AUDIO_RENDITION aac-stereo #1
AUDIO_RENDITION aac-stereo #2
AUDIO_RENDITION aac-surround #1
AUDIO_RENDITION aac-surround #2
RENDITION 480p-h264
RENDITION 720p-h264 SKIPPED
RENDITION 1080p-h264 SKIPPED` || small.SkippedTaskCount != 2 {
		t.Errorf("sd:\n%s", got)
	}

	only := e.job("/v1/movies/"+sd+":transcribe", "")
	if got := describe(e.tasks(only.Id)); got != "TRANSCRIPTION" {
		t.Errorf("transcribe: %s", got)
	}

	e.createUser(e.token, "gus", "GUEST")
	member := e.signInAs("gus").AccessToken
	e.errStatus(e.post("/v1/transcodeJobs", member, body), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/transcodeJobs", member), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/movies/"+sd+":transcode", member, ""), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/movies/m_none:transcode", e.token, ""), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/transcodeJobs", e.token, `{"movieId":"m_none"}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/transcodeJobs", e.token, `{"episodeId":"`+sd+`"}`), 404, "NOT_FOUND")
	e.errField(e.post("/v1/transcodeJobs", e.token, `{}`), "movieId")
	for field, body := range map[string]string{
		"profileIds":                  `{"movieId":%q,"profileIds":["nope"]}`,
		"priority":                    `{"movieId":%q,"priority":101}`,
		"storageLocationId":           `{"movieId":%q,"storageLocationId":"nope"}`,
		"requestId":                   `{"movieId":%q,"requestId":"x"}`,
		"transcriptionOverride.model": `{"movieId":%q,"includeTranscription":true,"transcriptionOverride":{"model":"CUSTOM"}}`,
	} {
		if field == "transcriptionOverride.model" {
			field = "transcriptionOverride.customModelId"
		}
		e.errField(e.post("/v1/transcodeJobs", e.token, fmt.Sprintf(body, sd)), field)
	}
}

func TestPlacement(t *testing.T) {
	e := newJobEnv(t)
	sd := e.library("films", "MOVIES", "SD (1999).mkv")["SD (1999).mkv"]
	episodes := make([]string, 62)
	for i := range episodes {
		episodes[i] = fmt.Sprintf("Show (2008)/Season 01/Show S01E%02d.mkv", i+1)
	}
	e.library("tv", "TV_SHOWS", episodes...)
	show := decode(e.authEnv, e.get("/v1/tvShows", e.token), &fractalv1.ListTvShowsResponse{}).TvShows[0].Id
	e.location("a", 1<<40)
	e.location("b", 1<<40)

	fan := decode(e.authEnv, e.post("/v1/tvShows/"+show+":transcode", e.token, `{"priority":-10}`),
		&fractalv1.TranscodeFanOutResponse{})
	if fan.JobsCreated != 62 || len(fan.TranscodeJobs) != 62 || fan.BatchId == "" {
		t.Fatalf("fan-out: %v", fan.JobsCreated)
	}
	for _, id := range []string{"a", "b"} {
		if n := e.count("SELECT count(*) FROM transcode_jobs WHERE storage_location_id = '" + id + "'"); n != 31 {
			t.Errorf("%d jobs on %s", n, id)
		}
	}
	a := decode(e.authEnv, e.get("/v1/storageLocations/a", e.token), &fractalv1.StorageLocation{})
	if a.PendingBytes <= 0 || a.EffectiveAvailableBytes != a.AvailableBytes-a.PendingBytes {
		t.Errorf("pending: %v", a)
	}
	// A location with work on the way stays.
	e.errViolation(e.del("/v1/storageLocations/a", e.token), "STORAGE_LOCATION_IN_USE")
	listed := decode(e.authEnv, e.get(`/v1/transcodeJobs?pageSize=10&filter=batchId+%3D+"`+fan.BatchId+`"`, e.token),
		&fractalv1.ListTranscodeJobsResponse{})
	if listed.GetTotalSize() != 62 || len(listed.TranscodeJobs) != 10 || listed.NextPageToken == "" ||
		!strings.HasPrefix(listed.TranscodeJobs[0].SourceSummary.Subtitle, "S01E") {
		t.Errorf("list: %v", listed.GetTotalSize())
	}

	// Full.
	e.disks.free["a"], e.disks.free["b"] = 0, 0
	for _, id := range []string{"a", "b"} {
		e.status(e.patch("/v1/storageLocations/"+id+"?updateMask=path", e.token,
			fmt.Sprintf(`{"path":%q}`, filepath.Join(e.root, "out", id))), 200)
	}
	e.errStatus(e.post("/v1/transcodeJobs", e.token, fmt.Sprintf(`{"movieId":%q}`, sd)), 429, "RESOURCE_EXHAUSTED")
	// Naming one is still possible, unless it cannot be used.
	e.status(e.post("/v1/transcodeJobs", e.token, fmt.Sprintf(`{"movieId":%q,"storageLocationId":"a"}`, sd)), 200)
	e.status(e.patch("/v1/storageLocations/a?updateMask=enabled", e.token, `{"enabled":false}`), 200)
	e.errViolation(e.post("/v1/transcodeJobs", e.token, fmt.Sprintf(`{"movieId":%q,"storageLocationId":"a"}`, sd)),
		"STORAGE_LOCATION_UNAVAILABLE")
}

// Whatever order the profiles are named in, the audio is made first and then the
// video from the smallest picture, so that there is something to play early.
func TestTaskOrder(t *testing.T) {
	e := newJobEnv(t)
	arrival := e.library("films", "MOVIES", "Arrival (2016).mkv")["Arrival (2016).mkv"]
	e.location("ssd", 1<<40)
	job := e.job("/v1/movies/"+arrival+":transcode", `{"profileIds":["1080p-h264","aac-stereo","480p-h264","720p-h264"],
		"includeTranscription":false,"includeTrickplay":false,"includeMarkerDetection":false}`)
	if got, want := describe(e.tasks(job.Id)), `AUDIO_RENDITION aac-stereo #1
AUDIO_RENDITION aac-stereo #2
RENDITION 480p-h264
RENDITION 720p-h264
RENDITION 1080p-h264`; got != want {
		t.Errorf("tasks:\n%s", got)
	}
	if want := []string{"1080p-h264", "aac-stereo", "480p-h264", "720p-h264"}; !slices.Equal(job.ProfileIds, want) {
		t.Errorf("profiles: %v", job.ProfileIds)
	}
}

// A profile that the source is below makes nothing of it: a smaller picture, an
// SDR one for an HDR profile, fewer channels. The lowest rung takes any size.
func TestTranscodeSkips(t *testing.T) {
	root := t.TempDir()
	disks := &fakeDisks{free: map[string]int64{}, state: map[string]fractalv1.StorageLocation_State{}}
	probe := func(_ context.Context, path string) (*media.Result, error) {
		r := twoLanguages(3840, 1600)
		r.Source.Video.DynamicRange = fractalv1.VideoStream_HDR10
		if strings.Contains(path, "SD") {
			r = twoLanguages(720, 480)
			r.Source.Video.DynamicRange = fractalv1.VideoStream_SDR
			r.Source.Audio[0].Channels, r.Source.Audio[1].Channels = 2, 8
		}
		return r, nil
	}
	e := &jobEnv{authEnv: newAuthEnv(t, envOptions{browseRoots: []string{root}, probe: probe, diskProbe: disks.probe}), root: root, disks: disks}
	e.token = e.setup().AccessToken
	ids := e.library("films", "MOVIES", "Arrival (2016).mkv", "SD (1999).mkv")
	e.location("ssd", 1<<40)

	queue := func(movie string) []*fractalv1.TranscodeTask {
		job := e.job("/v1/movies/"+ids[movie]+":transcode", `{"includeTrickplay":false,"includeMarkerDetection":false}`)
		return e.tasks(job.Id)
	}
	// Enabling a seeded profile is all it takes for jobs to have it.
	for _, id := range []string{"2160p-hevc", "2160p-av1-hdr", "480p-hevc-hdr"} {
		e.status(e.patch("/v1/transcodeProfiles/"+id+"?updateMask=enabled", e.token, `{"enabled":true}`), 200)
	}

	sd := queue("SD (1999).mkv")
	if got, want := describe(sd), `AUDIO_RENDITION aac-stereo #1
AUDIO_RENDITION aac-stereo #2
AUDIO_RENDITION aac-surround #1 SKIPPED
AUDIO_RENDITION aac-surround #2
RENDITION 480p-h264
RENDITION 480p-hevc-hdr SKIPPED
RENDITION 720p-h264 SKIPPED
RENDITION 1080p-h264 SKIPPED
RENDITION 2160p-hevc SKIPPED
RENDITION 2160p-av1-hdr SKIPPED`; got != want {
		t.Fatalf("sd:\n%s", got)
	}
	for i, reason := range map[int]string{
		2: "SOURCE_SMALLER_THAN_PROFILE", 5: "SOURCE_NOT_HDR", 8: "SOURCE_SMALLER_THAN_PROFILE", 9: "SOURCE_NOT_HDR",
	} {
		if sd[i].SkipReason != reason {
			t.Errorf("%s: %s", sd[i].ProfileId, sd[i].SkipReason)
		}
	}
	// A wide 4K HDR film with surround sound is enough for all of them.
	for _, task := range queue("Arrival (2016).mkv") {
		if task.State != fractalv1.TranscodeTask_QUEUED {
			t.Errorf("%s: %s %s", task.ProfileId, task.State, task.SkipReason)
		}
	}
}

func TestSourceBitrateLimit(t *testing.T) {
	root := t.TempDir()
	disks := &fakeDisks{free: map[string]int64{}, state: map[string]fractalv1.StorageLocation_State{}}
	probe := func(context.Context, string) (*media.Result, error) {
		r := twoLanguages(1920, 1080)
		r.Source.Video.BitrateBps = 3_000_000
		return r, nil
	}
	e := &jobEnv{authEnv: newAuthEnv(t, envOptions{browseRoots: []string{root}, probe: probe, diskProbe: disks.probe}), root: root, disks: disks}
	e.token = e.setup().AccessToken
	ids := e.library("films", "MOVIES", "Arrival (2016).mkv")
	e.location("ssd", 1<<40)

	job := e.job("/v1/movies/"+ids["Arrival (2016).mkv"]+":transcode",
		`{"profileIds":["1080p-h264","480p-h264","aac-stereo"],"includeTrickplay":false,"includeMarkerDetection":false,
			"includeTranscription":false}`)
	limits := map[string]int64{"1080p-h264": 3_750_000, "480p-h264": 1_111_111}
	for _, task := range e.tasks(job.Id) {
		spec := task.ProfileSpec
		if spec.SourceBitrateLimitBps != limits[task.ProfileId] {
			t.Errorf("%s: a limit of %d", task.ProfileId, spec.SourceBitrateLimitBps)
		}
		// The profile's own numbers, or it would be stale once made.
		if task.ProfileId == "1080p-h264" && spec.Video.BitrateBps != 6_000_000 {
			t.Errorf("%s: %v", task.ProfileId, spec.Video)
		}
	}
	// The limits and 160 kb/s for each of two audio tracks, for 90 minutes.
	if want := int64((3_750_000 + 1_111_111 + 2*160_000) * 90 * 60 / 8); job.EstimatedOutputBytes > want+1<<20 {
		t.Errorf("estimated %d bytes, want about %d", job.EstimatedOutputBytes, want)
	}
}

func TestFanOut(t *testing.T) {
	e := newJobEnv(t)
	ids := e.library("films", "MOVIES", "Arrival (2016).mkv", "SD (1999).mkv")
	e.library("tv", "TV_SHOWS", "Show (2008)/Season 01/Show S01E01.mkv", "Show (2008)/Season 02/Show S02E01.mkv")
	show := decode(e.authEnv, e.get("/v1/tvShows", e.token), &fractalv1.ListTvShowsResponse{}).TvShows[0].Id
	e.location("a", 1<<40)
	fan := func(path, body string) *fractalv1.TranscodeFanOutResponse {
		t.Helper()
		return decode(e.authEnv, e.post(path, e.token, body), &fractalv1.TranscodeFanOutResponse{})
	}

	dry := fan("/v1/movies:transcode", `{"validateOnly":true,"filter":"title = \"Arrival\""}`)
	if dry.JobsCreated != 1 || e.count("SELECT count(*) FROM transcode_jobs") != 0 {
		t.Errorf("dry run: %v", dry)
	}
	e.job("/v1/movies/"+ids["Arrival (2016).mkv"]+":transcode", `{"profileIds":["480p-h264"],"includeTrickplay":false,"includeMarkerDetection":false}`)
	// What is queued already is not queued again.
	got := fan("/v1/movies:transcode", `{"skipExisting":true,"profileIds":["480p-h264"],"includeTrickplay":false,"includeMarkerDetection":false}`)
	if got.JobsCreated != 1 || got.TranscodeJobs[0].GetMovieId() != ids["SD (1999).mkv"] {
		t.Errorf("skipExisting: %v", got)
	}
	got = fan("/v1/movies:transcode", `{"skipExisting":true}`)
	if got.JobsCreated != 2 || describe(e.tasks(got.TranscodeJobs[0].Id)) != "AUDIO_RENDITION aac-stereo #1\nAUDIO_RENDITION aac-stereo #2\n"+
		"AUDIO_RENDITION aac-surround #1\nAUDIO_RENDITION aac-surround #2\n"+
		"RENDITION 720p-h264\nRENDITION 1080p-h264\nTRICKPLAY\nMARKER_DETECTION" {
		t.Errorf("the rest: %s", describe(e.tasks(got.TranscodeJobs[0].Id)))
	}
	if got = fan("/v1/movies:transcode", `{"skipExisting":true}`); got.JobsCreated != 0 || got.BatchId != "" {
		t.Errorf("nothing left: %v", got)
	}

	if got = fan("/v1/tvShows/"+show+":transcode", `{"seasonNumbers":[2],"validateOnly":true}`); got.JobsCreated != 1 ||
		got.TranscodeJobs[0].SourceSummary.SeasonNumber != 2 {
		t.Errorf("season numbers: %v", got)
	}
	req := `{"requestId":"9b4e28ba-2fa1-11d2-883f-0016d3cca427"}`
	first := fan("/v1/tvShows/"+show+"/seasons/1:transcode", req)
	if again := fan("/v1/tvShows/"+show+"/seasons/1:transcode", req); first.JobsCreated != 1 || again.BatchId != first.BatchId {
		t.Errorf("repeat: %v then %v", first.BatchId, again.BatchId)
	}
	episode := first.TranscodeJobs[0].GetEpisodeId()
	e.status(e.post("/v1/tvShows/"+show+"/seasons/1/episodes/"+episode+":transcribe", e.token, ""), 200)
	e.errStatus(e.post("/v1/tvShows/"+show+"/seasons/2/episodes/"+episode+":transcode", e.token, ""), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/tvShows/tv_none:transcode", e.token, ""), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/tvShows/"+show+"/seasons/9:transcode", e.token, ""), 404, "NOT_FOUND")
	e.errField(e.post("/v1/movies:transcode", e.token, `{"filter":"nope = 1"}`), "filter")

	// A batch is all or nothing.
	batch := fmt.Sprintf(`{"requests":[{"movieId":%q},{"movieId":"m_none"}]}`, ids["SD (1999).mkv"])
	before := e.count("SELECT count(*) FROM transcode_jobs")
	e.errStatus(e.post("/v1/transcodeJobs:batchCreate", e.token, batch), 404, "NOT_FOUND")
	e.errField(e.post("/v1/transcodeJobs:batchCreate", e.token, `{}`), "requests")
	if n := e.count("SELECT count(*) FROM transcode_jobs"); n != before {
		t.Errorf("%d jobs, want %d", n, before)
	}
	made := decode(e.authEnv, e.post("/v1/transcodeJobs:batchCreate", e.token,
		fmt.Sprintf(`{"requests":[{"movieId":%q},{"movieId":%q}]}`, ids["SD (1999).mkv"], ids["Arrival (2016).mkv"])),
		&fractalv1.BatchCreateTranscodeJobsResponse{})
	if len(made.TranscodeJobs) != 2 || made.TranscodeJobs[0].BatchId != made.TranscodeJobs[1].BatchId {
		t.Errorf("batch: %v", made)
	}
}

func TestTranscodeJobActions(t *testing.T) {
	e := newJobEnv(t)
	sd := e.library("films", "MOVIES", "SD (1999).mkv")["SD (1999).mkv"]
	e.location("a", 1<<40)
	job := e.job("/v1/movies/"+sd+":transcode", "{}")
	path := "/v1/transcodeJobs/" + job.Id
	tasks := e.tasks(job.Id)
	rung := tasks[4]
	taskPath := path + "/tasks/" + rung.Id

	w := e.patch(path+"?updateMask=priority", e.token, `{"priority":50}`)
	if got := decode(e.authEnv, w, &fractalv1.TranscodeJob{}); got.Priority != 50 {
		t.Errorf("priority: %v", got)
	}
	e.errField(e.patch(path+"?updateMask=priority", e.token, `{"priority":500}`), "transcodeJob.priority")
	e.errStatus(e.patch("/v1/transcodeJobs/j_none?updateMask=priority", e.token, `{"priority":5}`), 404, "NOT_FOUND")
	e.errStatus(e.post(path+":retry", e.token, ""), 400, "FAILED_PRECONDITION")

	// One task cancelled and retried.
	got := decode(e.authEnv, e.post(taskPath+":cancel", e.token, ""), &fractalv1.TranscodeTask{})
	if got.State != fractalv1.TranscodeTask_CANCELLED || got.EndTime == nil {
		t.Errorf("cancelled task: %v", got)
	}
	e.status(e.post(taskPath+":cancel", e.token, ""), 200)
	e.errStatus(e.post(path+"/tasks/"+tasks[6].Id+":cancel", e.token, ""), 400, "FAILED_PRECONDITION")
	got = decode(e.authEnv, e.post(taskPath+":retry", e.token, ""), &fractalv1.TranscodeTask{})
	if got.State != fractalv1.TranscodeTask_QUEUED || got.EndTime != nil {
		t.Errorf("retried task: %v", got)
	}
	e.errStatus(e.post(taskPath+":retry", e.token, ""), 400, "FAILED_PRECONDITION")
	e.errStatus(e.get(path+"/tasks/t_none", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/transcodeJobs/j_none/tasks", e.token), 404, "NOT_FOUND")

	// A failed task fails the job once nothing is left to run.
	e.exec("UPDATE transcode_tasks SET state = 5 WHERE id = ?", rung.Id)
	e.exec("UPDATE transcode_tasks SET state = 4 WHERE job_id = ? AND state = 1 AND id != ?", job.Id, tasks[0].Id)
	cancelled := decode(e.authEnv, e.post(path+"/tasks/"+tasks[0].Id+":cancel", e.token, ""), &fractalv1.TranscodeTask{})
	if cancelled.State != fractalv1.TranscodeTask_CANCELLED {
		t.Fatalf("%v", cancelled)
	}
	read := func() *fractalv1.TranscodeJob {
		t.Helper()
		return decode(e.authEnv, e.get(path, e.token), &fractalv1.TranscodeJob{})
	}
	if j := read(); j.State != fractalv1.TranscodeJob_FAILED || j.FailedTaskCount != 1 || j.EndTime == nil {
		t.Errorf("failed: %v", j)
	}
	e.errStatus(e.post(path+":cancel", e.token, ""), 400, "FAILED_PRECONDITION")
	e.errStatus(e.patch(path+"?updateMask=priority", e.token, `{"priority":1}`), 400, "FAILED_PRECONDITION")
	retried := decode(e.authEnv, e.post(path+":retry", e.token, ""), &fractalv1.TranscodeJob{})
	if retried.State != fractalv1.TranscodeJob_QUEUED || retried.FailedTaskCount != 0 || retried.EndTime != nil {
		t.Errorf("retried: %v", retried)
	}

	all := decode(e.authEnv, e.get("/v1/transcodeJobs/-/tasks?filter=state+%3D+QUEUED", e.token), &fractalv1.ListTranscodeTasksResponse{})
	if all.GetTotalSize() != 2 {
		t.Errorf("queued tasks: %d", all.GetTotalSize())
	}

	done := decode(e.authEnv, e.post(path+":cancel", e.token, ""), &fractalv1.TranscodeJob{})
	if done.State != fractalv1.TranscodeJob_CANCELLED {
		t.Errorf("cancelled: %v", done)
	}
	e.status(e.post(path+":cancel", e.token, ""), 200)

	other := e.job("/v1/movies/"+sd+":transcribe", "")
	purge := func(body string) int32 {
		t.Helper()
		return decode(e.authEnv, e.post("/v1/transcodeJobs:purge", e.token, body), &fractalv1.PurgeTranscodeJobsResponse{}).PurgedCount
	}
	if n := purge(`{"validateOnly":true}`); n != 1 || e.count("SELECT count(*) FROM transcode_jobs") != 2 {
		t.Errorf("purge dry run: %d", n)
	}
	if n := purge(`{}`); n != 1 {
		t.Errorf("purged %d", n)
	}
	e.errStatus(e.get(path, e.token), 404, "NOT_FOUND")
	e.status(e.del("/v1/transcodeJobs/"+other.Id, e.token), 200)
	e.errStatus(e.del("/v1/transcodeJobs/"+other.Id, e.token), 404, "NOT_FOUND")

	// Jobs go with their item, and are not seen from outside its library.
	last := e.job("/v1/movies/"+sd+":transcribe", "")
	e.library("other", "MOVIES", "Other (2001).mkv")
	mia := e.createUser(e.token, "mia", "MEMBER")
	e.status(e.patch("/v1/users/"+mia.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["other"]}`), 200)
	member := e.signInAs("mia").AccessToken
	e.errStatus(e.get("/v1/transcodeJobs/"+last.Id, member), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/transcodeJobs/"+last.Id+":cancel", member, ""), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/movies/"+sd+":transcode", member, ""), 404, "NOT_FOUND")
	seen := decode(e.authEnv, e.get("/v1/transcodeJobs", member), &fractalv1.ListTranscodeJobsResponse{})
	if seen.GetTotalSize() != 0 {
		t.Errorf("seen from outside: %v", seen)
	}
	e.status(e.del("/v1/movies/"+sd, e.token), 200)
	e.errStatus(e.get("/v1/transcodeJobs/"+last.Id, e.token), 404, "NOT_FOUND")
}

// errViolation expects FAILED_PRECONDITION with a violation of the type.
func (e *jobEnv) errViolation(r response, kind string) {
	e.t.Helper()
	e.errStatus(r, 400, "FAILED_PRECONDITION")
	if !strings.Contains(r.body(), `"`+kind+`"`) {
		e.t.Errorf("want the violation %s: %s", kind, r.body())
	}
}

func TestTranscodeJobEvents(t *testing.T) {
	e := newJobEnv(t)
	sd := e.library("films", "MOVIES", "SD (1999).mkv")["SD (1999).mkv"]
	e.location("a", 1<<40)
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	jobs, _ := subscribe(t, srv, "topics=transcodeJobs", e.token)
	jobs.expect("ACK", "")
	tasks, _ := subscribe(t, srv, "topics=transcodeTasks", e.token)
	tasks.expect("ACK", "")

	job := e.job("/v1/movies/"+sd+":transcode", "{}")
	if f := jobs.expect("RESOURCE_CREATED", "transcodeJobs"); f.ResourceID != job.Id || f.Payload["state"] != "QUEUED" {
		t.Errorf("created: %+v", f)
	}
	e.status(e.post("/v1/transcodeJobs/"+job.Id+":cancel", e.token, ""), 200)
	if f := tasks.expect("RESOURCE_UPDATED", "transcodeTasks"); f.ResourceType != "TranscodeTask" || f.Payload["state"] != "CANCELLED" {
		t.Errorf("task: %+v", f)
	}
	if f := jobs.expect("RESOURCE_UPDATED", "transcodeJobs"); f.Payload["state"] != "CANCELLED" {
		t.Errorf("job: %+v", f)
	}
	e.status(e.del("/v1/transcodeJobs/"+job.Id, e.token), 200)
	jobs.expect("RESOURCE_DELETED", "transcodeJobs")
}
