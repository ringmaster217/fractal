package api

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

// fakeProbe stands in for ffprobe: every file is a one-hour film, except one
// whose content is "broken".
type fakeProbe struct {
	mu     sync.Mutex
	probed []string
}

func (f *fakeProbe) probe(_ context.Context, path string) (*media.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.probed = append(f.probed, filepath.Base(path))
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if string(data) == "broken" {
		return nil, media.ErrNotMedia
	}
	return &media.Result{Source: &fractalv1.MediaSource{
		Container: "matroska",
		Duration:  &durationpb.Duration{Seconds: 3600},
		Video:     &fractalv1.VideoStream{Codec: "h264", Width: 1920, Height: 1080, DynamicRange: fractalv1.VideoStream_SDR},
		Audio:     []*fractalv1.AudioStream{{Codec: "aac", Channels: 2, LanguageCode: "en", StreamIndex: 1, IsDefault: true}},
	}}, nil
}

// take returns the files probed since the last call, sorted.
func (f *fakeProbe) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.probed
	f.probed = nil
	slices.Sort(out)
	return out
}

// catalogEnv is a server with a media directory under a browse root.
type catalogEnv struct {
	*authEnv
	root, token string
	probes      *fakeProbe
}

func newCatalogEnv(t *testing.T) *catalogEnv {
	t.Helper()
	return newCatalogEnvWith(t, envOptions{})
}

func newCatalogEnvWith(t *testing.T, eo envOptions) *catalogEnv {
	t.Helper()
	root := t.TempDir()
	probes := &fakeProbe{}
	eo.browseRoots, eo.probe = []string{root}, probes.probe
	e := newAuthEnv(t, eo)
	return &catalogEnv{authEnv: e, root: root, token: e.setup().AccessToken, probes: probes}
}

// file writes a media file below the root.
func (e *catalogEnv) file(rel, content string) string {
	e.t.Helper()
	path := filepath.Join(e.root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func (e *catalogEnv) library(id, contentType, dir string) *fractalv1.Library {
	e.t.Helper()
	full := filepath.Join(e.root, dir)
	if err := os.MkdirAll(full, 0o755); err != nil {
		e.t.Fatal(err)
	}
	return decode(e.authEnv, e.post("/v1/libraries?id="+id, e.token,
		fmt.Sprintf(`{"displayName":%q,"contentType":%q,"directories":[%q],"enabled":true}`, strings.ToUpper(id), contentType, full)),
		&fractalv1.Library{})
}

// scan scans a library and returns the finished operation and its metadata.
func (e *catalogEnv) scan(id string) (*fractalv1.Operation, *fractalv1.ScanLibraryMetadata) {
	e.t.Helper()
	op := decode(e.authEnv, e.post("/v1/libraries/"+id+":scan", e.token, ""), &fractalv1.Operation{})
	e.wait(op.Id)
	op = e.operation(e.token, op.Id)
	meta := &fractalv1.ScanLibraryMetadata{}
	if err := op.Metadata.UnmarshalTo(meta); err != nil {
		e.t.Fatal(err)
	}
	return op, meta
}

func (e *catalogEnv) getLibrary(id string) *fractalv1.Library {
	e.t.Helper()
	return decode(e.authEnv, e.get("/v1/libraries/"+id, e.token), &fractalv1.Library{})
}

// items maps the file names of a library's items to their IDs; hidden ones are
// marked with a "!".
func (e *catalogEnv) items(library string) map[string]string {
	e.t.Helper()
	rows, err := e.db.Reader().QueryContext(e.t.Context(),
		"SELECT file_path, id, missing_since IS NOT NULL FROM items WHERE library_id = ?", library)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var path, id string
		var missing bool
		if err := rows.Scan(&path, &id, &missing); err != nil {
			e.t.Fatal(err)
		}
		name := filepath.Base(path)
		if missing {
			name = "!" + name
		}
		out[name] = id
	}
	return out
}

func TestScanMovies(t *testing.T) {
	e := newCatalogEnv(t)
	e.library("films", "MOVIES", "films")
	arrival := e.file("films/Arrival (2016)/Arrival (2016).mkv", "a")
	e.file("films/Heat (1995).mkv", "h")
	e.file("films/broken.mkv", "broken")
	e.file("films/.hidden/secret.mkv", "s")
	e.file("films/notes.txt", "n")
	e.file("films/sample/sample.mkv", "s")
	e.status(e.patch("/v1/settings?updateMask=scanning.ignoredPatterns", e.token, `{"scanning":{"ignoredPatterns":["sample"]}}`), 200)

	op, meta := e.scan("films")
	if op.GetError() != nil || meta.ItemsAdded != 2 || meta.FilesDiscovered != 3 || meta.FilesProcessed != 3 {
		t.Fatalf("first scan: %v %v", op.GetError(), meta)
	}
	if got := e.probes.take(); fmt.Sprint(got) != "[Arrival (2016).mkv Heat (1995).mkv broken.mkv]" {
		t.Errorf("probed %v", got)
	}
	lib := e.getLibrary("films")
	if lib.ItemCount != 2 || lib.ScanState != fractalv1.Library_IDLE || lib.LastScanTime == nil || lib.LastScanOperationId != op.Id {
		t.Errorf("library %v", lib)
	}
	before := e.items("films")

	// A rescan with no changes probes nothing, the broken file included.
	if _, meta = e.scan("films"); meta.ItemsAdded+meta.ItemsUpdated+meta.ItemsRemoved != 0 || meta.FilesProcessed != 3 {
		t.Errorf("rescan: %v", meta)
	}
	if got := e.probes.take(); len(got) != 0 {
		t.Errorf("a rescan probed %v", got)
	}

	// A file that goes is hidden, and gets its old ID back when it returns.
	aside := filepath.Join(e.root, "aside.mkv")
	if err := os.Rename(arrival, aside); err != nil {
		t.Fatal(err)
	}
	if _, meta = e.scan("films"); meta.ItemsRemoved != 1 {
		t.Errorf("removal: %v", meta)
	}
	if got := e.items("films"); got["!Arrival (2016).mkv"] != before["Arrival (2016).mkv"] || e.getLibrary("films").ItemCount != 1 {
		t.Errorf("hidden: %v", got)
	}
	if err := os.Rename(aside, arrival); err != nil {
		t.Fatal(err)
	}
	e.scan("films")
	if got := e.items("films"); got["Arrival (2016).mkv"] != before["Arrival (2016).mkv"] {
		t.Errorf("returned: %v, was %v", got, before)
	}
	if got := e.probes.take(); len(got) != 0 {
		t.Errorf("a returned file was probed: %v", got)
	}

	// A rename keeps the ID, as does a new copy of the same film.
	if err := os.Rename(arrival, filepath.Join(e.root, "films", "Arrival.2016.1080p.mkv")); err != nil {
		t.Fatal(err)
	}
	e.scan("films")
	if got := e.items("films"); got["Arrival.2016.1080p.mkv"] != before["Arrival (2016).mkv"] || len(got) != 2 {
		t.Errorf("renamed: %v, was %v", got, before)
	}
}

func TestScanUnmountedRootRemovesNothing(t *testing.T) {
	e := newCatalogEnv(t)
	e.library("films", "MOVIES", "disk")
	e.file("disk/Heat (1995).mkv", "h")
	e.scan("films")
	before := e.items("films")

	check := func(what string) {
		t.Helper()
		op, meta := e.scan("films")
		lib := e.getLibrary("films")
		if op.GetError() == nil || meta.ItemsRemoved != 0 || lib.ScanState != fractalv1.Library_FAILED || lib.LastScanError == nil {
			t.Fatalf("%s: %v %v %v", what, op.GetError(), meta, lib)
		}
		if got := e.items("films"); fmt.Sprint(got) != fmt.Sprint(before) || lib.ItemCount != 1 {
			t.Fatalf("%s removed something: %v", what, got)
		}
	}
	disk := filepath.Join(e.root, "disk")
	if err := os.Rename(disk, disk+".away"); err != nil {
		t.Fatal(err)
	}
	check("a missing directory")
	if err := os.Mkdir(disk, 0o755); err != nil {
		t.Fatal(err)
	}
	check("an empty mount point")
}

func TestScanTvShows(t *testing.T) {
	e := newCatalogEnv(t)
	e.library("tv", "TV_SHOWS", "tv")
	e.file("tv/Breaking Bad/Season 1/S01E01.mkv", "1")
	e.file("tv/Breaking Bad/Season 1/S01E02-E03.mkv", "2")
	e.file("tv/Breaking Bad/Specials/01 - Extra.mkv", "3")
	e.file("tv/Breaking Bad/poster.mkv", "4")
	_, meta := e.scan("tv")
	if meta.ItemsAdded != 3 || meta.FilesProcessed != 4 {
		t.Fatalf("scan: %v", meta)
	}
	if n := e.count("SELECT count(*) FROM tv_shows"); n != 1 {
		t.Errorf("%d shows", n)
	}
	if n := e.count("SELECT count(*) FROM seasons"); n != 2 {
		t.Errorf("%d seasons", n)
	}
	if n := e.count("SELECT count(*) FROM episodes WHERE end_episode_number = 3 AND episode_number = 2"); n != 1 {
		t.Errorf("multi-episode: %d", n)
	}
	before := e.items("tv")
	old := filepath.Join(e.root, "tv/Breaking Bad/Season 1/S01E01.mkv")
	if err := os.Rename(old, filepath.Join(e.root, "tv/Breaking Bad/Season 1/Breaking Bad - 1x01 - Pilot.mkv")); err != nil {
		t.Fatal(err)
	}
	e.scan("tv")
	if got := e.items("tv"); got["Breaking Bad - 1x01 - Pilot.mkv"] != before["S01E01.mkv"] || len(got) != 3 {
		t.Errorf("renamed: %v, was %v", got, before)
	}
}

func TestScanWithFFprobe(t *testing.T) {
	root := t.TempDir()
	mediatest.Clip(t, filepath.Join(root, "Clip (2020).mkv"), mediatest.Options{Chapters: []string{"A", "B"}})
	e := &catalogEnv{authEnv: newAuthEnv(t, envOptions{browseRoots: []string{root}}), root: root}
	e.token = e.setup().AccessToken
	e.library("films", "MOVIES", "")
	op, meta := e.scan("films")
	if op.GetError() != nil || meta.ItemsAdded != 1 {
		t.Fatalf("%v %v", op.GetError(), meta)
	}
	if n := e.count("SELECT count(*) FROM items WHERE duration > 1900000 AND json_extract(source, '$.video.codec') = 'h264'"); n != 1 {
		t.Error("the probe was not stored")
	}
}

func TestLibraries(t *testing.T) {
	e := newCatalogEnv(t)
	films := e.library("films", "MOVIES", "films")
	e.library("tv", "TV_SHOWS", "tv")
	if films.ScanState != fractalv1.Library_IDLE || films.Etag == "" || len(films.Directories) != 1 {
		t.Errorf("created %v", films)
	}

	// Invalid input.
	dir := filepath.Join(e.root, "films")
	create := func(id, body string) response { return e.post("/v1/libraries?id="+id, e.token, body) }
	ok := fmt.Sprintf(`{"displayName":"X","contentType":"MOVIES","directories":[%q]}`, dir)
	e.errStatus(create("Films", ok), 409, "ALREADY_EXISTS")
	e.errStatus(create("", ok), 400, "INVALID_ARGUMENT")
	for _, body := range []string{
		`{"contentType":"MOVIES","directories":["` + dir + `"]}`,
		`{"displayName":"X","directories":["` + dir + `"]}`,
		`{"displayName":"X","contentType":"MOVIES"}`,
		`{"displayName":"X","contentType":"MOVIES","directories":["` + dir + `/nothing"]}`,
		fmt.Sprintf(`{"displayName":"X","contentType":"MOVIES","directories":[%q,%q]}`, dir, dir+"/"),
	} {
		e.errStatus(create("x", body), 400, "INVALID_ARGUMENT")
	}
	e.errStatus(create("x", `{"displayName":"X","contentType":"MOVIES","directories":["/etc"]}`), 403, "PERMISSION_DENIED")

	// A library directory may not be, or hold, a storage location.
	e.status(e.post("/v1/storageLocations?id=store", e.token, fmt.Sprintf(`{"path":%q,"enabled":true}`, t.TempDir())), 403)
	store := filepath.Join(e.root, "store")
	if err := os.Mkdir(store, 0o755); err != nil {
		t.Fatal(err)
	}
	e.status(e.post("/v1/storageLocations?id=store", e.token, fmt.Sprintf(`{"path":%q,"enabled":true}`, store)), 200)
	e.errStatus(create("x", fmt.Sprintf(`{"displayName":"X","contentType":"MOVIES","directories":[%q]}`, e.root)), 400, "FAILED_PRECONDITION")
	// And the reverse.
	e.errStatus(e.post("/v1/storageLocations?id=two", e.token, fmt.Sprintf(`{"path":%q}`, dir)), 400, "FAILED_PRECONDITION")

	// Update.
	e.errStatus(e.patch("/v1/libraries/films", e.token, `{"displayName":"Y"}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.patch("/v1/libraries/films?updateMask=contentType", e.token, `{"contentType":"TV_SHOWS"}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.patch("/v1/libraries/films?updateMask=displayName", e.token, `{"displayName":"Y","etag":"old"}`), 409, "ABORTED")
	updated := decode(e.authEnv, e.patch("/v1/libraries/films?updateMask=displayName", e.token, `{"displayName":"Cinema"}`), &fractalv1.Library{})
	if updated.DisplayName != "Cinema" || updated.Etag == films.Etag {
		t.Errorf("updated %v", updated)
	}
	e.errStatus(e.patch("/v1/libraries/none?updateMask=displayName", e.token, `{"displayName":"Y"}`), 404, "NOT_FOUND")

	// Permissions and visibility.
	member := e.createUser(e.token, "mia", "MEMBER")
	e.status(e.patch("/v1/users/"+member.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["tv"]}`), 200)
	session := e.signInAs("mia").AccessToken
	list := decode(e.authEnv, e.get("/v1/libraries", session), &fractalv1.ListLibrariesResponse{})
	if len(list.Libraries) != 1 || list.Libraries[0].Id != "tv" || list.GetTotalSize() != 1 {
		t.Errorf("member sees %v", list)
	}
	e.errStatus(e.get("/v1/libraries/films", session), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/libraries/tv:scan", session, ""), 403, "PERMISSION_DENIED")
	e.errStatus(e.del("/v1/libraries/tv", session), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/libraries/none:scan", e.token, ""), 404, "NOT_FOUND")
	all := decode(e.authEnv, e.get(`/v1/libraries?filter=contentType%3DMOVIES`, e.token), &fractalv1.ListLibrariesResponse{})
	if len(all.Libraries) != 1 || all.Libraries[0].Id != "films" {
		t.Errorf("filtered %v", all)
	}

	// Delete removes the catalog entries and not the files, and a member who
	// was limited to the library sees nothing rather than everything.
	file := e.file("tv/Show/S01E01.mkv", "1")
	e.scan("tv")
	e.status(e.del("/v1/libraries/tv?validateOnly=true", e.token), 200)
	e.status(e.del("/v1/libraries/tv", e.token), 200)
	if n := e.count("SELECT (SELECT count(*) FROM items) + (SELECT count(*) FROM tv_shows) + (SELECT count(*) FROM episodes)"); n != 0 {
		t.Errorf("%d rows left", n)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the source file: %v", err)
	}
	if list := decode(e.authEnv, e.get("/v1/libraries", session), &fractalv1.ListLibrariesResponse{}); len(list.Libraries) != 0 {
		t.Errorf("after the delete the member sees %v", list)
	}
}
