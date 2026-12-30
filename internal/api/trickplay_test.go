package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// sheet is a JPEG of a sheet of 2 by 2 thumbnails of 16:9.
func sheet(t *testing.T, width int) string {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 2*width, 2*width*9/16)), nil); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// thumbnail leases the trickplay task, uploads sheets for 320 and 160, and
// returns the lease to complete.
func (e *leaseEnv) thumbnail(w *fractalv1.RegisterWorkerResponse, width320 int) *fractalv1.TaskLease {
	e.t.Helper()
	leases := e.leaseTask(w, `{}`)
	if len(leases) != 1 || leases[0].Task.Type != fractalv1.TranscodeTask_TRICKPLAY {
		e.t.Fatalf("leases: %v", leases)
	}
	base := "/v1/transcodeJobs/" + leases[0].JobId + "/tasks/" + leases[0].TaskId
	for dir, width := range map[string]int{"320": width320, "160": 160} {
		// Ten minutes apart in ninety: nine thumbnails on three sheets.
		for _, n := range []string{"0", "1", "2"} {
			e.status(e.post(base+"/output/"+dir+"/sheet-"+n+".jpg", w.WorkerToken, sheet(e.t, width)), 200)
		}
	}
	e.status(e.post(base+"/output:finalize", w.WorkerToken, `{}`), 200)
	return leases[0]
}

func TestTrickplay(t *testing.T) {
	e := newLeaseEnv(t, "Arrival (2016).mkv", "Heat (1995).mkv")
	episodes := e.library("shows", "TV_SHOWS", "Show/Season 1/Show S01E01.mkv")
	episode := episodes["Show S01E01.mkv"]
	w := e.agent("box", software)
	movie := e.movies["Arrival (2016).mkv"]
	out := filepath.Join(e.root, "out", "ssd")
	e.status(e.patch("/v1/settings?updateMask=trickplay.interval,trickplay.widths,trickplay.tileColumns,trickplay.tileRows", e.token,
		`{"trickplay":{"interval":"600s","widths":[320,160],"tileColumns":2,"tileRows":2}}`), 200)
	e.createUser(e.token, "gus", "GUEST")
	guest := e.signInAs("gus").AccessToken
	kid := e.createUser(e.token, "kid", "GUEST")
	e.status(e.patch("/v1/users/"+kid.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["shows"]}`), 200)
	restricted := e.signInAs("kid").AccessToken

	path := "/v1/movies/" + movie
	info := func(path, token string) *fractalv1.TrickplayInfo {
		t.Helper()
		return decode(e.authEnv, e.get(path+"/trickplay", token), &fractalv1.TrickplayInfo{})
	}
	if got := info(path, guest); len(got.Sets) != 0 {
		t.Errorf("before: %v", got)
	}
	info("/v1/episodes/"+episode, e.token)
	e.errStatus(e.get(path+"/trickplay", restricted), 404, "NOT_FOUND")
	e.errStatus(e.get(path+"/trickplay", ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/movies/m_nope/trickplay", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/movies/"+episode+"/trickplay", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/episodes/"+movie+"/trickplay", e.token), 404, "NOT_FOUND")

	// Asking for it queues a job of one task.
	generate := path + ":generateTrickplay"
	e.errStatus(e.post(generate, guest, `{}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/movies/m_nope:generateTrickplay", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/episodes/"+movie+":generateTrickplay", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post(generate, e.token, `{"nope":1}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post(generate, e.token, `{"priority":1000}`), 400, "INVALID_ARGUMENT")
	job := e.job(generate, `{}`)
	if tasks := e.tasks(job.Id); len(tasks) != 1 || tasks[0].Type != fractalv1.TranscodeTask_TRICKPLAY ||
		tasks[0].OutputPath != movie+"/trickplay/" {
		t.Fatalf("tasks: %v", tasks)
	}

	// The sheets must be what was asked for.
	l := e.thumbnail(w, 200)
	e.errStatus(e.post(leasePath(l, "complete"), w.WorkerToken, `{"renditionOutput":{}}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post(leasePath(l, "complete"), w.WorkerToken, `{"trickplayOutput":{}}`), 400, "FAILED_PRECONDITION")
	e.status(e.post(leasePath(l, "release"), w.WorkerToken, `{}`), 200)

	srv := httptest.NewServer(e.h)
	t.Cleanup(srv.Close)
	ws, _ := subscribe(t, srv, "topics=movies/"+movie, e.token)
	ws.expect("ACK", "")
	l = e.thumbnail(w, 320)
	done := decode(e.authEnv, e.post(leasePath(l, "complete"), w.WorkerToken, `{"trickplayOutput":{}}`), &fractalv1.TranscodeTask{})
	ws.expect("RESOURCE_UPDATED", "movies/"+movie)
	if done.State != fractalv1.TranscodeTask_SUCCEEDED || done.TrickplayOutput.GetWidth() != 320 {
		t.Errorf("task: %v", done)
	}

	got := info(path, guest)
	if len(got.Sets) != 2 || got.ProducedByTaskId != l.TaskId || got.CreateTime == nil {
		t.Fatalf("info: %v", got)
	}
	set := got.Sets[1]
	if set.Width != 320 || set.Height != 180 || set.Columns != 2 || set.Rows != 2 || set.ThumbnailCount != 9 || set.SheetCount != 3 ||
		set.Interval.AsDuration().Minutes() != 10 || set.ImageFormat != "jpeg" || set.SizeBytes != int64(3*len(sheet(t, 320))) ||
		set.IndexPath != path+"/trickplay/320/index.json" || !strings.HasPrefix(set.SheetPathTemplate, path+"/trickplay/320/sheet-{index}.jpg?v=") {
		t.Errorf("set: %v", set)
	}
	m := decode(e.authEnv, e.get(path, e.token), &fractalv1.Movie{})
	if len(m.Playback.Trickplay.GetSets()) != 2 {
		t.Errorf("movie: %v", m.Playback)
	}
	location := decode(e.authEnv, e.get("/v1/storageLocations/ssd", e.token), &fractalv1.StorageLocation{})
	if location.UsedBytes == 0 || location.RenditionCount != 0 {
		t.Errorf("location: %v", location)
	}
	e.errStatus(e.do("DELETE", "/v1/storageLocations/ssd", e.token, "", ""), 400, "FAILED_PRECONDITION")

	// The index and the sheets.
	index := e.get(set.IndexPath, guest)
	e.status(index, 200)
	var parsed fractalv1.TrickplayIndex
	if err := protojson.Unmarshal(index.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	revision := set.SheetPathTemplate[strings.Index(set.SheetPathTemplate, "?v="):]
	if parsed.Width != 320 || parsed.Height != 180 || parsed.ThumbnailCount != 9 || parsed.SheetCount != 3 || parsed.Format != "jpeg" ||
		strings.Join(parsed.Sheets, " ") != "sheet-0.jpg"+revision+" sheet-1.jpg"+revision+" sheet-2.jpg"+revision {
		t.Errorf("index: %v", &parsed)
	}
	if got := index.Header().Get("Cache-Control"); got != "private, max-age=60, must-revalidate" {
		t.Errorf("index caching: %q", got)
	}
	session := e.post(path+":createPlaybackSession", e.token, `{}`)
	e.status(session, 200)
	var opened struct{ Token string }
	if err := json.Unmarshal(session.Body.Bytes(), &opened); err != nil || opened.Token == "" {
		t.Fatalf("session: %s", session.body())
	}
	byToken := e.get(set.IndexPath+"?token="+opened.Token, "")
	e.status(byToken, 200)
	if !strings.Contains(byToken.body(), "sheet-0.jpg"+revision+"&token="+opened.Token) &&
		!strings.Contains(byToken.body(), "sheet-0.jpg?token="+opened.Token) {
		t.Errorf("index by token: %s", byToken.body())
	}
	picture := e.get(path+"/trickplay/320/sheet-2.jpg"+revision, guest)
	e.status(picture, 200)
	if picture.Body.String() != sheet(t, 320) || picture.Header().Get("Content-Type") != "image/jpeg" ||
		picture.Header().Get("Cache-Control") != "private, max-age=31536000, immutable" || picture.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("sheet: %v", picture.Header())
	}
	e.status(e.get(path+"/trickplay/320/sheet-0.jpg?token="+opened.Token, ""), 200)

	// An unknown width, or sheet, is a bare 404.
	for _, p := range []string{
		"/trickplay/999/index.json", "/trickplay/999/sheet-0.jpg", "/trickplay/0320/index.json", "/trickplay/320/sheet-3.jpg",
		"/trickplay/320/sheet-00.jpg", "/trickplay/320/sheet--1.jpg", "/trickplay/320/sheet-0.webp",
	} {
		if r := e.get(path+p, e.token); r.Code != 404 || r.body() != "" {
			t.Errorf("%s: %d %q", p, r.Code, r.body())
		}
	}
	for p, token := range map[string]string{"/trickplay/320/index.json": "", "/trickplay/320/sheet-0.jpg": restricted} {
		if r := e.get(path+p, token); r.Code != 401 && r.Code != 404 {
			t.Errorf("%s: %d", p, r.Code)
		}
	}

	// What there is is not made again, until the settings ask for another.
	again := func() (made int) {
		t.Helper()
		got := decode(e.authEnv, e.post("/v1/movies:transcode", e.token, `{"skipExisting":true,"validateOnly":true,
			"includeTrickplay":true,"includeTranscription":false,"includeMarkerDetection":false}`), &fractalv1.TranscodeFanOutResponse{})
		for _, job := range got.TranscodeJobs {
			if job.GetMovieId() == movie && job.IncludeTrickplay {
				made++
			}
		}
		return made
	}
	if n := again(); n != 0 {
		t.Errorf("made again: %d", n)
	}
	e.status(e.patch("/v1/settings?updateMask=trickplay.interval", e.token, `{"trickplay":{"interval":"300s"}}`), 200)
	if n := again(); n != 1 {
		t.Errorf("after a new interval: %d", n)
	}

	// Deleting.
	del := path + "/trickplay"
	e.errStatus(e.do("DELETE", del, guest, "", ""), 403, "PERMISSION_DENIED")
	e.errStatus(e.do("DELETE", "/v1/movies/m_nope/trickplay", e.token, "", ""), 404, "NOT_FOUND")
	e.errStatus(e.do("DELETE", "/v1/episodes/"+movie+"/trickplay", e.token, "", ""), 404, "NOT_FOUND")
	e.errStatus(e.do("DELETE", "/v1/episodes/"+episode+"/trickplay", e.token, "", ""), 404, "NOT_FOUND")
	files := filepath.Join(out, movie, "trickplay", "320", "sheet-0.jpg")
	if _, err := os.Stat(files); err != nil {
		t.Fatal(err)
	}
	e.status(e.do("DELETE", del, e.token, "", ""), 200)
	ws.expect("RESOURCE_UPDATED", "movies/"+movie)
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
	if got := info(path, e.token); len(got.Sets) != 0 {
		t.Errorf("after: %v", got)
	}
	e.errStatus(e.do("DELETE", del, e.token, "", ""), 404, "NOT_FOUND")

	// Deleting the movie takes its sheets with it.
	e.status(e.patch("/v1/settings?updateMask=trickplay.interval", e.token, `{"trickplay":{"interval":"600s"}}`), 200)
	e.job(generate, `{}`)
	l = e.thumbnail(w, 320)
	e.status(e.post(leasePath(l, "complete"), w.WorkerToken, `{"trickplayOutput":{}}`), 200)
	e.status(e.do("DELETE", path, e.token, "", ""), 200)
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
}
