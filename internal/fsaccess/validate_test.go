//go:build unix

package fsaccess

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	forLibrary = fractalv1.ValidateFilesystemPathRequest_LIBRARY
	forImages  = fractalv1.ValidateFilesystemPathRequest_IMAGE_CACHE

	ok      = fractalv1.ValidateFilesystemPathResponse_OK
	warning = fractalv1.ValidateFilesystemPathResponse_WARNING
	failure = fractalv1.ValidateFilesystemPathResponse_ERROR
)

func codes(resp *fractalv1.ValidateFilesystemPathResponse) string {
	var out []string
	for _, i := range resp.GetIssues() {
		out = append(out, i.Code+"="+i.Severity.String())
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

func TestValidate(t *testing.T) {
	root := tempDir(t)
	p := func(s string) string { return filepath.Join(root, s) }
	mkdir(t, p("free"), p("lib/sub"), p("outer/lib"), p("store/sub"), p("parent/store"), p("real-lib"))
	write(t, p("file"), "")
	link(t, "real-lib", p("lib-link"))
	link(t, "store", p("store-link"))
	f := New(Options{
		Roots: []string{root},
		LibraryDirectories: func(context.Context) ([]string, error) {
			return []string{p("lib"), p("outer/lib"), p("lib-link")}, nil
		},
		StorageLocations: func(context.Context) ([]StoragePath, error) {
			return []StoragePath{{ID: "s1", Path: p("store")}, {ID: "s2", Path: p("parent/store")}}, nil
		},
	})

	for _, tt := range []struct {
		path    string
		purpose Purpose
		want    fractalv1.ValidateFilesystemPathResponse_Suitability
		codes   string
	}{
		{"free", storagePurpose, ok, ""},
		{"free", forLibrary, ok, ""},
		{"free", forImages, ok, ""},
		{"absent", storagePurpose, failure, "NOT_FOUND=ERROR"},
		{"file", forLibrary, failure, "NOT_A_DIRECTORY=ERROR"},
		{"lib", storagePurpose, failure, "NESTED_UNDER_LIBRARY=ERROR"},
		{"lib/sub", storagePurpose, failure, "NESTED_UNDER_LIBRARY=ERROR"},
		{"lib/absent", storagePurpose, failure, "NESTED_UNDER_LIBRARY=ERROR NOT_FOUND=ERROR"},
		{"lib", forImages, failure, "NESTED_UNDER_LIBRARY=ERROR"},
		{"outer", storagePurpose, failure, "CONTAINS_LIBRARY=ERROR"},
		{"outer", forImages, failure, "CONTAINS_LIBRARY=ERROR"},
		// A library by another name is the same directory.
		{"real-lib", storagePurpose, failure, "NESTED_UNDER_LIBRARY=ERROR"},
		{"lib", forLibrary, ok, ""},
		{"store", forLibrary, failure, "NESTED_UNDER_STORAGE_LOCATION=ERROR"},
		{"store/sub", forLibrary, failure, "NESTED_UNDER_STORAGE_LOCATION=ERROR"},
		{"store-link/sub", forLibrary, failure, "NESTED_UNDER_STORAGE_LOCATION=ERROR"},
		{"parent", forLibrary, failure, "CONTAINS_STORAGE_LOCATION=ERROR"},
		{"store", storagePurpose, warning, "ALREADY_STORAGE_LOCATION=WARNING"},
		{"store-link", storagePurpose, warning, "ALREADY_STORAGE_LOCATION=WARNING"},
		{"store/sub", storagePurpose, failure, "OVERLAPS_STORAGE_LOCATION=ERROR"},
		{"parent", storagePurpose, failure, "OVERLAPS_STORAGE_LOCATION=ERROR"},
		{"store", forImages, warning, "OVERLAPS_STORAGE_LOCATION=WARNING"},
		{"parent", forImages, warning, "OVERLAPS_STORAGE_LOCATION=WARNING"},
	} {
		resp, err := f.Validate(t.Context(), p(tt.path), tt.purpose)
		if err != nil || resp.Suitability != tt.want || codes(resp) != tt.codes {
			t.Errorf("%s %s: %s %q %v; want %s %q", tt.path, tt.purpose, resp.GetSuitability(), codes(resp), err, tt.want, tt.codes)
		}
	}

	resp, err := f.Validate(t.Context(), p("free"), storagePurpose)
	if err != nil || !resp.Exists || !resp.IsDirectory || !resp.Readable || !resp.Writable ||
		resp.TotalBytes <= 0 || resp.AvailableBytes < 0 || resp.AvailableBytes > resp.TotalBytes {
		t.Error(resp, err)
	}
	resp, err = f.Validate(t.Context(), p("absent"), storagePurpose)
	if err != nil || resp.Exists || resp.TotalBytes != 0 || resp.AvailableBytes != 0 {
		t.Error(resp, err)
	}
	// Validating writes nothing.
	if entries, err := os.ReadDir(p("free")); err != nil || len(entries) != 0 {
		t.Error(entries, err)
	}

	// The location being changed is not compared with itself.
	report, err := f.Inspect(t.Context(), "path", p("store/sub"), storagePurpose, "s1")
	if err != nil || report.Response.Suitability != ok || report.Canonical != p("store/sub") {
		t.Error(report, err)
	}
}

func TestValidateNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permission bits")
	}
	root := tempDir(t)
	dir := filepath.Join(root, "ro")
	mkdir(t, dir)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	f := New(Options{Roots: []string{root}})
	for purpose, want := range map[Purpose]string{
		storagePurpose: "NOT_WRITABLE=ERROR", forImages: "NOT_WRITABLE=ERROR", forLibrary: "",
	} {
		resp, err := f.Validate(t.Context(), dir, purpose)
		if err != nil || codes(resp) != want || resp.Writable {
			t.Errorf("%s: %v %v", purpose, resp, err)
		}
	}
}

// A location that does not answer, or is known to be unreachable, is compared
// by name.
func TestValidateHungLocation(t *testing.T) {
	root := tempDir(t)
	dead, away, free := filepath.Join(root, "dead"), filepath.Join(root, "away"), filepath.Join(root, "free")
	mkdir(t, dead, away, free)
	h := newHanger(t)
	h.block(dead)
	unreachable := newHanger(t)
	unreachable.block(away)
	f := New(Options{
		Roots: []string{root}, Timeouts: shortTimeouts,
		BeforeIO: func(p string) { h.beforeIO(p); unreachable.beforeIO(p) },
		StorageLocations: func(context.Context) ([]StoragePath, error) {
			return []StoragePath{{ID: "dead", Path: dead}, {ID: "away", Path: away, Unreachable: true}}, nil
		},
	})
	for _, tt := range []struct{ path, codes string }{
		{free, ""},
		{root, "OVERLAPS_STORAGE_LOCATION=ERROR"},
	} {
		resp, err := f.Validate(t.Context(), tt.path, storagePurpose)
		if err != nil || codes(resp) != tt.codes {
			t.Errorf("%s: %q, %v", tt.path, codes(resp), err)
		}
	}
	if n := unreachable.entered(); n != 0 {
		t.Errorf("an unreachable location was looked at %d times", n)
	}
}

func TestRelate(t *testing.T) {
	root := tempDir(t)
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	mkdir(t, filepath.Join(a, "x"), b)
	at := identify(a)
	// The same directory under another name, as a bind mount gives.
	alias := place{path: "/elsewhere", info: at.info}
	under := identify(filepath.Join(a, "x"))
	under.path = "/elsewhere/x"
	for _, tt := range []struct {
		name string
		a, b place
		want relation
	}{
		{"same name", at, place{path: a}, same},
		{"same directory", alias, at, same},
		{"inside by identity", under, alias, inside},
		{"holds by identity", alias, under, holds},
		{"apart", identify(b), at, apart},
		{"prefix of a name", place{path: a + "2"}, place{path: a}, apart},
	} {
		if got := relate(tt.a, tt.b); got != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, got, tt.want)
		}
	}
}
