package api

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transfer"
)

const allScopes = `"SETTINGS","LIBRARIES","STORAGE_LOCATIONS","TRANSCODE_PROFILES","WORKER_CONFIG","USERS",` +
	`"WATCH_STATES","SUBTITLES","MARKERS","CATALOG_METADATA","TRANSCODE_HISTORY"`

// finished waits for an operation that a request started.
func (e *catalogEnv) finished(r response) *fractalv1.Operation {
	e.t.Helper()
	op := decode(e.authEnv, r, &fractalv1.Operation{})
	e.wait(op.Id)
	return e.operation(e.token, op.Id)
}

func (e *catalogEnv) export(body string) *fractalv1.Export {
	e.t.Helper()
	op := e.finished(e.post("/v1/exports", e.token, body))
	out := &fractalv1.Export{}
	if op.GetError() != nil {
		e.t.Fatal(op.GetError())
	}
	if err := op.GetResponse().UnmarshalTo(out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

// download returns an export's archive.
func (e *catalogEnv) download(x *fractalv1.Export, token string) []byte {
	e.t.Helper()
	r := e.get(x.ContentPath, token)
	e.status(r, 200)
	data := r.Body.Bytes()
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != x.Sha256 || int64(len(data)) != x.SizeBytes || r.Header().Get("Content-Type") != "application/zstd" {
		e.t.Errorf("checksum, size or type: %v %v", x, r.Header())
	}
	return data
}

// importing runs an import of a file below the browse root.
func (e *catalogEnv) importing(archive []byte, extra string) (*fractalv1.Operation, *fractalv1.Import) {
	e.t.Helper()
	path := filepath.Join(e.root, "incoming.tar.zst")
	if err := os.WriteFile(path, archive, 0o600); err != nil {
		e.t.Fatal(err)
	}
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	op := e.finished(e.post("/v1/imports", e.token, fmt.Sprintf(`{"sourceUri":%q,%s}`, uri, extra)))
	meta := &fractalv1.ImportMetadata{}
	if err := op.Metadata.UnmarshalTo(meta); err != nil {
		e.t.Fatal(err)
	}
	return op, decode(e.authEnv, e.get("/v1/imports/"+meta.ImportId, e.token), &fractalv1.Import{})
}

// entries reads an archive.
func entries(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	z, err := zstd.NewReader(bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out := map[string]string{}
	for r := tar.NewReader(z); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = string(data)
	}
}

func makeArchive(t *testing.T, files ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	z, err := zstd.NewWriter(&out)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(z)
	for _, h := range files {
		content := h.Linkname
		if h.Typeflag == tar.TypeSymlink {
			content = ""
		} else {
			h.Linkname = ""
			h.Typeflag = tar.TypeReg
			h.Size = int64(len(content))
		}
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// file is an archive entry with its content in Linkname.
func entry(name, content string) tar.Header { return tar.Header{Name: name, Linkname: content} }

// dump is everything that an import may write.
func (e *catalogEnv) dump() string {
	e.t.Helper()
	var out strings.Builder
	for _, table := range []string{
		"settings", "libraries", "storage_locations", "transcode_profiles", "users", "api_keys", "items", "movies", "tv_shows",
		"seasons", "episodes", "watch_states", "subtitle_tracks", "markers", "transcode_jobs", "transcode_tasks", "worker_pools", "workers",
	} {
		rows, err := e.db.Reader().QueryContext(e.t.Context(), "SELECT * FROM "+table+" ORDER BY 1, 2")
		if err != nil {
			e.t.Fatal(err)
		}
		columns, err := rows.Columns()
		if err != nil {
			e.t.Fatal(err)
		}
		for rows.Next() {
			values := make([]any, len(columns))
			into := make([]any, len(columns))
			for i := range values {
				into[i] = &values[i]
			}
			if err := rows.Scan(into...); err != nil {
				e.t.Fatal(err)
			}
			// The administrator's own sign-ins go on while the import runs.
			if table == "users" {
				for i, name := range columns {
					if name == "last_sign_in_time" {
						values[i] = nil
					}
				}
			}
			fmt.Fprintln(&out, table, values)
		}
		if err := rows.Err(); err != nil {
			e.t.Fatal(err)
		}
		_ = rows.Close()
	}
	return out.String()
}

// server is one with a film and a show under root/media.
func transferServer(t *testing.T, renamed bool) (e *catalogEnv, movie, other, episode, show string) {
	t.Helper()
	e = newCatalogEnv(t)
	second := "media/films/Heat (1995).mkv"
	if renamed {
		second = "media/films/1995/Heat.Directors.Cut (1995).mkv"
	}
	e.file("media/films/Arrival (2016).mkv", "arrival")
	e.file(second, "heat")
	e.file("media/tv/Show/Season 1/Show S01E02.mkv", "episode")
	e.library("films", "MOVIES", "media/films")
	e.library("tv", "TV_SHOWS", "media/tv")
	e.scan("films")
	e.scan("tv")
	items := e.items("films")
	movie, other = items["Arrival (2016).mkv"], items[filepath.Base(second)]
	episode = e.items("tv")["Show S01E02.mkv"]
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT tv_show_id FROM episodes WHERE id = ?", episode).Scan(&show); err != nil {
		t.Fatal(err)
	}
	// As a lookup would have found them.
	e.exec("UPDATE movies SET tmdb_id = 949, metadata_state = 2 WHERE id = ?", other)
	e.exec("UPDATE tv_shows SET tmdb_id = 77, metadata_state = 2 WHERE id = ?", show)
	return e, movie, other, episode, show
}

func TestExportImport(t *testing.T) {
	a, movie, other, episode, show := transferServer(t, false)
	admin := decode(a.authEnv, a.get("/v1/users/me", a.token), &fractalv1.User{})
	member := a.createUser(a.token, "mary", "MEMBER")
	mary := a.signInAs("mary").AccessToken
	a.status(a.post("/v1/users/me/apiKeys", mary, `{"displayName":"tv"}`), 200)
	a.status(a.post(myStates+"/"+movie+":markPlayed", a.token, ""), 200)
	a.status(a.post(myStates+"/"+other+":markPlayed", mary, ""), 200)
	a.status(a.post(myStates+"/"+episode+":markPlayed", mary, ""), 200)
	a.status(a.patch(myStates+"/"+show+"?updateMask=favorite&allowMissing=true", mary, `{"favorite":true}`), 200)
	a.status(a.upload("/v1/movies/"+movie+"/subtitles", a.token, `{"languageCode":"en"}`, []byte(arrivalSRT)), 200)
	a.status(a.post("/v1/movies/"+movie+"/markers", a.token, `{"type":"CREDITS","startTime":"3000s","endTime":"3600s"}`), 200)
	a.status(a.patch("/v1/movies/"+movie+"?updateMask=overview,metadataLocked", a.token, `{"overview":"Edited by hand.","metadataLocked":true}`), 200)
	a.status(a.patchSettings(a.token, "serverName", `{"serverName":"Old box"}`), 200)
	a.status(a.post("/v1/transcodeProfiles?id=mine", a.token,
		`{"displayName":"Mine","kind":"VIDEO","video":{"codec":"H264","width":640,"height":360,"bitrateBps":"800000"}}`), 200)
	a.status(a.post("/v1/storageLocations?id=disk", a.token,
		fmt.Sprintf(`{"path":%q,"enabled":true}`, filepath.Join(a.root, "media"))), 400)
	a.status(a.post("/v1/workerPools?id=pool", a.token, `{"displayName":"Pool","maxWorkers":2}`), 200)

	full := a.export(`{"scopes":[` + allScopes + `],"includeCredentials":true}`)
	if full.State != fractalv1.Export_SUCCEEDED || full.FormatVersion != "mediaserver-export-1" || !full.IncludeCredentials ||
		full.ExpireTime.AsTime().Sub(full.CompleteTime.AsTime()) != 7*24*time.Hour || full.RecordCounts["watchStates"] != 4 ||
		full.RecordCounts["subtitles"] != 1 || full.RecordCounts["markers"] != 1 || full.RecordCounts["users"] != 2 {
		t.Fatalf("export: %v", full)
	}
	archive := a.download(full, a.token)
	if files := entries(t, archive); !strings.Contains(files["users.ndjson"], "argon2id") ||
		strings.Contains(files["items.ndjson"], a.root) || !strings.Contains(files["items.ndjson"], `"path":"Arrival (2016).mkv"`) {
		t.Errorf("files: %v", files)
	}

	// A new server: other IDs, another root, and one film elsewhere and
	// renamed, to be found by its provider ID.
	b, movie2, other2, episode2, show2 := transferServer(t, true)
	if movie2 == movie || show2 == show {
		t.Fatal("IDs are the same")
	}
	owner := decode(b.authEnv, b.get("/v1/users/me", b.token), &fractalv1.User{})
	mapping := fmt.Sprintf(`"userIdMapping":{%q:%q}`, admin.Id, owner.Id)

	before := b.dump()
	op, imp := b.importing(archive, `"mode":"MERGE","validateOnly":true,`+mapping)
	if op.GetError() != nil || imp.State != fractalv1.Import_SUCCEEDED || !imp.ValidateOnly {
		t.Fatalf("validation: %v %v", op.GetError(), imp)
	}
	if imp.MatchedCount != 4 || imp.UnmatchedCount != 0 || imp.RecordCounts["watchStates"] != 4 || imp.RecordCounts["subtitles"] != 1 {
		t.Errorf("validation found: %v", imp)
	}
	if after := b.dump(); after != before {
		t.Errorf("validation wrote:\n%s\nwas:\n%s", after, before)
	}

	op, imp = b.importing(archive, `"mode":"MERGE",`+mapping)
	if op.GetError() != nil || imp.State != fractalv1.Import_SUCCEEDED || imp.RecordCounts["watchStates"] != 4 {
		t.Fatalf("import: %v %v", op.GetError(), imp)
	}
	state := func(token, id string) *fractalv1.WatchState {
		return decode(b.authEnv, b.get(myStates+"/"+id, token), &fractalv1.WatchState{})
	}
	if !state(b.token, movie2).Played {
		t.Error("the owner's history did not come")
	}
	mary2 := b.signInAs("mary").AccessToken // the password came with its hash
	if !state(mary2, other2).Played || !state(mary2, episode2).Played || !state(mary2, show2).Favorite {
		t.Error("a member's history did not come")
	}
	if got := decode(b.authEnv, b.get("/v1/users/me", mary2), &fractalv1.User{}); got.Id != member.Id {
		t.Errorf("mary: %v", got)
	}
	got := decode(b.authEnv, b.get("/v1/movies/"+movie2+"?view=FULL", b.token), &fractalv1.Movie{})
	if got.Overview != "Edited by hand." || !got.MetadataLocked {
		t.Errorf("metadata: %v", got)
	}
	tracks := decode(b.authEnv, b.get("/v1/movies/"+movie2+"/subtitles", b.token), &fractalv1.ListSubtitleTracksResponse{}).Subtitles
	if len(tracks) != 1 || tracks[0].LanguageCode != "en" {
		t.Fatalf("subtitles: %v", tracks)
	}
	if r := b.get("/v1/movies/"+movie2+"/subtitles/"+tracks[0].Id+"/content?format=SRT", b.token); !strings.Contains(r.body(), "Louise?") {
		t.Errorf("content: %d %s", r.Code, r.body())
	}
	if m := b.markers(b.token, "/v1/movies/"+movie2); len(m) != 1 || m[0].Type != fractalv1.Marker_CREDITS {
		t.Errorf("markers: %v", m)
	}
	b.status(b.get("/v1/transcodeProfiles/mine", b.token), 200)
	b.status(b.get("/v1/workerPools/pool", b.token), 200)
	if s := b.settings(b.token); s.ServerName == "Old box" {
		t.Error("MERGE replaced the settings")
	}

	// Again, it adds nothing; REPLACE takes the archive's side.
	if _, imp = b.importing(archive, `"mode":"MERGE",`+mapping); imp.RecordCounts["watchStates"] != 0 ||
		imp.RecordCounts["subtitles"] != 0 || imp.RecordCounts["markers"] != 0 {
		t.Errorf("merged again: %v", imp)
	}
	b.status(b.post(myStates+"/"+movie2+":markUnplayed", b.token, ""), 200)
	if _, imp = b.importing(archive, `"mode":"REPLACE",`+mapping); imp.State != fractalv1.Import_SUCCEEDED {
		t.Fatalf("replace: %v", imp)
	}
	if !state(b.token, movie2).Played || b.settings(b.token).ServerName != "Old box" {
		t.Errorf("replaced: %v", imp)
	}
	if m := b.markers(b.token, "/v1/movies/"+movie2); len(m) != 1 {
		t.Errorf("markers: %v", m)
	}

	// Without the mapping the owner's history is nobody's, and says so.
	c, movie3, _, _, _ := transferServer(t, false)
	_, imp = c.importing(archive, `"mode":"MERGE","scopes":["WATCH_STATES","USERS"]`)
	if !slices.ContainsFunc(imp.UnmatchedSamples, func(s string) bool { return strings.Contains(s, "userIdMapping") }) {
		t.Errorf("unmapped: %v", imp)
	}
	if !slices.ContainsFunc(imp.Users, func(u *fractalv1.ImportUser) bool {
		return u.Outcome == fractalv1.ImportUser_UNMATCHED && u.ArchiveUserId != "" && u.Username != "" && u.LocalUserId == ""
	}) || !slices.ContainsFunc(imp.Users, func(u *fractalv1.ImportUser) bool {
		return u.Outcome == fractalv1.ImportUser_CREATED && u.Username == "mary" && u.LocalUserId != ""
	}) {
		t.Errorf("accounts: %v", imp.Users)
	}
	c.errStatus(c.get(myStates+"/"+movie3, c.token), 404, "NOT_FOUND") // not given to someone by name

	list := decode(b.authEnv, b.get("/v1/imports?pageSize=2", b.token), &fractalv1.ListImportsResponse{})
	if len(list.Imports) != 2 || list.GetTotalSize() != 4 || list.NextPageToken == "" {
		t.Errorf("imports: %v", list)
	}
}

func TestImportFetchesURL(t *testing.T) {
	e, _, _, _, _ := transferServer(t, false)
	archive := e.download(e.export(`{"scopes":["SETTINGS"]}`), e.token)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/a" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	secret := strings.Replace(srv.URL, "http://", "http://user:secret@", 1)
	op := e.finished(e.post("/v1/imports", e.token, `{"sourceUri":"`+secret+`/a","mode":"MERGE"}`))
	imported := &fractalv1.Import{}
	if op.GetError() != nil {
		t.Fatal(op.GetError())
	}
	if err := op.GetResponse().UnmarshalTo(imported); err != nil || strings.Contains(imported.SourceUri, "secret") {
		t.Errorf("%v %v", imported, err)
	}
	if op := e.finished(e.post("/v1/imports", e.token, `{"sourceUri":"`+srv.URL+`/b","mode":"MERGE"}`)); op.GetError() == nil {
		t.Error("a missing archive imported")
	}
}

func TestImportRefusals(t *testing.T) {
	e := newCatalogEnvWith(t, envOptions{importLimits: transfer.Limits{Download: 1 << 16, Expanded: 1 << 12, Entries: 4}})
	manifest := func(version string) tar.Header {
		b, err := json.Marshal(map[string]any{"formatVersion": version})
		if err != nil {
			t.Fatal(err)
		}
		return entry("manifest.json", string(b))
	}
	good := manifest("mediaserver-export-1")
	for name, c := range map[string]struct {
		archive []byte
		want    string
	}{
		"newer format": {makeArchive(t, manifest("mediaserver-export-2")), "format"},
		"not zstd":     {[]byte("hello"), "archive"},
		"no manifest":  {makeArchive(t, entry("users.ndjson", "")), "manifest"},
		"climbing":     {makeArchive(t, good, entry("../escape", "x")), "unexpected"},
		"climbing id":  {makeArchive(t, good, entry("subtitles/../../escape", "x")), "unexpected"},
		"absolute":     {makeArchive(t, good, entry("/etc/passwd", "x")), "unexpected"},
		"a link":       {makeArchive(t, good, tar.Header{Name: "users.ndjson", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}), "plain"},
		"twice":        {makeArchive(t, good, good), "twice"},
		"too much":     {makeArchive(t, good, entry("users.ndjson", strings.Repeat(" ", 8192))), "more than"},
		"too many": {makeArchive(t, good, entry("users.ndjson", ""), entry("items.ndjson", ""), entry("shows.ndjson", ""),
			entry("markers.ndjson", "")), "too many"},
		"too big":  {bytes.Repeat([]byte("x"), 1<<16+1), "larger"},
		"bad line": {makeArchive(t, good, entry("users.ndjson", "{")), "not as expected"},
		"bad user": {makeArchive(t, good, entry("users.ndjson", `{"id":"u_1","username":"x","role":9}`)), "not valid"},
	} {
		before := e.dump()
		op, imp := e.importing(c.archive, `"mode":"REPLACE"`)
		if imp.State != fractalv1.Import_FAILED || op.GetError() == nil || !strings.Contains(op.GetError().GetMessage(), c.want) {
			t.Errorf("%s: %v %v", name, op.GetError(), imp)
		}
		if e.dump() != before {
			t.Errorf("%s: wrote something", name)
		}
	}
}

func TestExportAccessAndValidation(t *testing.T) {
	e, movie, _, _, _ := transferServer(t, false)
	member := e.createUser(e.token, "mary", "MEMBER")
	mary := e.signInAs("mary").AccessToken
	e.status(e.post(myStates+"/"+movie+":markPlayed", mary, ""), 200)

	for _, c := range []struct{ method, path, body string }{
		{"POST", "/v1/exports", `{"scopes":["USERS"]}`},
		{"GET", "/v1/exports", ""},
		{"GET", "/v1/exports/ex_none", ""},
		{"DELETE", "/v1/exports/ex_none", ""},
		{"POST", "/v1/imports", `{"sourceUri":"https://example.com/a","mode":"MERGE"}`},
		{"GET", "/v1/imports", ""},
		{"GET", "/v1/imports/im_none", ""},
		{"POST", "/v1/users/u_none:exportData", ""},
	} {
		e.errStatus(e.do(c.method, c.path, mary, c.body, ""), 403, "PERMISSION_DENIED")
	}
	for _, path := range []string{"/v1/exports/ex_none", "/v1/imports/im_none"} {
		e.errStatus(e.get(path, e.token), 404, "NOT_FOUND")
	}
	// Content is bytes, so its refusals are bare statuses (section 10).
	e.status(e.get("/v1/exports/ex_none/content", mary), 403)
	e.status(e.get("/v1/exports/ex_none/content", e.token), 404)
	e.errStatus(e.del("/v1/exports/ex_none", e.token), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/users/u_none:exportData", e.token, ""), 404, "NOT_FOUND")

	e.errField(e.post("/v1/exports", e.token, `{}`), "export.scopes")
	e.errStatus(e.post("/v1/exports", e.token, `{"scopes":["NOTHING"]}`), 400, "INVALID_ARGUMENT")
	e.errField(e.post("/v1/exports", e.token, `{"scopes":["USERS"],"userIds":["u_none"]}`), "export.userIds")
	e.errField(e.post("/v1/imports", e.token, `{"mode":"MERGE"}`), "importRecord.sourceUri")
	e.errField(e.post("/v1/imports", e.token, `{"sourceUri":"ftp://example.com/a","mode":"MERGE"}`), "importRecord.sourceUri")
	e.errField(e.post("/v1/imports", e.token, `{"sourceUri":"https://example.com/a"}`), "importRecord.mode")
	e.errField(e.post("/v1/imports", e.token,
		`{"sourceUri":"https://example.com/a","mode":"MERGE","userIdMapping":{"u_a":"u_none"}}`), "importRecord.userIdMapping")
	e.errStatus(e.post("/v1/imports", e.token, `{"sourceUri":"file:///etc/passwd","mode":"MERGE"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/exports?filter=nothing%3D1", e.token), 400, "INVALID_ARGUMENT")

	// Validation makes nothing.
	op := decode(e.authEnv, e.post("/v1/exports?validateOnly=true", e.token, `{"scopes":["USERS"]}`), &fractalv1.Operation{})
	list := decode(e.authEnv, e.get("/v1/exports", e.token), &fractalv1.ListExportsResponse{})
	if !op.Done || len(list.Exports) != 0 {
		t.Errorf("validated: %v %v", op, list)
	}

	// A user's own data: theirs to make and read, with no credentials.
	started := decode(e.authEnv, e.post("/v1/users/me:exportData", mary, ""), &fractalv1.Operation{})
	e.wait(started.Id)
	own := &fractalv1.Export{}
	if err := e.operation(mary, started.Id).GetResponse().UnmarshalTo(own); err != nil {
		t.Fatal(err)
	}
	files := entries(t, e.download(own, mary))
	if own.IncludeCredentials || !slices.Equal(own.UserIds, []string{member.Id}) || strings.Contains(files["users.ndjson"], "argon2") ||
		strings.Contains(files["users.ndjson"], `"aaron"`) || !strings.Contains(files["watchStates.ndjson"], movie) {
		t.Errorf("own: %v %v", own, files)
	}
	e.status(e.get("/v1/exports/"+own.Id, mary), 200)
	other := e.export(`{"scopes":["SETTINGS"]}`)
	e.errStatus(e.get("/v1/exports/"+other.Id, mary), 403, "PERMISSION_DENIED")
	e.status(e.get(other.ContentPath, mary), 403)

	// Ranges resume a download.
	r := e.send("GET", other.ContentPath, e.token, "", map[string]string{"Range": "bytes=4-"})
	if r.Code != http.StatusPartialContent || r.Body.Len() != int(other.SizeBytes)-4 {
		t.Errorf("range: %d %d", r.Code, r.Body.Len())
	}

	// Deleting, and expiry after a week.
	e.status(e.del("/v1/exports/"+own.Id, e.token), 200)
	e.errStatus(e.get("/v1/exports/"+own.Id, e.token), 404, "NOT_FOUND")
	e.clock.Advance(7 * 24 * time.Hour)
	e.token = e.signInOK().AccessToken
	if got := decode(e.authEnv, e.get("/v1/exports/"+other.Id, e.token), &fractalv1.Export{}); got.State != fractalv1.Export_EXPIRED {
		t.Errorf("state: %v", got)
	}
	e.status(e.get(other.ContentPath, e.token), 404)
	if err := e.transfer.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
}
