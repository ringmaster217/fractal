//go:build unix

package storage

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

type location = fractalv1.StorageLocation

func TestCreateAndGet(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("disk")
	if err := os.Symlink("disk", filepath.Join(e.root, "alias")); err != nil {
		t.Fatal(err)
	}
	got, err := e.s.Create(t.Context(), "", &location{
		Path: filepath.Join(e.root, "alias") + "/", Enabled: true, ReservedBytes: 1000, DisplayName: "  ",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Id, "sl_") || got.DisplayName != got.Id || got.Path != dir || !got.Enabled || got.IsDefault ||
		got.State != stateOK || got.CapacityBytes <= 0 || got.AvailableBytes <= 0 || got.Etag == "" || got.CreateTime == nil ||
		got.EffectiveAvailableBytes != got.AvailableBytes-1000 {
		t.Errorf("created %v", got)
	}
	if marker(dir) != got.Id {
		t.Errorf("marker %q", marker(dir))
	}
	if files(t, dir) != markerName {
		t.Errorf("left %q", files(t, dir))
	}
	if again := e.get(got.Id); again.Etag != got.Etag || again.State != stateOK {
		t.Errorf("get %v", again)
	}
	_, err = e.s.Get(t.Context(), "sl_nothing")
	wantCode(t, err, code.Code_NOT_FOUND)

	e.setUsage(got.Id, Usage{Renditions: 3, UsedBytes: 5, PendingBytes: 1 << 62})
	u := e.get(got.Id)
	if u.RenditionCount != 3 || u.UsedBytes != 5 || u.PendingBytes != 1<<62 ||
		u.EffectiveAvailableBytes != u.AvailableBytes-1000-1<<62 || u.Etag != got.Etag {
		t.Errorf("with usage %v", u)
	}
}

func TestCreateRefused(t *testing.T) {
	e := newEnv(t)
	dir, other := e.dir("a"), e.dir("b")
	e.create("first", dir)
	if err := os.WriteFile(filepath.Join(e.root, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	e.libraries = []string{e.dir("lib"), e.dir("outer/lib")}
	for name, tt := range map[string]struct {
		id   string
		in   *location
		code code.Code
	}{
		"no path":        {"x", &location{}, code.Code_INVALID_ARGUMENT},
		"relative":       {"x", &location{Path: "a"}, code.Code_INVALID_ARGUMENT},
		"missing":        {"x", &location{Path: e.root + "/nope"}, code.Code_INVALID_ARGUMENT},
		"a file":         {"x", &location{Path: e.root + "/file"}, code.Code_INVALID_ARGUMENT},
		"outside":        {"x", &location{Path: "/"}, code.Code_PERMISSION_DENIED},
		"bad ID":         {"../x", &location{Path: other}, code.Code_INVALID_ARGUMENT},
		"long name":      {"x", &location{Path: other, DisplayName: strings.Repeat("n", 101)}, code.Code_INVALID_ARGUMENT},
		"negative":       {"x", &location{Path: other, ReservedBytes: -1}, code.Code_INVALID_ARGUMENT},
		"taken ID":       {"first", &location{Path: other}, code.Code_ALREADY_EXISTS},
		"taken path":     {"x", &location{Path: dir}, code.Code_ALREADY_EXISTS},
		"ID and path":    {"first", &location{Path: dir}, code.Code_ALREADY_EXISTS},
		"inside another": {"x", &location{Path: e.dir("a/sub")}, code.Code_FAILED_PRECONDITION},
		"holds another":  {"x", &location{Path: e.root}, code.Code_FAILED_PRECONDITION},
	} {
		t.Run(name, func(t *testing.T) {
			for _, validateOnly := range []bool{true, false} {
				_, err := e.s.Create(t.Context(), tt.id, tt.in, validateOnly)
				wantCode(t, err, tt.code)
			}
		})
	}
	// Nothing was written: not a row, not a marker, and the first one's stays.
	if got := e.list("", ""); got != "first" {
		t.Errorf("locations %q", got)
	}
	if marker(dir) != "first" || marker(other) != "" || marker(e.root) != "" {
		t.Errorf("markers %q %q %q", marker(dir), marker(other), marker(e.root))
	}
}

func TestLibraries(t *testing.T) {
	e := newEnv(t)
	lib, outer, free := e.dir("lib"), e.dir("outer"), e.dir("free")
	e.libraries = []string{lib, e.dir("outer/lib")}
	e.create("s", free)
	for path, kind := range map[string]string{
		lib: "NESTED_UNDER_LIBRARY", e.dir("lib/sub"): "NESTED_UNDER_LIBRARY", outer: "CONTAINS_LIBRARY",
	} {
		_, err := e.s.Create(t.Context(), "x", &location{Path: path}, false)
		wantViolation(t, err, kind)
		_, err = e.update("s", "path", &location{Path: path})
		wantViolation(t, err, kind)
		if marker(path) != "" {
			t.Errorf("%s was written to", path)
		}
	}
}

func TestValidateOnlyWritesNothing(t *testing.T) {
	e := newEnv(t)
	dir, other := e.dir("a"), e.dir("b")
	got, err := e.s.Create(t.Context(), "x", &location{Path: dir, Enabled: true}, true)
	if err != nil || got.Path != dir || got.DisplayName != "x" || got.State != fractalv1.StorageLocation_STATE_UNSPECIFIED {
		t.Fatal(got, err)
	}
	if e.list("", "") != "" || files(t, dir) != "" {
		t.Errorf("wrote %q", files(t, dir))
	}

	first := e.create("x", dir)
	for _, mask := range []string{"path", "path,displayName"} {
		got, err = e.s.Update(t.Context(), "x", &location{Path: other, DisplayName: "new"}, fieldMask(mask), true)
		if err != nil || got.Path != other || got.State != fractalv1.StorageLocation_STATE_UNSPECIFIED || got.Etag == first.Etag {
			t.Error(mask, got, err)
		}
	}
	got, err = e.s.Update(t.Context(), "x", &location{DisplayName: "new"}, fieldMask("displayName"), true)
	if err != nil || got.DisplayName != "new" || got.State != stateOK {
		t.Error(got, err)
	}
	if now := e.get("x"); !proto.Equal(now, first) && now.Etag != first.Etag {
		t.Errorf("changed to %v", now)
	}
	if files(t, other) != "" {
		t.Errorf("wrote %q", files(t, other))
	}
}

func TestUpdate(t *testing.T) {
	e := newEnv(t)
	dir, other := e.dir("a"), e.dir("b")
	first := e.create("x", dir)

	got, err := e.update("x", "displayName,reserved_bytes,etag", &location{
		DisplayName: "Big disk", ReservedBytes: 7, Path: "/ignored", Etag: first.Etag,
	})
	if err != nil || got.DisplayName != "Big disk" || got.ReservedBytes != 7 || got.Path != dir || !got.Enabled ||
		got.Etag == first.Etag || got.State != stateOK {
		t.Fatal(got, err)
	}
	_, err = e.update("x", "displayName", &location{DisplayName: "n", Etag: first.Etag})
	wantCode(t, err, code.Code_ABORTED)
	same, err := e.update("x", "displayName", &location{DisplayName: "Big disk"})
	if err != nil || same.Etag != got.Etag {
		t.Error("an update that changes nothing changed the etag", same, err)
	}
	_, err = e.update("x", "nope", &location{})
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
	_, err = e.s.Update(t.Context(), "x", &location{}, nil, false)
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
	_, err = e.update("x", "path", &location{})
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
	_, err = e.update("x", "reservedBytes", &location{ReservedBytes: -1})
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
	_, err = e.update("y", "enabled", &location{})
	wantCode(t, err, code.Code_NOT_FOUND)
	_, err = e.update("x", "path,enabled", &location{Path: "/", Enabled: true})
	wantCode(t, err, code.Code_PERMISSION_DENIED)

	// A new path is marked; the old directory keeps its marker.
	moved, err := e.update("x", "path,enabled", &location{Path: other, Enabled: true})
	if err != nil || moved.Path != other || moved.State != stateOK || moved.Etag == got.Etag {
		t.Fatal(moved, err)
	}
	if marker(other) != "x" || marker(dir) != "x" {
		t.Errorf("markers %q %q", marker(other), marker(dir))
	}
	// Moving into its own directory is not an overlap with itself.
	if _, err := e.update("x", "path", &location{Path: e.dir("b/sub")}); err != nil {
		t.Error(err)
	}
}

func TestListFilterAndOrder(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"b", "a", "c"} {
		e.create(id, e.dir(id))
	}
	if _, err := e.update("a", "enabled,displayName,isDefault", &location{DisplayName: "zz", IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct{ filter, orderBy, want string }{
		{"", "", "a b c"},
		{"", "displayName desc", "a c b"},
		{"enabled = true", "", "b c"},
		{"isDefault = true", "", "a"},
		{`displayName:"Z" OR id = "c"`, "id desc", "c a"},
		{"", "createTime", "b a c"},
	} {
		if got := e.list(tt.filter, tt.orderBy); got != tt.want {
			t.Errorf("filter %q orderBy %q: %q, want %q", tt.filter, tt.orderBy, got, tt.want)
		}
	}
	for _, f := range []string{"path", "path", "enabled", "isDefault", "reservedBytes", "updateTime"} {
		e.list("", f)
	}
}

func TestOneDefault(t *testing.T) {
	e := newEnv(t)
	var wg sync.WaitGroup
	for _, id := range []string{"a", "b", "c", "d"} {
		dir := e.dir(id)
		wg.Go(func() {
			if _, err := e.s.Create(t.Context(), id, &location{Path: dir, IsDefault: true}, false); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := e.list("isDefault = true", ""); len(got) != 1 {
		t.Fatalf("defaults %q", got)
	}
	old := e.get(e.list("isDefault = true", ""))
	next := "a"
	if old.Id == "a" {
		next = "b"
	}
	if _, err := e.update(next, "isDefault", &location{IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	if got := e.list("isDefault = true", ""); got != next {
		t.Errorf("default %q, want %q", got, next)
	}
	if e.get(old.Id).Etag == old.Etag {
		t.Error("the old default kept its etag")
	}
}

func TestFailedInsertRemovesMarker(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.exec("CREATE TRIGGER fail BEFORE INSERT ON storage_locations BEGIN SELECT RAISE(ABORT, 'no'); END")
	_, err := e.s.Create(t.Context(), "x", &location{Path: dir}, false)
	wantCode(t, err, code.Code_INTERNAL)
	if files(t, dir) != "" {
		t.Errorf("left %q", files(t, dir))
	}

	// On re-adopting the same directory, the marker that was there stays.
	e.exec("DROP TRIGGER fail")
	e.create("x", dir)
	e.exec("CREATE TRIGGER fail BEFORE UPDATE ON storage_locations BEGIN SELECT RAISE(ABORT, 'no'); END")
	_, err = e.update("x", "path,displayName", &location{Path: e.dir("b"), DisplayName: "n"})
	wantCode(t, err, code.Code_INTERNAL)
	if marker(e.dir("b")) != "" || marker(dir) != "x" {
		t.Errorf("markers %q %q", marker(e.dir("b")), marker(dir))
	}
}

func TestReAdopt(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.create("x", dir)
	// The drive goes: an empty mount point is left.
	if err := os.Remove(filepath.Join(dir, markerName)); err != nil {
		t.Fatal(err)
	}
	if err := e.s.probeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.get("x"); got.State != stateUnreachable || got.CapacityBytes != 0 {
		t.Fatal(got)
	}
	for _, path := range []string{dir, dir + "/"} {
		got, err := e.update("x", "path,displayName,enabled", &location{Path: path, DisplayName: "off " + path})
		if err != nil || got.State != stateUnreachable || got.Enabled || got.Path != dir {
			t.Error(path, got, err)
		}
	}
	if files(t, dir) != "" {
		t.Fatalf("an ordinary update wrote %q", files(t, dir))
	}
	got, err := e.update("x", "path", &location{Path: dir})
	if err != nil || got.State != stateOK || marker(dir) != "x" {
		t.Error(got, err)
	}
}

func TestDelete(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	got := e.create("x", dir)
	setDefault := func(policy fractalv1.TranscodingSettings_StoragePlacementPolicy, id string) {
		t.Helper()
		_, err := e.cfg.Update(t.Context(), settingsUpdate, setStorage(policy, id))
		if err != nil {
			t.Fatal(err)
		}
	}
	wantCode(t, e.s.Delete(t.Context(), "y", "", false), code.Code_NOT_FOUND)
	wantCode(t, e.s.Delete(t.Context(), "x", "stale", false), code.Code_ABORTED)

	e.setUsage("x", Usage{Renditions: 1})
	wantViolation(t, e.s.Delete(t.Context(), "x", "", false), "STORAGE_LOCATION_IN_USE")
	e.setUsage("x", Usage{PendingBytes: 1})

	setDefault(fractalv1.TranscodingSettings_FIXED, "x")
	wantViolation(t, e.s.Delete(t.Context(), "x", "", false), "DEFAULT_STORAGE_LOCATION")
	setDefault(fractalv1.TranscodingSettings_MOST_AVAILABLE_BYTES, "x")

	// A dry run changes nothing.
	if err := e.s.Delete(t.Context(), "x", got.Etag, true); err != nil {
		t.Fatal(err)
	}
	if now := e.get("x"); now.State != stateOK || marker(dir) != "x" ||
		e.cfg.Current().Transcoding.DefaultStorageLocationId != "x" {
		t.Fatal("a dry run deleted", now)
	}

	if err := e.s.Delete(t.Context(), "x", got.Etag, false); err != nil {
		t.Fatal(err)
	}
	if e.list("", "") != "" || files(t, dir) != "" || e.cfg.Current().Transcoding.DefaultStorageLocationId != "" {
		t.Errorf("left %q, %q", e.list("", ""), files(t, dir))
	}
	// Created anew, it has another etag.
	if again := e.create("x", dir); again.Etag == got.Etag {
		t.Error("the etag of the deleted one fits the new one")
	}
}

func TestSettingsCheck(t *testing.T) {
	e := newEnv(t)
	_, err := e.cfg.Update(t.Context(), settingsUpdate, setStorage(fractalv1.TranscodingSettings_MOST_AVAILABLE_BYTES, "nothing"))
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
}
