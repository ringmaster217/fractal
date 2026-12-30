package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// browseRoot returns a root holding movies/{a,b,c} beside an outside
// directory.
func browseRoot(t *testing.T) (root, outside string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, outside = filepath.Join(dir, "root"), filepath.Join(dir, "outside")
	for _, p := range []string{root + "/movies/a", root + "/movies/b", root + "/movies/c", outside + "/secret"} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return root, outside
}

func query(path string, params ...string) string {
	q := url.Values{}
	for i := 0; i < len(params); i += 2 {
		q.Set(params[i], params[i+1])
	}
	return path + "?" + q.Encode()
}

// planeTokens registers a worker and a delivery credential.
func planeTokens(_ *Router, svc *auth.Service) {
	for prefix, plane := range map[string]auth.Plane{"tst_": auth.PlaneWorker, "tsd_": auth.PlaneDelivery} {
		svc.RegisterVerifier(prefix, func(context.Context, string) (*auth.Principal, error) {
			return &auth.Principal{Plane: plane}, nil
		})
	}
}

func TestStorageAndFilesystemPermissions(t *testing.T) {
	root, _ := browseRoot(t)
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}, routes: planeTokens})
	w := e.world()
	for _, route := range []struct{ method, path, body string }{
		{"POST", "/v1/storageLocations?id=x", `{"path":"` + root + `"}`},
		{"GET", "/v1/storageLocations/x", ""},
		{"GET", "/v1/storageLocations", ""},
		{"PATCH", "/v1/storageLocations/x?updateMask=enabled", `{}`},
		{"DELETE", "/v1/storageLocations/x", ""},
		{"GET", query("/v1/filesystem:browse", "path", root), ""},
		{"GET", query("/v1/filesystem:complete", "prefix", root+"/"), ""},
		{"GET", query("/v1/filesystem:validate", "path", root, "purpose", "LIBRARY"), ""},
		{"GET", "/v1/filesystem:listRoots", ""},
	} {
		send := func(token string) response { return e.do(route.method, route.path, token, route.body, "") }
		e.errStatus(send(""), 401, "UNAUTHENTICATED")
		e.errStatus(send(w.member.AccessToken), 403, "PERMISSION_DENIED")
		e.errStatus(send("tst_x"), 403, "PERMISSION_DENIED")
		e.errStatus(send("tsd_x"), 403, "PERMISSION_DENIED")
		if r := send(w.admin.AccessToken); r.Code == http.StatusUnauthorized || r.Code == http.StatusForbidden {
			t.Errorf("%s %s as an administrator: %d %s", route.method, route.path, r.Code, r.body())
		}
	}
}

func TestFilesystemMethods(t *testing.T) {
	root, _ := browseRoot(t)
	if err := os.WriteFile(filepath.Join(root, "movies", "note.txt"), []byte("sentinel-contents"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}})
	token := e.world().owner.AccessToken
	movies := root + "/movies"
	get := func(target string) response {
		t.Helper()
		r := e.get(target, token)
		if strings.Contains(r.body(), "sentinel-contents") {
			t.Error("contents in", r.body())
		}
		return r
	}

	page := query("/v1/filesystem:browse", "path", movies, "includeFiles", "true", "pageSize", "3")
	first := decode(e, get(page), &fractalv1.BrowseFilesystemResponse{})
	if first.Path != movies || first.ParentPath != root || len(first.Entries) != 3 || first.GetTotalSize() != 4 || first.NextPageToken == "" {
		t.Fatal(first)
	}
	second := decode(e, get(page+"&pageToken="+first.NextPageToken), &fractalv1.BrowseFilesystemResponse{})
	if len(second.Entries) != 1 || second.Entries[0].Name != "note.txt" || second.Entries[0].SizeBytes != 17 || second.NextPageToken != "" {
		t.Error(second)
	}
	e.errField(get(query("/v1/filesystem:browse", "path", root, "pageToken", first.NextPageToken)), "pageToken")
	e.errField(get(page+"0&pageSize=-1"), "pageSize")

	c := decode(e, get(query("/v1/filesystem:complete", "prefix", movies+"/n", "limit", "5")), &fractalv1.CompleteFilesystemPathResponse{})
	if len(c.Candidates) != 1 || c.CommonPrefix != movies+"/note.txt" {
		t.Error(c)
	}
	v := decode(e, get(query("/v1/filesystem:validate", "path", movies, "purpose", "STORAGE_LOCATION")), &fractalv1.ValidateFilesystemPathResponse{})
	if !v.Exists || v.Suitability != fractalv1.ValidateFilesystemPathResponse_OK {
		t.Error(v)
	}
	roots := decode(e, get("/v1/filesystem:listRoots"), &fractalv1.ListFilesystemRootsResponse{})
	if len(roots.Roots) != 1 || roots.Roots[0].Path != root || roots.Roots[0].ChildDirectoryCount != 1 {
		t.Error(roots)
	}
	e.errField(get("/v1/filesystem:browse"), "path")
	e.errField(get(query("/v1/filesystem:validate", "path", movies)), "purpose")
	e.errStatus(get(query("/v1/filesystem:browse", "path", root+"/nope")), 404, "NOT_FOUND")
}

// A path outside the roots gets the same answer whether or not it exists.
func TestFilesystemSameRefusal(t *testing.T) {
	root, outside := browseRoot(t)
	locked := filepath.Join(outside, "locked")
	if err := os.MkdirAll(locked+"/inner", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}})
	token := e.world().owner.AccessToken

	var want string
	for _, path := range []string{
		outside, outside + "/secret", outside + "/absent", locked, locked + "/inner", locked + "/absent",
		outside + "/secret/../../root", outside + "/absent/../../root", root + "/../outside/secret", root + "/../outside/absent",
	} {
		for _, target := range []string{
			query("/v1/filesystem:browse", "path", path),
			query("/v1/filesystem:complete", "prefix", path+"/"),
			query("/v1/filesystem:validate", "path", path, "purpose", "LIBRARY"),
		} {
			r := e.get(target, token)
			e.errStatus(r, 403, "PERMISSION_DENIED")
			if want == "" {
				want = r.body()
			}
			if r.body() != want || strings.Contains(r.body(), filepath.Dir(root)) {
				t.Errorf("%s: %s", path, r.body())
			}
		}
	}
}

func TestFilesystemRateLimit(t *testing.T) {
	root, _ := browseRoot(t)
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}})
	w := e.world()
	ok := query("/v1/filesystem:browse", "path", root)
	denied := query("/v1/filesystem:browse", "path", "/")
	// Requests that auth refuses are not counted.
	for range filesystemBurst + 5 {
		e.status(e.get(ok, ""), 401)
		e.status(e.get(ok, w.member.AccessToken), 403)
	}
	// Refused paths are.
	for i := range filesystemBurst {
		target, want := ok, 200
		if i%2 == 0 {
			target, want = denied, 403
		}
		e.status(e.get(target, w.owner.AccessToken), want)
	}
	// One limit for all four methods, and an API key is its user.
	key := e.createKey(w.owner.AccessToken, `{"displayName":"k"}`)
	for _, target := range []string{ok, "/v1/filesystem:listRoots", denied} {
		for _, token := range []string{w.owner.AccessToken, key.Secret} {
			r := e.get(target, token)
			e.errStatus(r, 429, "RESOURCE_EXHAUSTED")
			if r.Header().Get("Retry-After") != "1" {
				t.Errorf("Retry-After %q", r.Header().Get("Retry-After"))
			}
		}
	}
	// Another user and other endpoints are unaffected.
	e.status(e.get(ok, w.admin.AccessToken), 200)
	e.status(e.get("/v1/settings", w.owner.AccessToken), 200)

	e.clock.Advance(300 * time.Millisecond) // three tokens
	for range 3 {
		e.status(e.get(ok, w.owner.AccessToken), 200)
	}
	e.status(e.get(ok, w.owner.AccessToken), 429)
	e.clock.Advance(10 * time.Minute) // within the life of the access token
	for range filesystemBurst {
		e.status(e.get(ok, w.owner.AccessToken), 200)
	}
	e.status(e.get(ok, w.owner.AccessToken), 429)
}

func TestStorageLocations(t *testing.T) {
	root, _ := browseRoot(t)
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}})
	token := e.world().owner.AccessToken
	create := func(q, body string) response { return e.post("/v1/storageLocations"+q, token, body) }
	body := `{"path":"` + root + `/movies/a","enabled":true,"state":"UNREACHABLE","capacityBytes":"1","etag":"x"}`

	dry := decode(e, create("?id=disk-a&validateOnly=true", body), &fractalv1.StorageLocation{})
	if dry.Id != "disk-a" || e.count("SELECT count(*) FROM storage_locations") != 0 {
		t.Fatal(dry)
	}
	got := decode(e, create("?id=disk-a", body), &fractalv1.StorageLocation{})
	if got.Id != "disk-a" || got.State != fractalv1.StorageLocation_OK || got.CapacityBytes <= 1 || got.Path != root+"/movies/a" {
		t.Fatal(got)
	}
	second := decode(e, create("", `{"path":"`+root+`/movies/b","isDefault":true}`), &fractalv1.StorageLocation{})
	if !strings.HasPrefix(second.Id, "sl_") || !second.IsDefault || second.Enabled {
		t.Fatal(second)
	}
	e.errStatus(create("?id=disk-a", `{"path":"`+root+`/movies/c"}`), 409, "ALREADY_EXISTS")
	e.errStatus(create("?id=c", `{"path":"/"}`), 403, "PERMISSION_DENIED")

	if one := decode(e, e.get("/v1/storageLocations/disk-a", token), &fractalv1.StorageLocation{}); one.Etag != got.Etag {
		t.Error(one)
	}
	e.errStatus(e.get("/v1/storageLocations/nope", token), 404, "NOT_FOUND")

	list := query("/v1/storageLocations", "orderBy", "path", "pageSize", "1")
	page := decode(e, e.get(list, token), &fractalv1.ListStorageLocationsResponse{})
	if len(page.StorageLocations) != 1 || page.StorageLocations[0].Id != "disk-a" || page.GetTotalSize() != 2 {
		t.Fatal(page)
	}
	page = decode(e, e.get(list+"&pageToken="+page.NextPageToken, token), &fractalv1.ListStorageLocationsResponse{})
	if len(page.StorageLocations) != 1 || page.StorageLocations[0].Id != second.Id || page.NextPageToken != "" {
		t.Error(page)
	}
	page = decode(e, e.get(query("/v1/storageLocations", "filter", "enabled = true"), token), &fractalv1.ListStorageLocationsResponse{})
	if len(page.StorageLocations) != 1 || page.StorageLocations[0].Id != "disk-a" {
		t.Error(page)
	}
	e.errField(e.get(query("/v1/storageLocations", "filter", "state = OK"), token), "filter")

	patched := decode(e, e.patch("/v1/storageLocations/disk-a?updateMask=displayName", token,
		`{"displayName":"Films","etag":"`+got.Etag+`"}`), &fractalv1.StorageLocation{})
	if patched.DisplayName != "Films" || patched.Etag == got.Etag {
		t.Error(patched)
	}
	e.errStatus(e.patch("/v1/storageLocations/disk-a?updateMask=displayName", token, `{"etag":"`+got.Etag+`"}`), 409, "ABORTED")
	e.errField(e.patch("/v1/storageLocations/disk-a", token, `{}`), "updateMask")

	// The settings may name only a location that exists, and deleting it
	// clears them.
	e.errField(e.patchSettings(token, "transcoding.defaultStorageLocationId", `{"transcoding":{"defaultStorageLocationId":"nope"}}`),
		"settings.transcoding.defaultStorageLocationId")
	e.status(e.patchSettings(token, "transcoding.defaultStorageLocationId", `{"transcoding":{"defaultStorageLocationId":"disk-a"}}`), 200)

	e.errStatus(e.del("/v1/storageLocations/disk-a?etag="+url.QueryEscape(got.Etag), token), 409, "ABORTED")
	e.status(e.del("/v1/storageLocations/disk-a?validateOnly=true", token), 200)
	e.status(e.get("/v1/storageLocations/disk-a", token), 200)
	e.status(e.del("/v1/storageLocations/disk-a?etag="+url.QueryEscape(patched.Etag), token), 200)
	e.errStatus(e.get("/v1/storageLocations/disk-a", token), 404, "NOT_FOUND")
	if s := e.settings(token); s.Transcoding.DefaultStorageLocationId != "" {
		t.Error(s.Transcoding.DefaultStorageLocationId)
	}
}

func TestStorageReadiness(t *testing.T) {
	root, _ := browseRoot(t)
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}})
	token := e.world().owner.AccessToken
	for id, enabled := range map[string]string{"a": "true", "b": "false"} {
		e.status(e.post("/v1/storageLocations?id="+id, token, `{"path":"`+root+`/movies/`+id+`","enabled":`+enabled+`}`), 200)
	}
	type report struct {
		Ready  bool
		Checks []struct{ Name, Status, AvailableBytes string }
	}
	ready := func(code int) (out report) {
		t.Helper()
		r := e.get("/readyz", "")
		e.status(r, code)
		if strings.Contains(r.body(), root) {
			t.Error("a path in", r.body())
		}
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	names := func(r report) (out []string) {
		for _, c := range r.Checks {
			if strings.HasPrefix(c.Name, "storage") {
				out = append(out, c.Name+"="+c.Status)
				if (c.AvailableBytes != "") != (c.Status == "OK") {
					t.Error(c)
				}
			}
		}
		return out
	}
	if got := strings.Join(names(ready(200)), " "); got != "storage:a=OK" {
		t.Error(got)
	}

	// Enabled, it is listed with what the last probe found.
	e.status(e.patch("/v1/storageLocations/b?updateMask=enabled", token, `{"enabled":true}`), 200)
	if got := strings.Join(names(ready(200)), " "); got != "storage:a=OK storage:b=OK" {
		t.Error(got)
	}
}
