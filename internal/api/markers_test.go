package api

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// printed is the fingerprint of an episode's start as a worker sends it: sound
// of its own, with what all of them share from item at.
func printed(seed uint64, at int) string {
	noise := func(seed uint64, n int) []uint32 {
		r := rand.New(rand.NewPCG(seed, 3))
		out := make([]uint32, n)
		for i := range out {
			out[i] = r.Uint32()
		}
		return out
	}
	items := noise(seed, 2000)
	copy(items[at:], noise(1000, 250))
	data := binary.LittleEndian.AppendUint32(nil, items[0])
	for _, v := range items[1:] {
		data = binary.LittleEndian.AppendUint32(data, v)
	}
	return base64.StdEncoding.EncodeToString(data)
}

func (e *authEnv) markers(token, item string) []*fractalv1.Marker {
	e.t.Helper()
	return decode(e, e.get(item+"/markers", token), &fractalv1.ListMarkersResponse{}).Markers
}

// describeMarkers is each marker as "TYPE SOURCE start-end".
func describeMarkers(markers []*fractalv1.Marker) string {
	var out []string
	for _, m := range markers {
		s := fmt.Sprintf("%s %s %d-%d", m.Type, m.Source, int(m.StartTime.AsDuration().Seconds()), int(m.EndTime.AsDuration().Seconds()))
		if !m.Enabled {
			s += " off"
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

func TestMarkers(t *testing.T) {
	e := newLeaseEnv(t, "Arrival (2016).mkv")
	movie := e.movies["Arrival (2016).mkv"]
	episodes := e.library("shows", "TV_SHOWS", "Show/Season 1/Show S01E01.mkv", "Show/Season 1/Show S01E02.mkv",
		"Show/Season 1/Show S01E03.mkv")
	var show string
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT DISTINCT tv_show_id FROM episodes").Scan(&show); err != nil {
		t.Fatal(err)
	}
	e.createUser(e.token, "gus", "GUEST")
	guest := e.signInAs("gus").AccessToken
	editor := e.createUser(e.token, "ed", "ADMIN")
	e.status(e.patch("/v1/users/"+editor.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["shows"]}`), 200)
	restricted := e.signInAs("ed").AccessToken

	path := "/v1/movies/" + movie
	base := path + "/markers"

	// Making, reading and changing them by hand.
	created := decode(e.authEnv, e.post(base, e.token, `{"type":"CREDITS","startTime":"5000s","endTime":"5400s"}`), &fractalv1.Marker{})
	if created.GetMovieId() != movie || created.Source != fractalv1.Marker_MANUAL || !created.Enabled ||
		created.SkipToTime.AsDuration() != 5400*time.Second || !strings.HasPrefix(created.Id, "mk_") || created.Etag == "" {
		t.Errorf("created: %v", created)
	}
	intro := decode(e.authEnv, e.post(base, e.token, `{"type":"INTRO","startTime":"10s","endTime":"70s","skipToTime":"72s"}`), &fractalv1.Marker{})
	if got := describeMarkers(e.markers(guest, path)); got != "INTRO MANUAL 10-70; CREDITS MANUAL 5000-5400" {
		t.Errorf("list: %s", got)
	}
	page := decode(e.authEnv, e.get(base+"?pageSize=1", guest), &fractalv1.ListMarkersResponse{})
	next := decode(e.authEnv, e.get(base+"?pageSize=1&pageToken="+page.NextPageToken, guest), &fractalv1.ListMarkersResponse{})
	if page.GetTotalSize() != 2 || len(next.Markers) != 1 || next.Markers[0].Id != created.Id || next.NextPageToken != "" {
		t.Errorf("pages: %v %v", page, next)
	}
	one := base + "/" + created.Id
	if got := decode(e.authEnv, e.get(one, guest), &fractalv1.Marker{}); got.Etag != created.Etag {
		t.Errorf("get: %v", got)
	}
	// The end moves, and the skip time with it unless one was set.
	moved := decode(e.authEnv, e.patch(one+"?updateMask=endTime", e.token, `{"endTime":"5300s"}`), &fractalv1.Marker{})
	if moved.SkipToTime.AsDuration() != 5300*time.Second || moved.Etag == created.Etag {
		t.Errorf("moved: %v", moved)
	}
	kept := decode(e.authEnv, e.patch(base+"/"+intro.Id+"?updateMask=endTime,enabled", e.token, `{"endTime":"71s","enabled":false}`), &fractalv1.Marker{})
	if kept.SkipToTime.AsDuration() != 72*time.Second || kept.Enabled {
		t.Errorf("kept: %v", kept)
	}
	item := decode(e.authEnv, e.get(path, e.token), &fractalv1.Movie{})
	if item.Playback.GetMarkerCount() != 1 {
		t.Errorf("marker count: %v", item.Playback)
	}

	for _, c := range []struct{ body, field string }{
		{`{}`, "marker.type"},
		{`{"type":"INTRO","endTime":"5s"}`, "marker.startTime"},
		{`{"type":"INTRO","startTime":"5s"}`, "marker.endTime"},
		{`{"type":"INTRO","startTime":"-1s","endTime":"5s"}`, "marker.startTime"},
		{`{"type":"INTRO","startTime":"5s","endTime":"5s"}`, "marker.endTime"},
		{`{"type":"INTRO","startTime":"5s","endTime":"5500s"}`, "marker.endTime"},
		{`{"type":"INTRO","startTime":"5s","endTime":"9s","skipToTime":"1s"}`, "marker.skipToTime"},
	} {
		e.errField(e.post(base, e.token, c.body), c.field)
	}
	e.errStatus(e.patch(one+"?updateMask=bogus", e.token, `{}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.patch(one, e.token, `{"endTime":"1s"}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.patch(one+"?updateMask=endTime", e.token, `{"endTime":"1s","etag":"old"}`), 409, "ABORTED")
	e.errStatus(e.get(base+"?pageSize=-1", e.token), 400, "INVALID_ARGUMENT")
	for _, r := range []func(string) response{
		func(token string) response {
			return e.post(base, token, `{"type":"INTRO","startTime":"1s","endTime":"2s"}`)
		},
		func(token string) response { return e.patch(one+"?updateMask=endTime", token, `{"endTime":"9s"}`) },
		func(token string) response { return e.del(one, token) },
	} {
		e.errStatus(r(""), 401, "UNAUTHENTICATED")
		e.errStatus(r(guest), 403, "PERMISSION_DENIED")
		e.errStatus(r(restricted), 404, "NOT_FOUND")
	}
	e.errStatus(e.get(base, ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.get(base, restricted), 404, "NOT_FOUND")
	e.errStatus(e.get(one, restricted), 404, "NOT_FOUND")
	e.errStatus(e.get(base+"/mk_nope", e.token), 404, "NOT_FOUND")
	e.errStatus(e.del(base+"/mk_nope", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/episodes/"+movie+"/markers", e.token), 404, "NOT_FOUND")
	e.status(e.del(base+"/"+intro.Id, e.token), 200)
	e.errStatus(e.get(base+"/"+intro.Id, e.token), 404, "NOT_FOUND")

	// Detection. A movie's task looks for credits; what a person set stays.
	worker := e.agent("m", `,"capabilities":{"supportsMarkerDetection":true}`)
	for _, url := range []string{path + ":detectMarkers", "/v1/tvShows/" + show + "/seasons/1:detectMarkers", "/v1/episodes/" + episodes["Show S01E01.mkv"] + ":detectMarkers"} {
		e.errStatus(e.post(url, "", `{}`), 401, "UNAUTHENTICATED")
		e.errStatus(e.post(url, guest, `{}`), 403, "PERMISSION_DENIED")
	}
	e.errStatus(e.post(path+":detectMarkers", restricted, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/tvShows/"+show+"/seasons/9:detectMarkers", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/movies/m_nope:detectMarkers", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post(path+":detectMarkers", e.token, `{"priority":"high"}`), 400, "INVALID_ARGUMENT")

	finish := func(body string) *fractalv1.MarkerDetectionSummary {
		t.Helper()
		leases := e.leaseTask(worker, `{}`)
		if len(leases) != 1 || leases[0].Task.Type != fractalv1.TranscodeTask_MARKER_DETECTION {
			t.Fatalf("leases: %v", leases)
		}
		task := decode(e.authEnv, e.post(leasePath(leases[0], "complete"), worker.WorkerToken, body), &fractalv1.TranscodeTask{})
		if task.State != fractalv1.TranscodeTask_SUCCEEDED {
			t.Fatalf("task: %v", task)
		}
		return task.MarkerOutput
	}
	const credits = `{"markerOutput":{},"markers":[{"type":"CREDITS","startTime":"5100s","endTime":"5400s","confidence":0.9},
		{"type":"PREVIEW","startTime":"1s","endTime":"2s","confidence":1},{"type":"INTRO","startTime":"1s","endTime":"30s","confidence":0.2}]}`
	job := e.job(path+":detectMarkers", `{"priority":2}`)
	if got := describe(e.tasks(job.Id)); got != "MARKER_DETECTION" || job.Priority != 2 {
		t.Errorf("job: %s", got)
	}
	// The credits were set by hand; PREVIEW is not looked for, and the intro is
	// not sure enough.
	if got := finish(credits); got.MarkersCreated != 0 || got.MarkersSkippedManual != 1 || got.FingerprintEmitted || got.IntroDetectionPending {
		t.Errorf("summary: %v", got)
	}
	if got := describeMarkers(e.markers(e.token, path)); got != "CREDITS MANUAL 5000-5300" {
		t.Errorf("after detection: %s", got)
	}
	e.status(e.del(one, e.token), 200)
	e.job(path+":detectMarkers", `{}`)
	if got := finish(credits); got.MarkersCreated != 1 || got.MarkersSkippedManual != 0 {
		t.Errorf("summary: %v", got)
	}
	found := e.markers(e.token, path)
	if describeMarkers(found) != "CREDITS DETECTED 5100-5400" || found[0].Confidence != 0.9 || found[0].ProducedByTaskId == "" {
		t.Errorf("detected: %v", found)
	}
	// Again changes nothing.
	e.job(path+":detectMarkers", `{}`)
	finish(credits)
	if again := e.markers(e.token, path); len(again) != 1 || again[0].Id != found[0].Id {
		t.Errorf("again: %v", again)
	}
	// One a person deletes is not made again.
	e.status(e.del(base+"/"+found[0].Id, e.token), 200)
	e.job(path+":detectMarkers", `{}`)
	if got := finish(credits); got.MarkersCreated != 0 {
		t.Errorf("dismissed: %v", got)
	}
	if got := e.markers(e.token, path); len(got) != 0 {
		t.Errorf("dismissed: %v", got)
	}

	// What a completion says is checked.
	e.job(path+":detectMarkers", `{}`)
	lease := e.leaseTask(worker, `{}`)[0]
	for _, body := range []string{
		`{"markerOutput":{},"markers":[{"type":"CREDITS","startTime":"9s","endTime":"1s"}]}`,
		`{"markerOutput":{},"markers":[{"type":"CREDITS","startTime":"1s","endTime":"9s","confidence":7}]}`,
		`{"markerOutput":{},"fingerprints":[{"items":"YWI="}]}`,
	} {
		e.errStatus(e.post(leasePath(lease, "complete"), worker.WorkerToken, body), 400, "INVALID_ARGUMENT")
	}
	e.status(e.post(leasePath(lease, "complete"), worker.WorkerToken, `{"markerOutput":{}}`), 200)

	// The episodes of a season share an intro, which appears once two have been
	// heard.
	fan := decode(e.authEnv, e.post("/v1/tvShows/"+show+"/seasons/1:detectMarkers", e.token, `{}`), &fractalv1.TranscodeFanOutResponse{})
	if fan.JobsCreated != 3 {
		t.Fatalf("fan out: %v", fan)
	}
	offsets := []int{100, 400, 0}
	heard := map[string]int{}
	listen := func(number int) *fractalv1.MarkerDetectionSummary {
		t.Helper()
		leases := e.leaseTask(worker, `{}`)
		if len(leases) != 1 {
			t.Fatalf("leases: %v", leases)
		}
		var episode string
		if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT item_id FROM transcode_jobs WHERE id = ?", leases[0].JobId).
			Scan(&episode); err != nil {
			t.Fatal(err)
		}
		if !leases[0].Task.MarkerDetectionSpec.EmitFingerprint {
			t.Errorf("spec: %v", leases[0].Task.MarkerDetectionSpec)
		}
		at := offsets[number]
		heard[episode] = at
		body, err := json.Marshal(map[string]any{"markerOutput": map[string]any{}, "fingerprints": []any{
			map[string]any{"startTime": "0s", "duration": "600s", "items": printed(uint64(number+1), at)},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return decode(e.authEnv, e.post(leasePath(leases[0], "complete"), worker.WorkerToken, string(body)), &fractalv1.TranscodeTask{}).MarkerOutput
	}
	if got := listen(0); !got.IntroDetectionPending || !got.FingerprintEmitted || got.MarkersCreated != 0 {
		t.Errorf("first: %v", got)
	}
	if got := listen(1); got.IntroDetectionPending || got.MarkersCreated != 1 {
		t.Errorf("second: %v", got)
	}
	check := func() {
		t.Helper()
		for episode, at := range heard {
			// An item is 1365/11025 s: the shared part starts at at and is 250 long.
			start := time.Duration(at) * time.Second * 1365 / 11025
			got := e.markers(guest, "/v1/episodes/"+episode)
			if len(got) != 1 || got[0].Type != fractalv1.Marker_INTRO || got[0].Source != fractalv1.Marker_DETECTED ||
				got[0].GetEpisodeId() != episode || got[0].Confidence < 0.9 ||
				(got[0].StartTime.AsDuration()-start).Abs() > 2*time.Second ||
				(got[0].EndTime.AsDuration()-start-32*time.Second).Abs() > 2*time.Second {
				t.Errorf("intro of the episode sharing from %v: %s", start, describeMarkers(got))
			}
		}
	}
	check()
	if got := listen(2); got.IntroDetectionPending || got.MarkersCreated != 1 {
		t.Errorf("third: %v", got)
	}
	check()

	// A manual intro is not touched by another run.
	episode := "/v1/episodes/" + episodes["Show S01E01.mkv"]
	mine := e.markers(e.token, episode)[0]
	e.status(e.patch(episode+"/markers/"+mine.Id+"?updateMask=startTime", e.token, `{"startTime":"1s"}`), 200)
	before := e.markers(e.token, episode)
	e.job(episode+":detectMarkers", `{}`)
	leases := e.leaseTask(worker, `{}`)
	done := decode(e.authEnv, e.post(leasePath(leases[0], "complete"), worker.WorkerToken,
		`{"markerOutput":{},"fingerprints":[{"items":"`+printed(1, 100)+`"}]}`), &fractalv1.TranscodeTask{})
	after := e.markers(e.token, episode)
	if done.MarkerOutput.MarkersSkippedManual != 1 || !slices.EqualFunc(before, after, func(a, b *fractalv1.Marker) bool {
		return a.Etag == b.Etag && a.Source == fractalv1.Marker_MANUAL
	}) {
		t.Errorf("manual: %v %v", done.MarkerOutput, after)
	}
	// What has been looked at is not looked at again by a fan-out that skips.
	tasks := func(include bool) (n int32) {
		t.Helper()
		got := decode(e.authEnv, e.post("/v1/tvShows/"+show+":transcode", e.token, fmt.Sprintf(
			`{"skipExisting":true,"includeTranscription":false,"includeTrickplay":false,"includeMarkerDetection":%t,"validateOnly":true}`,
			include)), &fractalv1.TranscodeFanOutResponse{})
		for _, j := range got.TranscodeJobs {
			n += j.TaskCount
		}
		return n
	}
	if with, without := tasks(true), tasks(false); with != without {
		t.Errorf("tasks with detection %d, without %d", with, without)
	}

	// Chapters that say what they hold become markers at the next scan.
	e.exec(`UPDATE items SET source = json_set(source, '$.chapters', json('[
		{"index":0,"title":"Opening","startTime":"60s","endTime":"120s"},
		{"index":1,"title":"Chapter 2","startTime":"120s","endTime":"4000s"},
		{"index":2,"title":"End  Credits","startTime":"4000s","endTime":"4500s"},
		{"index":3,"title":"Credits","startTime":"5200s","endTime":"5400s"}]')) WHERE id = ?`, movie)
	rescan := func() {
		t.Helper()
		op := decode(e.authEnv, e.post("/v1/libraries/films:scan", e.token, ""), &fractalv1.Operation{})
		e.wait(op.Id)
	}
	rescan()
	derived := e.markers(e.token, path)
	// But not where a person has deleted one.
	if describeMarkers(derived) != "INTRO CHAPTER_DERIVED 60-120; CREDITS CHAPTER_DERIVED 4000-4500" || derived[0].Confidence != 0 {
		t.Errorf("chapters: %s", describeMarkers(derived))
	}
	rescan()
	if again := e.markers(e.token, path); len(again) != 2 || again[0].Etag != derived[0].Etag {
		t.Errorf("chapters again: %v", again)
	}
	// They are preferred to what is detected.
	e.job(path+":detectMarkers", `{}`)
	if got := finish(`{"markerOutput":{},"markers":[{"type":"CREDITS","startTime":"5000s","endTime":"5400s","confidence":0.9}]}`); got.MarkersCreated != 0 {
		t.Errorf("over chapters: %v", got)
	}

	// A file that is replaced loses what was read from it, not what was made.
	e.post(base, e.token, `{"type":"RECAP","startTime":"1s","endTime":"30s"}`)
	if err := os.WriteFile(filepath.Join(e.root, "films", "Arrival (2016).mkv"), []byte("another cut"), 0o600); err != nil {
		t.Fatal(err)
	}
	rescan()
	if got := describeMarkers(e.markers(e.token, path)); got != "RECAP MANUAL 1-30" {
		t.Errorf("replaced: %s", got)
	}
}
