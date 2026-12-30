package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// finish leases every task there is for a new worker and completes it with an
// output of one segment.
func (e *leaseEnv) finish(w *fractalv1.RegisterWorkerResponse) {
	e.t.Helper()
	for {
		leases := e.leaseTask(w, `{}`)
		if len(leases) == 0 {
			return
		}
		e.stage(w, leases[0])
		e.status(e.post(leasePath(leases[0], "complete"), w.WorkerToken, completion(leases[0], 1)), 200)
	}
}

func TestRenditions(t *testing.T) {
	e := newLeaseEnv(t, "Arrival (2016).mkv", "Heat (1995).mkv")
	w := e.agent("box", software)
	movie := e.movies["Arrival (2016).mkv"]
	out := filepath.Join(e.root, "out", "ssd")
	queue := func() { e.queue("Arrival (2016).mkv", `,"includeTranscription":false`) }
	queue()
	e.finish(w)

	path := "/v1/movies/" + movie
	get := func() *fractalv1.PlaybackInfo {
		t.Helper()
		return decode(e.authEnv, e.get(path, e.token), &fractalv1.Movie{}).Playback
	}
	p := get()
	if p.State != fractalv1.PlaybackInfo_READY || len(p.VideoRenditions) != 1 || len(p.AudioRenditions) != 2 ||
		p.ManifestPath != path+"/dash/manifest.mpd" || p.TotalSizeBytes != 24 || p.LastTranscodeTime == nil {
		t.Fatalf("playback: %v", p)
	}
	if v := p.VideoRenditions[0]; v.ProducedByWorkerId != "box" || v.SizeBytes != 8 || v.StorageLocationId != p.StorageLocationId {
		t.Errorf("video: %v", v)
	}
	if list := e.get("/v1/movies?filter=playback.state%3DREADY", e.token).body(); !strings.Contains(list, movie) {
		t.Errorf("filtered: %s", list)
	}
	profile := func() *fractalv1.TranscodeProfile {
		return decode(e.authEnv, e.get("/v1/transcodeProfiles/720p-h264", e.token), &fractalv1.TranscodeProfile{})
	}
	if n := profile().RenditionCount; n != 1 {
		t.Errorf("rendition count: %d", n)
	}
	location := decode(e.authEnv, e.get("/v1/storageLocations/"+p.StorageLocationId, e.token), &fractalv1.StorageLocation{})
	if location.RenditionCount != 3 || location.UsedBytes != 24 {
		t.Errorf("location: %v", location)
	}
	e.errStatus(e.do("DELETE", "/v1/storageLocations/"+p.StorageLocationId, e.token, "", ""), 400, "FAILED_PRECONDITION")

	// What exists is not made again, until its profile encodes differently.
	again := func() (profiles []string) {
		t.Helper()
		got := decode(e.authEnv, e.post("/v1/movies:transcode", e.token, `{"skipExisting":true,
			"profileIds":["720p-h264","aac-stereo"],"includeTrickplay":false,"includeMarkerDetection":false,
			"includeTranscription":false,"validateOnly":true}`), &fractalv1.TranscodeFanOutResponse{})
		for _, job := range got.TranscodeJobs {
			if job.GetMovieId() == movie {
				profiles = append(profiles, job.ProfileIds...)
			}
		}
		return profiles
	}
	if got := again(); got != nil {
		t.Errorf("made again: %v", got)
	}
	patch := func(body string) {
		t.Helper()
		e.status(e.do("PATCH", "/v1/transcodeProfiles/720p-h264?updateMask=video.bitrateBps,displayName", e.token, body, ""), 200)
	}
	patch(`{"displayName":"Renamed","video":{"bitrateBps":"3000000"}}`)
	if got := get().State; got != fractalv1.PlaybackInfo_READY {
		t.Errorf("after a new name: %v", got)
	}
	patch(`{"video":{"bitrateBps":"2000000"}}`)
	if got := get().State; got != fractalv1.PlaybackInfo_STALE {
		t.Errorf("after a new bitrate: %v", got)
	}
	if got := again(); strings.Join(got, " ") != "720p-h264" {
		t.Errorf("remade: %v", got)
	}

	// Made again, it is current, and the files are the new ones.
	queue()
	e.finish(w)
	if got := get(); got.State != fractalv1.PlaybackInfo_READY || len(got.VideoRenditions) != 1 {
		t.Errorf("remade: %v", got)
	}

	// Deleting.
	del := path + ":deleteRenditions"
	e.createUser(e.token, "gus", "GUEST")
	e.errStatus(e.post(del, e.signInAs("gus").AccessToken, `{}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/movies/m_nope:deleteRenditions", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/episodes/"+movie+":deleteRenditions", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post(del, e.token, `{"nope":1}`), 400, "INVALID_ARGUMENT")
	rendition := filepath.Join(out, movie, "720p-h264", "init.mp4")
	if _, err := os.Stat(rendition); err != nil {
		t.Fatal(err)
	}
	gone := decode(e.authEnv, e.post(del, e.token, `{"profileIds":["720p-h264"]}`), &fractalv1.DeleteRenditionsResponse{})
	if gone.DeletedCount != 1 || gone.FreedBytes != 8 {
		t.Errorf("deleted: %v", gone)
	}
	if _, err := os.Stat(rendition); !os.IsNotExist(err) {
		t.Errorf("file left: %v", err)
	}
	if got := get(); got.State != fractalv1.PlaybackInfo_PARTIAL || len(got.VideoRenditions) != 0 {
		t.Errorf("after: %v", got)
	}
	gone = decode(e.authEnv, e.post(del, e.token, `{}`), &fractalv1.DeleteRenditionsResponse{})
	if gone.DeletedCount != 2 {
		t.Errorf("deleted the rest: %v", gone)
	}
	if got := get(); got.State != fractalv1.PlaybackInfo_NOT_TRANSCODED || got.ManifestPath != "" {
		t.Errorf("after all: %v", got)
	}
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}

	// Renditions of a file that has since changed are stale.
	queue()
	e.finish(w)
	source := filepath.Join(e.root, "films", "Arrival (2016).mkv")
	scan := func() {
		t.Helper()
		e.wait(decode(e.authEnv, e.post("/v1/libraries/films:scan", e.token, ""), &fractalv1.Operation{}).Id)
	}
	if err := os.WriteFile(source, []byte("a better copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	scan()
	if got := get(); got.State != fractalv1.PlaybackInfo_STALE {
		t.Errorf("after a new file: %v", got)
	}
	// With the setting on, they go when the file does.
	e.status(e.do("PATCH", "/v1/settings?updateMask=transcoding.deleteRenditionsOnSourceRemoval", e.token,
		`{"transcoding":{"deleteRenditionsOnSourceRemoval":true}}`, ""), 200)
	if err := os.Rename(source, source+".gone"); err != nil {
		t.Fatal(err)
	}
	scan()
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
	if err := os.Rename(source+".gone", source); err != nil {
		t.Fatal(err)
	}
	scan()
	if got := get(); got.State != fractalv1.PlaybackInfo_NOT_TRANSCODED {
		t.Errorf("after the file came back: %v", got)
	}

	// Deleting the movie takes its renditions with it.
	queue()
	e.finish(w)
	e.status(e.do("DELETE", path, e.token, "", ""), 200)
	if _, err := os.Stat(filepath.Join(out, movie)); !os.IsNotExist(err) {
		t.Errorf("directory left: %v", err)
	}
}
