package fsaccess

// The confined resolution of client paths (spec section 7.9.1). Every method
// that takes a path from a client goes through resolve.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

const (
	// maxPathBytes is the longest path a client may send, and the longest one
	// that link targets may build up.
	maxPathBytes = 4096
	// maxLinks is how many symlinks one path may go through.
	maxLinks = 40
)

// errOutsideRoots is the one answer for every path outside the roots, whatever
// is or is not there. It never names a path.
var errOutsideRoots = apierr.PermissionDenied("the path is outside the server's browse roots (--browse-roots)")

var (
	errTooManyLinks = errors.New("too many symbolic links")
	errTooLong      = errors.New("path too long")
)

// Within reports whether p is dir or is inside it, comparing whole components.
// Both are cleaned and absolute.
func Within(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// prefixes returns p and every directory above it.
func prefixes(p string) []string {
	var out []string
	for {
		out = append(out, p)
		parent := filepath.Dir(p)
		if parent == p {
			return out
		}
		p = parent
	}
}

// components splits a path into its names, keeping "" , "." and "..".
func components(p string) []string {
	return strings.Split(filepath.ToSlash(p[len(filepath.VolumeName(p)):]), "/")
}

// walked is where a walk ended.
type walked struct {
	path string // physical, as far as the path exists, then by name
	// exists is false if a component is missing or cannot be looked at, or if
	// ".." follows something that is not a directory.
	exists bool
	// denied is set if a component could not be searched.
	denied bool
}

// walk follows the absolute path p one component at a time, as the kernel
// would. check is called with each path before it is looked at, and can refuse
// it; before is called just ahead of the disk access.
func walk(ctx context.Context, p string, check func(next string) error, before func(path string)) (walked, error) {
	top := filepath.VolumeName(p) + string(filepath.Separator)
	cur := top // physical, apart from the last missing components
	queue := components(p)
	var (
		missing       int // trailing components of cur that could not be looked at
		isDir         = true
		broken, noted bool // the path as written does not exist; denied
		links         int
	)
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return walked{}, err
		}
		name := queue[0]
		queue = queue[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			if missing > 0 || !isDir {
				broken = true
			}
			if missing > 0 {
				missing--
			}
			cur = filepath.Dir(cur)
			// What is left of cur once nothing is missing was a directory.
			isDir = true
			continue
		}
		next := filepath.Join(cur, name)
		if check != nil {
			if err := check(next); err != nil {
				return walked{}, err
			}
		}
		if len(next) > maxPathBytes {
			return walked{}, errTooLong
		}
		if missing > 0 {
			cur, missing = next, missing+1
			continue
		}
		if before != nil {
			before(next)
		}
		info, err := os.Lstat(next)
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			if links++; links > maxLinks {
				return walked{}, errTooManyLinks
			}
			var target string
			if target, err = os.Readlink(next); err == nil {
				if filepath.IsAbs(target) {
					cur = top
				}
				queue = append(components(target), queue...)
				continue
			}
		}
		if err != nil {
			// Anything but "not there" means it cannot be looked at.
			if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) && !errors.Is(err, syscall.ENAMETOOLONG) {
				noted = true
			}
			cur, missing = next, 1
			continue
		}
		cur, isDir = next, info.IsDir()
	}
	return walked{path: cur, exists: missing == 0 && !broken, denied: noted}, nil
}

// rootSet is the browse roots as they resolve now.
type rootSet struct {
	real []string // real paths of the roots that answered
	// waypoints are the paths a walk may look at on its way into a root: every
	// one visited while resolving the roots.
	waypoints map[string]bool
	hung      []string // paths of roots that did not answer
}

// inRoot returns the longest real root containing p.
func (rs rootSet) inRoot(p string) (string, bool) {
	best := ""
	for _, r := range rs.real {
		if len(r) > len(best) && Within(r, p) {
			best = r
		}
	}
	return best, best != ""
}

func (rs rootSet) isHung(p string) bool {
	for _, h := range rs.hung {
		if Within(h, p) {
			return true
		}
	}
	return false
}

type rootWalk struct {
	real    string
	ok      bool // false: a symlink loop, so the root contains nothing
	visited []string
}

// resolveRoots resolves the configured roots, each in its own bounded call.
// They are trusted, so nothing restricts the walk, and a part that is missing
// (an unmounted drive) stays as it is written.
func (f *FS) resolveRoots(ctx context.Context) (rootSet, error) {
	walks := make([]rootWalk, len(f.roots))
	errs := make([]error, len(f.roots))
	var wg sync.WaitGroup
	for i, root := range f.roots {
		wg.Go(func() {
			walks[i], errs[i] = Do(ctx, f.system, "root\x00"+root, root, f.timeouts.Root,
				func(ctx context.Context) (rootWalk, error) {
					var out rootWalk
					w, err := walk(ctx, root, func(next string) error {
						out.visited = append(out.visited, next)
						return nil
					}, f.beforeIO)
					if errors.Is(err, errTooManyLinks) || errors.Is(err, errTooLong) {
						return out, nil
					}
					out.real, out.ok = w.path, err == nil
					return out, err
				})
		})
	}
	wg.Wait()

	rs := rootSet{waypoints: map[string]bool{}}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, root := range f.roots {
		switch {
		case errors.Is(errs[i], ErrHung):
			// A hung root resolves to nothing. Its paths as they are known have
			// to be reachable by name, to answer "unavailable" under them.
			names := []string{root}
			if real := f.lastReal[root]; real != "" {
				names = append(names, real)
			}
			for _, name := range names {
				rs.hung = append(rs.hung, name)
				for _, p := range prefixes(name) {
					rs.waypoints[p] = true
				}
			}
		case errs[i] != nil:
			return rootSet{}, errs[i]
		default:
			for _, p := range walks[i].visited {
				rs.waypoints[p] = true
			}
			if walks[i].ok {
				rs.real = append(rs.real, walks[i].real)
				f.lastReal[root] = walks[i].real
			}
		}
	}
	return rs, nil
}

// resolved is a client path that is inside the roots.
type resolved struct {
	path   string      // canonical
	root   string      // real root containing it
	info   fs.FileInfo // nil if it does not exist or cannot be statted
	denied bool        // a component inside the roots could not be searched
}

func (r resolved) isDir() bool { return r.info != nil && r.info.IsDir() }

// CheckPath refuses what cannot be a path: it must be absolute UTF-8 of at most
// 4096 bytes without NUL. field names it in the error.
func CheckPath(field, p string) error {
	switch {
	case p == "":
		return apierr.InvalidField(field, "is required")
	case len(p) > maxPathBytes:
		return apierr.InvalidField(field, "is longer than %d bytes", maxPathBytes)
	case strings.ContainsRune(p, 0) || !utf8.ValidString(p):
		return apierr.InvalidField(field, "is not a valid path")
	case !filepath.IsAbs(p):
		return apierr.InvalidField(field, "must be an absolute path")
	}
	return nil
}

// resolve follows a client's path, which has passed CheckPath or is a link
// found in a listing, and confines it to the roots. The error is
// INVALID_ARGUMENT, errOutsideRoots, or UNAVAILABLE under a root that does not
// answer.
func (f *FS) resolve(ctx context.Context, rs rootSet, field, p string) (resolved, error) {
	// Refusing before looking means that nothing outside the roots and the way
	// to them is touched.
	w, err := walk(ctx, p, func(next string) error {
		if rs.isHung(next) {
			return Unavailable()
		}
		if _, ok := rs.inRoot(next); !ok && !rs.waypoints[next] {
			return errOutsideRoots
		}
		return nil
	}, f.beforeIO)
	switch {
	case errors.Is(err, errTooManyLinks):
		return resolved{}, apierr.InvalidField(field, "has too many symbolic links")
	case errors.Is(err, errTooLong):
		return resolved{}, apierr.InvalidField(field, "is too long")
	case err != nil:
		return resolved{}, err
	}
	if rs.isHung(w.path) {
		return resolved{}, Unavailable()
	}
	root, ok := rs.inRoot(w.path)
	if !ok {
		return resolved{}, errOutsideRoots
	}
	if !utf8.ValidString(w.path) {
		return resolved{}, apierr.InvalidField(field, "resolves to a path that is not UTF-8")
	}
	out := resolved{path: w.path, root: root, denied: w.denied}
	if w.exists {
		info, err := statIn(root, w.path)
		switch {
		case err == nil:
			out.info = info
		case !errors.Is(err, fs.ErrNotExist):
			out.denied = true
		}
	}
	return out, nil
}

// statIn stats a resolved path without letting a symlink that has appeared
// since lead out of its root.
func statIn(root, path string) (fs.FileInfo, error) {
	if path == root {
		return os.Lstat(root)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return nil, err
	}
	return r.Lstat(rel)
}

// openDir opens a resolved directory, again through its root.
func openDir(root, path string) (*os.File, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	// The file stays usable after the root is closed.
	defer func() { _ = r.Close() }()
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return nil, err
	}
	// Opened only if it is a directory, and without blocking, so that a FIFO
	// that has taken its place cannot hang the call.
	info, err := r.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOTDIR}
	}
	dir, err := r.OpenFile(rel, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, err
	}
	if info, err := dir.Stat(); err != nil || !info.IsDir() {
		_ = dir.Close()
		return nil, &fs.PathError{Op: "open", Path: path, Err: syscall.ENOTDIR}
	}
	return dir, nil
}

// Canonical returns the real path of a client's path, or the refusal: 403
// outside the roots. field names the path in errors.
func (f *FS) Canonical(ctx context.Context, field, path string) (string, error) {
	if err := CheckPath(field, path); err != nil {
		return "", err
	}
	return Request(ctx, f, "canonical\x00"+field+"\x00"+path, func(ctx context.Context) (string, error) {
		rs, err := f.resolveRoots(ctx)
		if err != nil {
			return "", err
		}
		res, err := f.resolve(ctx, rs, field, path)
		return res.path, err
	})
}
