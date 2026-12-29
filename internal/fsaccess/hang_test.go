//go:build unix

package fsaccess

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const short = 250 * time.Millisecond

var shortTimeouts = Timeouts{Request: 10 * short, Root: short, Entry: short, Other: short, Budget: 3 * short}

func TestHungRoot(t *testing.T) {
	healthy, hung := tempDir(t), tempDir(t)
	mkdir(t, filepath.Join(healthy, "a"))
	h := newHanger(t)
	h.block(hung)
	f := New(Options{Roots: []string{healthy, hung}, Timeouts: shortTimeouts, BeforeIO: h.beforeIO})
	ctx := t.Context()

	for range 2 {
		if resp, err := browse(ctx, f, healthy); err != nil || names(resp.Entries) != "a" {
			t.Fatal(resp, err)
		}
		roots, err := f.ListRoots(ctx)
		if err != nil || len(roots.Roots) != 2 {
			t.Fatal(roots, err)
		}
		if r := roots.Roots[1]; r.Path != hung || r.Readable || r.Type != fractalv1.FilesystemEntry_OTHER {
			t.Errorf("hung root: %v", r)
		}
		if r := roots.Roots[0]; !r.Readable {
			t.Errorf("healthy root: %v", r)
		}
		for _, p := range []string{hung, hung + "/x/y"} {
			_, err := browse(ctx, f, p)
			wantCode(t, err, code.Code_UNAVAILABLE)
			_, err = f.Validate(ctx, p, storagePurpose)
			wantCode(t, err, code.Code_UNAVAILABLE)
		}
	}
	// One call is stuck however often it was asked for.
	if n := h.entered(); n != 1 {
		t.Errorf("%d calls ran into the hung root", n)
	}
}

func TestHungOnlyRoot(t *testing.T) {
	dir := tempDir(t)
	root := filepath.Join(dir, "mnt", "nas")
	mkdir(t, root)
	h := newHanger(t)
	h.block(root)
	f := New(Options{Roots: []string{root}, Timeouts: shortTimeouts, BeforeIO: h.beforeIO})
	for _, p := range []string{root, root + "/x"} {
		_, err := browse(t.Context(), f, p)
		wantCode(t, err, code.Code_UNAVAILABLE)
		_, err = f.Complete(t.Context(), p+"/", 0)
		wantCode(t, err, code.Code_UNAVAILABLE)
	}
	for _, p := range []string{"/etc", dir + "/other", "/"} {
		_, err := browse(t.Context(), f, p)
		wantOutside(t, err)
	}
}

// A symlinked root that has answered is known by its real path once it hangs.
func TestHungSymlinkedRoot(t *testing.T) {
	dir := tempDir(t)
	target, configured := filepath.Join(dir, "disk", "media"), filepath.Join(dir, "srv", "media")
	mkdir(t, target, filepath.Join(dir, "srv"))
	link(t, target, configured)
	h := newHanger(t)
	f := New(Options{Roots: []string{configured}, Timeouts: shortTimeouts, BeforeIO: h.beforeIO})
	if _, err := browse(t.Context(), f, configured); err != nil {
		t.Fatal(err)
	}
	h.block(target)
	for _, p := range []string{configured, target, target + "/x"} {
		_, err := browse(t.Context(), f, p)
		wantCode(t, err, code.Code_UNAVAILABLE)
	}
}

func TestHungEntries(t *testing.T) {
	root := tempDir(t)
	mkdir(t, filepath.Join(root, "dir", "mount"), filepath.Join(root, "dir", "ok"), filepath.Join(root, "elsewhere", "target"))
	link(t, "../elsewhere/target", filepath.Join(root, "dir", "into"))
	h := newHanger(t)
	h.block(filepath.Join(root, "dir", "mount"), filepath.Join(root, "elsewhere"))
	f := New(Options{Roots: []string{root}, Timeouts: shortTimeouts, BeforeIO: h.beforeIO})

	resp, err := browse(t.Context(), f, filepath.Join(root, "dir"))
	if err != nil || names(resp.Entries) != "mount ok into" {
		t.Fatal(resp, err)
	}
	if e := resp.Entries[0]; e.Type != fractalv1.FilesystemEntry_DIRECTORY || e.Readable || e.SizeBytes != 0 || e.ChildDirectoryCount != -1 {
		t.Errorf("hung entry: %v", e)
	}
	if e := resp.Entries[1]; !e.Readable {
		t.Errorf("healthy entry: %v", e)
	}
	if e := resp.Entries[2]; e.Type != fractalv1.FilesystemEntry_OTHER || e.Readable {
		t.Errorf("hung link target: %v", e)
	}
}

func TestHungDirectory(t *testing.T) {
	root := tempDir(t)
	dead := filepath.Join(root, "dead")
	mkdir(t, dead)
	h := newHanger(t)
	h.block(dead)
	f := New(Options{Roots: []string{root}, Timeouts: shortTimeouts, BeforeIO: h.beforeIO})
	for range 2 {
		_, err := browse(t.Context(), f, dead)
		wantCode(t, err, code.Code_UNAVAILABLE)
	}
	if n := h.entered(); n != 1 {
		t.Errorf("%d calls", n)
	}
	// A caller that goes away is not kept.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := browse(ctx, f, root); err == nil {
		t.Error("a cancelled request succeeded")
	}
}

func TestWaitingBudget(t *testing.T) {
	root := tempDir(t)
	blocked, dir := filepath.Join(root, "blocked"), filepath.Join(root, "dir")
	mkdir(t, blocked, dir)
	const links = 40
	for i := range links {
		link(t, fmt.Sprintf("../blocked/t%d", i), filepath.Join(dir, fmt.Sprintf("l%02d", i)))
	}
	for name, run := range map[string]func(*FS) (int, error){
		"browse": func(f *FS) (int, error) {
			resp, err := browse(t.Context(), f, dir)
			return len(resp.GetEntries()), err
		},
		"complete": func(f *FS) (int, error) {
			resp, err := f.Complete(t.Context(), dir+"/", 100)
			return len(resp.GetCandidates()), err
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHanger(t)
			h.block(blocked)
			// Without the budget, 40 links would take 40 timeouts and the
			// request would give up.
			f := New(Options{Roots: []string{root}, Timeouts: shortTimeouts, BeforeIO: h.beforeIO})
			if n, err := run(f); err != nil || n != links {
				t.Fatal(n, err)
			}
			if n := h.entered(); n > 3 {
				t.Errorf("%d calls after a budget of three timeouts", n)
			}
		})
	}
}
