package fsaccess

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// tempDir is a temporary directory by its real path.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkdir(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// hanger makes disk calls about chosen paths block until the test ends.
type hanger struct {
	mu      sync.Mutex
	blocked []string // a path and everything under it
	calls   map[string]int
	release chan struct{}
}

func newHanger(t *testing.T) *hanger {
	h := &hanger{calls: map[string]int{}, release: make(chan struct{})}
	t.Cleanup(func() { close(h.release) })
	return h
}

func (h *hanger) block(paths ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.blocked = append(h.blocked, paths...)
}

func (h *hanger) beforeIO(path string) {
	h.mu.Lock()
	hit := slices.ContainsFunc(h.blocked, func(b string) bool { return Within(b, path) })
	if hit {
		h.calls[path]++
	}
	h.mu.Unlock()
	if hit {
		<-h.release
	}
}

// entered is how many calls have run into a blocked path.
func (h *hanger) entered() (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		n += c
	}
	return n
}

func wantCode(t *testing.T, err error, want code.Code) {
	t.Helper()
	if err == nil {
		t.Errorf("no error, want %s", want)
		return
	}
	if got := apierr.From(err).Code; got != want {
		t.Errorf("%s: %v, want %s", got, err, want)
	}
}

func wantOutside(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, errOutsideRoots) {
		t.Errorf("%v, want the refusal for a path outside the roots", err)
	}
}

func browse(ctx context.Context, f *FS, path string) (*fractalv1.BrowseFilesystemResponse, error) {
	resp, _, err := f.Browse(ctx, BrowseQuery{Path: path, IncludeFiles: true, IncludeHidden: true, Size: 1000})
	return resp, err
}

func names(entries []*fractalv1.FilesystemEntry) string {
	var out []string
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return strings.Join(out, " ")
}

func entry(t *testing.T, entries []*fractalv1.FilesystemEntry, name string) *fractalv1.FilesystemEntry {
	t.Helper()
	i := slices.IndexFunc(entries, func(e *fractalv1.FilesystemEntry) bool { return e.Name == name })
	if i < 0 {
		t.Fatalf("no entry %q in %q", name, names(entries))
	}
	return entries[i]
}
