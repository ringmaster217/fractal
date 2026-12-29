//go:build unix

package fsaccess

import (
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/code"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const storagePurpose = fractalv1.ValidateFilesystemPathRequest_STORAGE_LOCATION

// layout makes root/{a/b,file.txt} beside outside/{secret.txt} and root2.
func layout(t *testing.T) (dir, root string, f *FS) {
	t.Helper()
	dir = tempDir(t)
	root = filepath.Join(dir, "root")
	mkdir(t, filepath.Join(root, "a", "b"), filepath.Join(dir, "outside"), filepath.Join(dir, "root2"))
	write(t, filepath.Join(root, "file.txt"), "sentinel-contents")
	write(t, filepath.Join(dir, "outside", "secret.txt"), "sentinel-contents")
	return dir, root, New(Options{Roots: []string{root}})
}

// expect is what a path resolves to: a path under the root that exists, one
// that does not, or the refusal.
type expect int

const (
	found expect = iota
	missing
	refused
)

func TestResolveDotDot(t *testing.T) {
	dir, root, f := layout(t)
	link(t, "a/b", filepath.Join(root, "link"))
	link(t, "../outside", filepath.Join(root, "out"))
	for _, tt := range []struct {
		path string // after dir; joined by hand, as Join would clean it
		want expect
		real string
	}{
		{"root", found, "root"},
		{"root/", found, "root"},
		{"root//a/./b", found, "root/a/b"},
		{"root/a/..", found, "root"},
		{"root/../root/a", found, "root/a"},
		// ".." goes up from where a link leads, not from the link.
		{"root/link/..", found, "root/a"},
		{"root/link/../b", found, "root/a/b"},
		{"root/missing", missing, ""},
		{"root/missing/..", missing, ""},
		{"root/missing/../a", missing, ""},
		{"root/file.txt/..", missing, ""},
		{"root/file.txt/x", missing, ""},
		{"root/..", refused, ""},
		{"root/../outside", refused, ""},
		{"root/a/../../x", refused, ""},
		{"root/a/b/../../../outside/secret.txt", refused, ""},
		{"root/out", refused, ""},
		{"root/out/..", refused, ""},
		{"root/missing/../../outside", refused, ""},
		{"outside", refused, ""},
		{"outside/secret.txt", refused, ""},
		{"outside/absent", refused, ""},
		{"outside/absent/../../root", refused, ""},
		// A sibling whose name starts like the root.
		{"root2", refused, ""},
		{"root/../root2", refused, ""},
		{"roo", refused, ""},
		{"", refused, ""},
	} {
		path := dir + "/" + tt.path
		t.Run(tt.path, func(t *testing.T) {
			ctx := t.Context()
			want := filepath.Join(dir, tt.real)

			v, err := f.Validate(ctx, path, storagePurpose)
			switch tt.want {
			case refused:
				wantOutside(t, err)
			case found:
				if err != nil || !v.Exists {
					t.Errorf("validate: %v, %v", v, err)
				}
				if got, err := f.Canonical(ctx, "path", path); err != nil || got != want {
					t.Errorf("canonical: %q, %v, want %q", got, err, want)
				}
			case missing:
				if err != nil || v.Exists {
					t.Errorf("validate: %v, %v", v, err)
				}
			}

			resp, err := browse(ctx, f, path)
			switch tt.want {
			case refused:
				wantOutside(t, err)
			case found:
				if strings.HasSuffix(tt.path, ".txt") {
					wantCode(t, err, code.Code_INVALID_ARGUMENT)
				} else if err != nil || resp.Path != want {
					t.Errorf("browse: %v, %v", resp, err)
				}
			case missing:
				wantCode(t, err, code.Code_NOT_FOUND)
			}

			c, err := f.Complete(ctx, path+"/", 0)
			switch tt.want {
			case refused:
				wantOutside(t, err)
			case missing:
				if err != nil || len(c.Candidates) != 0 || c.CommonPrefix != path+"/" {
					t.Errorf("complete: %v, %v", c, err)
				}
			default:
				if err != nil {
					t.Errorf("complete: %v", err)
				}
			}
		})
	}
}

func TestResolveNoRoots(t *testing.T) {
	f := New(Options{})
	for _, p := range []string{"/", "/etc", "/absent", t.TempDir()} {
		_, err := browse(t.Context(), f, p)
		wantOutside(t, err)
		_, err = f.Complete(t.Context(), p+"/", 0)
		wantOutside(t, err)
		_, err = f.Validate(t.Context(), p, storagePurpose)
		wantOutside(t, err)
	}
	resp, err := f.ListRoots(t.Context())
	if err != nil || len(resp.Roots) != 0 {
		t.Error(resp, err)
	}
}

func TestResolveInput(t *testing.T) {
	_, root, f := layout(t)
	for name, p := range map[string]string{
		"empty": "", "relative": "a/b", "NUL": root + "/a\x00b", "not UTF-8": root + "/\xff",
		"too long": root + "/" + strings.Repeat("a/", 2100),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := browse(t.Context(), f, p)
			wantCode(t, err, code.Code_INVALID_ARGUMENT)
			_, err = f.Complete(t.Context(), p, 0)
			wantCode(t, err, code.Code_INVALID_ARGUMENT)
			_, err = f.Validate(t.Context(), p, storagePurpose)
			wantCode(t, err, code.Code_INVALID_ARGUMENT)
		})
	}
	_, err := f.Validate(t.Context(), root, fractalv1.ValidateFilesystemPathRequest_PURPOSE_UNSPECIFIED)
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
	_, err = f.Complete(t.Context(), root, -1)
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
}

func TestRootIsSlash(t *testing.T) {
	_, root, _ := layout(t)
	f := New(Options{Roots: []string{"/"}})
	resp, err := browse(t.Context(), f, root)
	if err != nil || resp.ParentPath != filepath.Dir(root) {
		t.Error(resp, err)
	}
	resp, err = browse(t.Context(), f, "/")
	if err != nil || resp.ParentPath != "" {
		t.Error(resp.GetParentPath(), err)
	}
}

func TestEscapingSymlinks(t *testing.T) {
	dir, root, f := layout(t)
	outside := filepath.Join(dir, "outside")
	link(t, outside, filepath.Join(root, "abs"))
	link(t, "../outside", filepath.Join(root, "rel"))
	link(t, "abs", filepath.Join(root, "chain"))
	link(t, filepath.Join(outside, "secret.txt"), filepath.Join(root, "to-file"))
	link(t, filepath.Join(outside, "absent"), filepath.Join(root, "to-absent"))
	link(t, "../../outside/absent/deeper", filepath.Join(root, "to-deeper"))
	link(t, "a", filepath.Join(root, "stays"))
	link(t, "loop-b", filepath.Join(root, "loop-a"))
	link(t, "loop-a", filepath.Join(root, "loop-b"))
	ctx := t.Context()
	escaping := []string{"abs", "rel", "chain", "to-file", "to-absent", "to-deeper"}

	for _, includeFiles := range []bool{true, false} {
		resp, _, err := f.Browse(ctx, BrowseQuery{Path: root, IncludeFiles: includeFiles, Size: 100})
		if err != nil {
			t.Fatal(err)
		}
		// The same for targets that exist, do not, are files or directories.
		for _, name := range escaping {
			e := entry(t, resp.Entries, name)
			if e.Type != fractalv1.FilesystemEntry_OTHER || !e.IsSymlink || e.Readable || e.Writable ||
				e.SizeBytes != 0 || e.ChildDirectoryCount != -1 || e.ModifyTime == nil || e.Path != filepath.Join(root, name) {
				t.Errorf("%s: %v", name, e)
			}
		}
		if e := entry(t, resp.Entries, "stays"); e.Type != fractalv1.FilesystemEntry_DIRECTORY || !e.Readable || !e.IsSymlink {
			t.Errorf("stays: %v", e)
		}
		if got := strings.Contains(names(resp.Entries), "loop-a"); got != includeFiles {
			t.Errorf("includeFiles %v lists the loop: %v", includeFiles, got)
		}
	}

	for _, name := range escaping {
		p := filepath.Join(root, name)
		for _, path := range []string{p, p + "/x", p + "/.."} {
			_, err := browse(ctx, f, path)
			wantOutside(t, err)
			_, err = f.Validate(ctx, path, storagePurpose)
			wantOutside(t, err)
		}
		_, err := f.Complete(ctx, p+"/", 0)
		wantOutside(t, err)
	}
	_, err := browse(ctx, f, filepath.Join(root, "loop-a"))
	wantCode(t, err, code.Code_INVALID_ARGUMENT)
}

func TestSymlinkedRoot(t *testing.T) {
	dir := tempDir(t)
	target := filepath.Join(dir, "disk", "media")
	mkdir(t, filepath.Join(target, "movies"), filepath.Join(dir, "srv"), filepath.Join(dir, "other"))
	// Two hops, the second relative.
	link(t, filepath.Join(dir, "other", "hop"), filepath.Join(dir, "srv", "media"))
	link(t, "../disk/media", filepath.Join(dir, "other", "hop"))
	configured := filepath.Join(dir, "srv", "media")
	gone := filepath.Join(dir, "gone")
	f := New(Options{Roots: []string{configured, gone}})
	ctx := t.Context()

	for _, p := range []string{configured, target, filepath.Join(dir, "other", "hop")} {
		resp, err := browse(ctx, f, p)
		if err != nil || resp.Path != target || resp.ParentPath != "" || names(resp.Entries) != "movies" {
			t.Errorf("%s: %v, %v", p, resp, err)
		}
		resp, err = browse(ctx, f, p+"/movies")
		if err != nil || resp.Path != filepath.Join(target, "movies") || resp.ParentPath != target {
			t.Errorf("%s/movies: %v, %v", p, resp, err)
		}
	}
	for _, p := range []string{filepath.Join(dir, "disk"), filepath.Join(dir, "srv"), filepath.Join(dir, "other")} {
		_, err := browse(ctx, f, p)
		wantOutside(t, err)
	}
	// A missing root is still a root, by its name.
	_, err := browse(ctx, f, gone)
	wantCode(t, err, code.Code_NOT_FOUND)
	_, err = browse(ctx, f, gone+"/x")
	wantCode(t, err, code.Code_NOT_FOUND)

	roots, err := f.ListRoots(ctx)
	if err != nil || len(roots.Roots) != 2 {
		t.Fatal(roots, err)
	}
	r := roots.Roots[0]
	if r.Path != configured || r.Name != "media" || !r.IsSymlink || r.Type != fractalv1.FilesystemEntry_DIRECTORY ||
		!r.Readable || !r.Writable || r.ChildDirectoryCount != 1 {
		t.Errorf("symlinked root: %v", r)
	}
	r = roots.Roots[1]
	if r.Path != gone || r.IsSymlink || r.Type != fractalv1.FilesystemEntry_OTHER || r.Readable || r.ChildDirectoryCount != -1 {
		t.Errorf("missing root: %v", r)
	}
}
