package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const settle = 400 * time.Millisecond

// automate runs scan automation on the server until the test ends.
func (e *catalogEnv) automate(o catalog.Automation) {
	e.t.Helper()
	if o.Settle == 0 {
		o.Settle = settle
	}
	o.Tick = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.authEnv.library.RunAutomation(ctx, o)
	}()
	e.t.Cleanup(func() {
		cancel()
		<-done
	})
}

func (e *catalogEnv) scanning(body, mask string) {
	e.t.Helper()
	e.status(e.patchSettings(e.token, mask, `{"scanning":`+body+`}`), 200)
}

// until waits for the library's items to be those named.
func (e *catalogEnv) until(library string, names ...string) {
	e.t.Helper()
	slices.Sort(names)
	var have []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		have = have[:0]
		for name := range e.items(library) {
			have = append(have, name)
		}
		slices.Sort(have)
		if slices.Equal(have, names) && e.getLibrary(library).ScanState == fractalv1.Library_IDLE {
			return
		}
	}
	e.t.Fatalf("items %v, want %v", have, names)
}

// copySlowly writes a file a piece at a time, calling during halfway.
func copySlowly(t *testing.T, path string, during func()) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		if _, err := f.WriteString("part of a film\n"); err != nil {
			t.Fatal(err)
		}
		if i == 4 && during != nil {
			during()
		}
		time.Sleep(settle / 4)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestWatchedCopyProbedOnce(t *testing.T) {
	e := newCatalogEnv(t)
	e.file("films/Old (1990).mkv", "old")
	e.library("films", "MOVIES", "films")
	e.scan("films")
	e.probes.take()
	e.scanning(`{"watchFilesystem":true,"scanOnStartup":false}`, "scanning.watchFilesystem,scanning.scanOnStartup")
	e.automate(catalog.Automation{})

	time.Sleep(settle)
	copySlowly(t, filepath.Join(e.root, "films/Big (2000).mkv"), nil)
	// A file still being written holds up no other.
	e.until("films", "Big (2000).mkv", "Old (1990).mkv")
	if got := e.probes.take(); !slices.Equal(got, []string{"Big (2000).mkv"}) {
		t.Errorf("probed %v", got)
	}

	// A new directory is watched, with what is in it already.
	e.file("staging/In/Moved (2001).mkv", "moved")
	if err := os.Rename(filepath.Join(e.root, "staging/In"), filepath.Join(e.root, "films/In")); err != nil {
		t.Fatal(err)
	}
	e.until("films", "Big (2000).mkv", "Old (1990).mkv", "Moved (2001).mkv")
	e.file("films/In/Later (2002).mkv", "later")
	e.until("films", "Big (2000).mkv", "Old (1990).mkv", "Moved (2001).mkv", "Later (2002).mkv")
	// Deleting is seen too.
	if err := os.Remove(filepath.Join(e.root, "films/In/Later (2002).mkv")); err != nil {
		t.Fatal(err)
	}
	e.until("films", "Big (2000).mkv", "Old (1990).mkv", "Moved (2001).mkv", "!Later (2002).mkv")

	// Switched off, nothing is watched, without a restart.
	e.scanning(`{"watchFilesystem":false}`, "scanning.watchFilesystem")
	time.Sleep(settle)
	e.probes.take()
	e.file("films/Unseen (2003).mkv", "unseen")
	time.Sleep(3 * settle)
	if got := e.probes.take(); len(got) != 0 {
		t.Errorf("probed %v though not watching", got)
	}
}

func TestScheduledScans(t *testing.T) {
	e := newCatalogEnv(t)
	e.scanning(`{"scanOnStartup":false,"scanInterval":"0s"}`, "scanning.scanOnStartup,scanning.scanInterval")
	e.file("films/Old (1990).mkv", "old")
	e.library("films", "MOVIES", "films")
	e.automate(catalog.Automation{})
	time.Sleep(settle)
	if got := e.probes.take(); len(got) != 0 {
		t.Fatalf("probed %v with no scans due", got)
	}

	// An interval set now takes effect now: the library was never scanned. A
	// scan that meets a file being written leaves it, and probes it once after.
	copySlowly(t, filepath.Join(e.root, "films/Big (2000).mkv"), func() {
		e.scanning(`{"scanInterval":"3600s"}`, "scanning.scanInterval")
	})
	e.until("films", "Big (2000).mkv", "Old (1990).mkv")
	if got := e.probes.take(); !slices.Equal(got, []string{"Big (2000).mkv", "Old (1990).mkv"}) {
		t.Errorf("probed %v", got)
	}

	// The next is an interval later.
	old := e.file("films/Next (2002).mkv", "next")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	time.Sleep(settle)
	if got := e.probes.take(); len(got) != 0 {
		t.Fatalf("probed %v early", got)
	}
	e.clock.Advance(2 * time.Hour)
	e.token = e.signInOK().AccessToken
	e.until("films", "Big (2000).mkv", "Old (1990).mkv", "Next (2002).mkv")
	e.token = e.signInOK().AccessToken
}

// A scan that someone asks for takes every file, however new.
func TestAskedScanTakesEverything(t *testing.T) {
	e := newCatalogEnv(t)
	e.automate(catalog.Automation{Settle: time.Hour})
	e.file("films/New (2000).mkv", "new")
	e.library("films", "MOVIES", "films")
	_, meta := e.scan("films")
	if meta.FilesDiscovered != 1 || len(e.items("films")) != 1 {
		t.Errorf("%v, items %v", meta, e.items("films"))
	}
}

func TestScanOnStartup(t *testing.T) {
	e := newCatalogEnv(t)
	e.scanning(`{"scanInterval":"0s"}`, "scanning.scanInterval")
	e.file("films/Old (1990).mkv", "old")
	e.library("films", "MOVIES", "films")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(e.root, "films/Old (1990).mkv"), past, past); err != nil {
		t.Fatal(err)
	}
	e.automate(catalog.Automation{})
	e.until("films", "Old (1990).mkv")
}

// A library the system will not watch is scanned instead.
func TestWatchLimit(t *testing.T) {
	e := newCatalogEnv(t)
	e.file("films/a/Old (1990).mkv", "old")
	e.file("films/b/Other (1991).mkv", "other")
	e.library("films", "MOVIES", "films")
	e.scan("films")
	e.scanning(`{"watchFilesystem":true,"scanOnStartup":false,"scanInterval":"0s"}`,
		"scanning.watchFilesystem,scanning.scanOnStartup,scanning.scanInterval")
	e.automate(catalog.Automation{MaxWatches: 1, Fallback: time.Hour})
	time.Sleep(settle)
	e.file("films/a/New (2000).mkv", "new")
	time.Sleep(2 * settle)
	if len(e.items("films")) != 2 {
		t.Fatalf("found by watching: %v", e.items("films"))
	}
	e.clock.Advance(2 * time.Hour)
	e.token = e.signInOK().AccessToken
	e.until("films", "Old (1990).mkv", "Other (1991).mkv", "New (2000).mkv")
}

func TestRenamedFiles(t *testing.T) {
	e := newCatalogEnv(t)
	old := e.file("films/Draft (2000).mkv", "the film")
	e.library("films", "MOVIES", "films")
	e.scan("films")
	id := e.items("films")["Draft (2000).mkv"]
	e.status(e.post(myStates+"/"+id+":markPlayed", e.token, ""), 200)
	e.probes.take()

	// Renamed and moved: the same item, without being probed again, and found
	// by its new name.
	moved := filepath.Join(e.root, "films/Better/The Film (2000).mkv")
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(old, moved); err != nil {
		t.Fatal(err)
	}
	_, meta := e.scan("films")
	if got := e.items("films"); len(got) != 1 || got["The Film (2000).mkv"] != id {
		t.Fatalf("items: %v", got)
	}
	if got := e.probes.take(); len(got) != 0 || meta.ItemsUpdated != 1 || meta.ItemsRemoved != 0 {
		t.Errorf("probed %v, %v", got, meta)
	}
	movie := decode(e.authEnv, e.get("/v1/movies/"+id+"?view=FULL", e.token), &fractalv1.Movie{})
	if movie.Title != "The Film" || !movie.UserState.GetPlayed() || movie.GetSource().GetFilePath() != moved {
		t.Errorf("movie: %v", movie)
	}

	// Two files alike cannot be told apart by size and time.
	a := e.file("films/A (2001).mkv", "same")
	b := e.file("films/B (2002).mkv", "same")
	past := time.Now().Add(-time.Hour)
	for _, path := range []string{a, b} {
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	e.scan("films")
	before := e.items("films")
	for from, to := range map[string]string{a: "films/C (2003).mkv", b: "films/D (2004).mkv"} {
		if err := os.Rename(from, filepath.Join(e.root, to)); err != nil {
			t.Fatal(err)
		}
	}
	e.scan("films")
	after := e.items("films")
	if after["C (2003).mkv"] == before["A (2001).mkv"] || after["!A (2001).mkv"] != before["A (2001).mkv"] {
		t.Errorf("guessed: %v then %v", before, after)
	}
}

func TestMarkerDetectionOnScan(t *testing.T) {
	e := newCatalogEnv(t)
	store := filepath.Join(e.root, "store")
	if err := os.Mkdir(store, 0o755); err != nil {
		t.Fatal(err)
	}
	e.status(e.post("/v1/storageLocations?id=store", e.token, fmt.Sprintf(`{"path":%q,"enabled":true}`, store)), 200)
	e.status(e.patchSettings(e.token, "markers.autoDetectOnScan", `{"markers":{"autoDetectOnScan":true}}`), 200)
	e.file("tv/Show/Season 1/Show S01E01.mkv", "one")
	e.library("tv", "TV_SHOWS", "tv")
	e.scan("tv")
	jobs := func() []*fractalv1.TranscodeJob {
		return decode(e.authEnv, e.get("/v1/transcodeJobs", e.token), &fractalv1.ListTranscodeJobsResponse{}).TranscodeJobs
	}
	got := jobs()
	if len(got) != 1 || got[0].GetEpisodeId() != e.items("tv")["Show S01E01.mkv"] {
		t.Fatalf("jobs: %v", got)
	}
	// Nothing new, nothing queued.
	e.scan("tv")
	if got := jobs(); len(got) != 1 {
		t.Errorf("jobs: %v", got)
	}
}
