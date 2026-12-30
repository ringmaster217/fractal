package api

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// dialogue is what is said in a film: the content of its transcript, and the
// same as a subtitle file that shows it late.
func dialogue(seed uint64, late time.Duration) (transcript, srt string) {
	words := strings.Fields(`the a to and you of it is that in was for we on have with this be not are they but what from
		she him her there been one all would when which more if out so up said about into than them can only other new
		some could time these two may then do first any now such like our over man me even most made after also did many
		before must through back years where much your way well down should because each just those people mister how`)
	r := rand.New(rand.NewPCG(seed, 7))
	stamp := func(d time.Duration) string {
		return fmt.Sprintf("%02d:%02d:%02d,%03d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60, d.Milliseconds()%1000)
	}
	var segments []string
	var file strings.Builder
	at := 10 * time.Second
	for i := range 40 {
		var said, heard []string
		start := at
		for range 4 + r.IntN(6) {
			w := words[r.IntN(len(words))]
			heard = append(heard, fmt.Sprintf(`{"startTime":"%.3fs","endTime":"%.3fs","text":%q}`, at.Seconds(), (at+300*time.Millisecond).Seconds(), w))
			said = append(said, w)
			at += 300 * time.Millisecond
		}
		segments = append(segments, fmt.Sprintf(`{"startTime":"%.3fs","endTime":"%.3fs","text":%q,"words":[%s]}`,
			start.Seconds(), at.Seconds(), strings.Join(said, " "), strings.Join(heard, ",")))
		fmt.Fprintf(&file, "%d\n%s --> %s\n%s\n\n", i+1, stamp(start+late), stamp(at+late), strings.Join(said, " "))
		at += time.Duration(1+r.IntN(4)) * time.Second
	}
	return `{"languageCode":"en","segments":[` + strings.Join(segments, ",") + `]}`, file.String()
}

func (e *authEnv) aligned(token, op string) *fractalv1.AlignmentResult {
	e.t.Helper()
	e.wait(op)
	done := e.operation(token, op)
	out := &fractalv1.AlignmentResult{}
	if done.GetResponse() == nil {
		e.t.Fatalf("operation: %v", done)
	}
	if err := done.GetResponse().UnmarshalTo(out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// corrected reports whether an offset moves cues 2.4 seconds earlier.
func corrected(offset time.Duration) bool {
	return (offset + 2400*time.Millisecond).Abs() < 300*time.Millisecond
}

// settled waits for what the server does by itself.
func settled(t *testing.T, done func() bool) {
	t.Helper()
	for range 500 {
		if done() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("it did not happen")
}

func TestSubtitleAlignment(t *testing.T) {
	e := newLeaseEnv(t, "Arrival (2016).mkv", "Heat (1995).mkv")
	movie, heat := e.movies["Arrival (2016).mkv"], e.movies["Heat (1995).mkv"]
	episode := e.library("shows", "TV_SHOWS", "Show/Season 1/Show S01E01.mkv")["Show S01E01.mkv"]
	e.createUser(e.token, "gus", "GUEST")
	guest := e.signInAs("gus").AccessToken
	editor := e.createUser(e.token, "ed", "ADMIN")
	e.status(e.patch("/v1/users/"+editor.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["shows"]}`), 200)
	restricted := e.signInAs("ed").AccessToken

	path := "/v1/movies/" + movie
	transcript, lateSRT := dialogue(1, 2400*time.Millisecond)
	_, unrelatedSRT := dialogue(2, 0)
	upload := func(metadata, content string) *fractalv1.SubtitleTrack {
		t.Helper()
		return e.track(e.upload(path+"/subtitles", e.token, metadata, []byte(content)))
	}
	get := func(id string) *fractalv1.SubtitleTrack {
		t.Helper()
		return e.track(e.get(path+"/subtitles/"+id, e.token))
	}
	late := upload(`{"languageCode":"en","autoAlign":true}`, lateSRT)
	manual := upload(`{"languageCode":"en","displayLabel":"By hand"}`, lateSRT)
	manual = e.track(e.patch(path+"/subtitles/"+manual.Id+"?updateMask=timing.offset", e.token, `{"timing":{"offset":"1s"}}`))
	one := path + "/subtitles/" + late.Id

	// Nothing can be done before the film has been heard.
	for _, url := range []string{one + ":autoAlign", path + ":alignSubtitles", path + ":generateSubtitles", "/v1/episodes/" + episode + ":alignSubtitles"} {
		r := e.post(url, e.token, `{}`)
		e.errStatus(r, 400, "FAILED_PRECONDITION")
		if !strings.Contains(r.body(), "TRANSCRIPT_MISSING") {
			t.Errorf("%s: %s", url, r.body())
		}
		e.errStatus(e.post(url, guest, `{}`), 403, "PERMISSION_DENIED")
		e.errStatus(e.post(url, "", `{}`), 401, "UNAUTHENTICATED")
	}
	for _, url := range []string{one + ":autoAlign", path + ":alignSubtitles", path + ":generateSubtitles"} {
		e.errStatus(e.post(url, restricted, `{}`), 404, "NOT_FOUND")
	}
	e.errStatus(e.post(path+"/subtitles/sub_nope:autoAlign", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/movies/m_nope:alignSubtitles", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/movies/"+episode+":generateSubtitles", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post(one+":autoAlign", e.token, `{"minConfidence":1.5}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post(path+":alignSubtitles", e.token, `{"searchWindow":"-1s"}`), 400, "INVALID_ARGUMENT")
	if got := get(late.Id); got.SyncState != fractalv1.SubtitleTrack_UNADJUSTED || got.LastAlignment != nil {
		t.Errorf("uploaded before the transcript: %v", got)
	}

	// Once it has, the tracks are aligned by themselves, but not one that a
	// person has set.
	worker := e.agent("gpu", software)
	e.job(path+":transcribe", `{}`)
	lease := e.transcribed(worker, transcript)
	e.status(e.post(leasePath(lease, "complete"), worker.WorkerToken, said), 200)
	settled(t, func() bool { return get(late.Id).SyncState == fractalv1.SubtitleTrack_AUTO_ALIGNED })
	got := get(late.Id)
	if r := got.LastAlignment; !corrected(got.Timing.Offset.AsDuration()) || got.Timing.RateFactor != 1 || !r.Applied || r.Confidence < 0.9 ||
		r.TotalCueCount != 40 || r.MatchedCueCount < 36 || r.TranscriptLanguageCode != "en" || r.AlignTime == nil {
		t.Errorf("aligned: %v", got)
	}
	if text := e.get(got.ContentPath+"?format=SRT", e.token).body(); !strings.Contains(text, "00:00:1") {
		t.Errorf("content: %.80q", text)
	}
	if m := get(manual.Id); m.SyncState != fractalv1.SubtitleTrack_MANUAL || m.Timing.Offset.AsDuration() != time.Second || m.LastAlignment != nil {
		t.Errorf("manual: %v", m)
	}

	// A preview changes nothing.
	other := upload(`{"languageCode":"en","displayLabel":"Another"}`, lateSRT)
	run := func(id, body string) *fractalv1.AlignmentResult {
		t.Helper()
		op := decode(e.authEnv, e.post(path+"/subtitles/"+id+":autoAlign", e.token, body), &fractalv1.Operation{})
		return e.aligned(e.token, op.Id)
	}
	preview := run(other.Id, `{}`)
	if preview.Applied || preview.NotAppliedReason != "" || !corrected(preview.Offset.AsDuration()) || preview.Confidence < 0.9 {
		t.Errorf("preview: %v", preview)
	}
	if after := get(other.Id); after.Etag != other.Etag || after.SyncState != fractalv1.SubtitleTrack_UNADJUSTED || after.LastAlignment != nil ||
		after.Timing.Offset.AsDuration() != 0 {
		t.Errorf("after a preview: %v", after)
	}

	// What is not sure enough, or too far off, is told and not applied.
	wrong := upload(`{"languageCode":"en","displayLabel":"Wrong film"}`, unrelatedSRT)
	if r := run(wrong.Id, `{"apply":true,"allowRateAdjustment":true}`); r.Applied || r.Confidence > 0.3 || !strings.Contains(r.NotAppliedReason, "confidence") {
		t.Errorf("unrelated: %v", r)
	}
	if after := get(wrong.Id); after.SyncState != fractalv1.SubtitleTrack_UNADJUSTED || after.LastAlignment.GetNotAppliedReason() == "" ||
		after.Timing.Offset.AsDuration() != 0 {
		t.Errorf("unrelated: %v", after)
	}
	e.status(e.patchSettings(e.token, "subtitles.maxAutoOffset", `{"subtitles":{"maxAutoOffset":"2s"}}`), 200)
	if r := run(other.Id, `{"apply":true,"searchWindow":"60s"}`); r.Applied || !strings.Contains(r.NotAppliedReason, "beyond") {
		t.Errorf("too far: %v", r)
	}
	e.status(e.patchSettings(e.token, "subtitles.maxAutoOffset", `{"subtitles":{"maxAutoOffset":"300s"}}`), 200)
	if r := run(other.Id, `{"apply":true,"minConfidence":0.5}`); !r.Applied || !corrected(r.Offset.AsDuration()) {
		t.Errorf("applied: %v", r)
	}
	if after := get(other.Id); after.SyncState != fractalv1.SubtitleTrack_AUTO_ALIGNED || !corrected(after.Timing.Offset.AsDuration()) {
		t.Errorf("applied: %v", after)
	}

	// An upload may ask for it, and all of a film's tracks may be done at once.
	asked := upload(`{"languageCode":"en","displayLabel":"Asked","autoAlign":true}`, lateSRT)
	settled(t, func() bool { return get(asked.Id).SyncState == fractalv1.SubtitleTrack_AUTO_ALIGNED })

	generated := e.track(e.post(path+":generateSubtitles", e.token, `{"maxLineLength":30}`))
	if generated.Origin != fractalv1.SubtitleTrack_GENERATED || generated.DisplayLabel != "English (auto-generated)" || generated.IsDefault ||
		generated.SyncState != fractalv1.SubtitleTrack_UNADJUSTED || generated.Format != fractalv1.SubtitleTrack_WEBVTT || generated.CueCount < 20 {
		t.Errorf("generated: %v", generated)
	}
	e.errStatus(e.post(path+"/subtitles/"+generated.Id+":autoAlign", e.token, `{}`), 400, "FAILED_PRECONDITION")
	for _, body := range []string{`{"languageCode":"fr"}`, `{"maxLineLength":5}`, `{"maxLinesPerCue":9}`, `{"languageCode":"!"}`} {
		e.errStatus(e.post(path+":generateSubtitles", e.token, body), 400, "INVALID_ARGUMENT")
	}

	op := decode(e.authEnv, e.post(path+":alignSubtitles", e.token, `{}`), &fractalv1.Operation{})
	e.wait(op.Id)
	done := e.operation(e.token, op.Id)
	all, meta := &fractalv1.AlignSubtitlesResponse{}, &fractalv1.AlignSubtitlesMetadata{}
	if err := done.GetResponse().UnmarshalTo(all); err != nil {
		t.Fatal(err, done)
	}
	if err := done.Metadata.UnmarshalTo(meta); err != nil {
		t.Fatal(err)
	}
	// Every track but the generated one: the hand-set one too, when asked for.
	if len(all.Alignments) != 5 || meta.TotalCount != 5 || meta.ProcessedCount != 5 || meta.ItemId != movie {
		t.Errorf("all: %v %v", meta, all)
	}
	for _, a := range all.Alignments {
		if a.SubtitleId == generated.Id || a.Result.Applied {
			t.Errorf("all: %v", a)
		}
	}

	// A sidecar file found by a scan is aligned as it comes in.
	if err := os.WriteFile(filepath.Join(e.root, "films", "Arrival (2016).en.srt"), []byte(lateSRT), 0o600); err != nil {
		t.Fatal(err)
	}
	scan := decode(e.authEnv, e.post("/v1/libraries/films:scan", e.token, ""), &fractalv1.Operation{})
	e.wait(scan.Id)
	var sidecar *fractalv1.SubtitleTrack
	for _, track := range e.tracks(e.token, path) {
		if track.Origin == fractalv1.SubtitleTrack_SIDECAR {
			sidecar = track
		}
	}
	if sidecar == nil || sidecar.SyncState != fractalv1.SubtitleTrack_AUTO_ALIGNED || !corrected(sidecar.Timing.Offset.AsDuration()) {
		t.Errorf("sidecar: %v", sidecar)
	}

	// A film's only track in a language is its default.
	e.job("/v1/movies/"+heat+":transcribe", `{}`)
	lease = e.transcribed(worker, transcript)
	e.status(e.post(leasePath(lease, "complete"), worker.WorkerToken, said), 200)
	only := e.track(e.post("/v1/movies/"+heat+":generateSubtitles", e.token, `{"languageCode":"en-GB","displayLabel":"Mine"}`))
	if !only.IsDefault || only.LanguageCode != "en-GB" || only.DisplayLabel != "Mine" {
		t.Errorf("only: %v", only)
	}
}
