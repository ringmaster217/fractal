package fsaccess

// What BrowseFilesystem, CompleteFilesystemPath and ListFilesystemRoots share:
// classifying the entries of a directory and describing the ones returned.

import (
	"cmp"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Bounds on the work of one listing (spec section 7.9.1).
const (
	maxEntries  = 100_000 // entries of a listed directory
	maxCounted  = 1_000   // entries of a directory whose children are counted
	maxExamined = 20_000  // entries examined by all the counts of one request
)

var errTooManyEntries = errors.New("too many entries")

// Cursor is the sort key of a listed entry: directories first, then by name
// ignoring case.
type Cursor struct {
	Rank int    `json:"r"`
	Fold string `json:"f"`
	Name string `json:"n"`
}

func compareCursors(a, b Cursor) int {
	return cmp.Or(cmp.Compare(a.Rank, b.Rank), strings.Compare(a.Fold, b.Fold), strings.Compare(a.Name, b.Name))
}

type linkState int

const (
	notLink    linkState = iota
	linked               // a link to something inside the roots
	outside              // a link that leaves the roots
	dangling             // a link that leads nowhere the server can tell
	unanswered           // a link that could not be followed in time
)

// item is an entry that has been classified but not looked at further.
type item struct {
	name   string
	typ    fractalv1.FilesystemEntry_Type // of the target, for a link
	link   linkState
	target resolved // for linked
}

func (it item) cursor() Cursor {
	rank := 1
	if it.typ == fractalv1.FilesystemEntry_DIRECTORY {
		rank = 0
	}
	return Cursor{Rank: rank, Fold: filter.Fold(it.name), Name: it.name}
}

func compareItems(a, b item) int { return compareCursors(a.cursor(), b.cursor()) }

func typeOf(mode fs.FileMode) fractalv1.FilesystemEntry_Type {
	switch {
	case mode.IsDir():
		return fractalv1.FilesystemEntry_DIRECTORY
	case mode&fs.ModeType == 0:
		return fractalv1.FilesystemEntry_FILE
	}
	return fractalv1.FilesystemEntry_OTHER
}

// listing is the work of one request on a set of entries.
type listing struct {
	f  *FS
	rs rootSet
	// waited is the time spent on calls that did not answer. At the budget no
	// more are made, so that a dead mount under a healthy directory cannot use
	// up the whole request.
	waited   time.Duration
	examined int // by child counts
}

// entryCall is a bounded call about one entry.
func entryCall[T any](ctx context.Context, l *listing, key, path string, fn func(context.Context) (T, error)) (T, error) {
	var zero T
	if l.waited >= l.f.timeouts.Budget {
		return zero, ErrHung
	}
	start := time.Now()
	v, err := Do(ctx, l.f.entries, key, path, l.f.timeouts.Entry, fn)
	if noAnswer(err) {
		l.waited += time.Since(start)
	}
	return v, err
}

// noAnswer reports that a call failed for want of an answer, so that nothing is
// known about what it asked.
func noAnswer(err error) bool {
	// fn's own deadline can pass a moment before the guard's timer.
	return errors.Is(err, ErrHung) || errors.Is(err, context.DeadlineExceeded)
}

// readEntries reads the entries of an open directory, sorted by name, so that
// the same ones are reached each time when the waiting budget runs out.
func readEntries(ctx context.Context, dir *os.File, limit int) ([]fs.DirEntry, error) {
	var out []fs.DirEntry
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch, err := dir.ReadDir(1000)
		out = append(out, batch...)
		if len(out) > limit {
			return nil, errTooManyEntries
		}
		if errors.Is(err, io.EOF) {
			slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// classify works out what each entry of dir that match accepts is. Every
// symlink is resolved, as the order of a listing depends on it, and no failure
// of one fails the listing. Names that are not UTF-8 cannot be returned and are
// left out.
func (l *listing) classify(ctx context.Context, dir string, entries []fs.DirEntry, match func(name string) bool) ([]item, error) {
	var out []item
	for _, d := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := d.Name()
		if !utf8.ValidString(name) || !match(name) {
			continue
		}
		if d.Type()&fs.ModeSymlink == 0 {
			out = append(out, item{name: name, typ: typeOf(d.Type())})
			continue
		}
		path := filepath.Join(dir, name)
		res, err := entryCall(ctx, l, "link\x00"+path, path, func(ctx context.Context) (resolved, error) {
			return l.f.resolve(ctx, l.rs, "path", path)
		})
		it := item{name: name, typ: fractalv1.FilesystemEntry_OTHER}
		switch {
		case errors.Is(err, errOutsideRoots):
			it.link = outside
		case ctx.Err() != nil:
			return nil, ctx.Err()
		// Under a root that does not answer, resolve says UNAVAILABLE.
		case noAnswer(err) || isUnavailable(err):
			it.link = unanswered
		case err != nil || res.info == nil:
			it.link = dangling
		default:
			it.link, it.target, it.typ = linked, res, typeOf(res.info.Mode())
		}
		out = append(out, it)
	}
	return out, nil
}

type statted struct {
	info               fs.FileInfo
	readable, writable bool
}

// describe looks at an entry of the directory dir, inside root, that is going
// to be returned. With count, the child directories of a directory are counted.
func (l *listing) describe(ctx context.Context, root, dir string, it item, count, includeHidden bool) (*fractalv1.FilesystemEntry, error) {
	path := filepath.Join(dir, it.name)
	e := &fractalv1.FilesystemEntry{
		Name:                it.name,
		Path:                path,
		Type:                it.typ,
		IsSymlink:           it.link != notLink,
		Hidden:              strings.HasPrefix(it.name, "."),
		ChildDirectoryCount: -1,
	}
	if it.link == outside || it.link == dangling || it.link == unanswered {
		// Nothing about the target: only the link's own time.
		info, err := entryCall(ctx, l, "lstat\x00"+path, path, func(context.Context) (fs.FileInfo, error) {
			return statIn(root, path)
		})
		if err == nil {
			e.ModifyTime = timestamppb.New(info.ModTime())
		}
		return e, ctx.Err()
	}

	targetRoot, target := root, path
	if it.link == linked {
		targetRoot, target = it.target.root, it.target.path
	}
	st, err := entryCall(ctx, l, "stat\x00"+path+"\x00"+target, path, func(context.Context) (statted, error) {
		info, err := statIn(targetRoot, target)
		if err != nil {
			return statted{}, err
		}
		out := statted{info: info}
		// A link that has appeared since is not followed.
		if info.Mode()&fs.ModeSymlink == 0 {
			out.readable, out.writable = access(target, info.IsDir())
		}
		return out, nil
	})
	if err != nil {
		return e, ctx.Err()
	}
	e.Readable, e.Writable = st.readable, st.writable
	e.ModifyTime = timestamppb.New(st.info.ModTime())
	if st.info.Mode().IsRegular() {
		e.SizeBytes = st.info.Size()
	}
	if count && e.Type == fractalv1.FilesystemEntry_DIRECTORY && st.readable && l.examined < l.f.maxExamined {
		type counted struct {
			n        int32
			examined int
		}
		key := "count\x00" + target + "\x00" + strconv.FormatBool(includeHidden)
		c, err := entryCall(ctx, l, key, target, func(ctx context.Context) (counted, error) {
			n, examined, err := l.f.countChildren(ctx, l.rs, targetRoot, target, includeHidden)
			return counted{n, examined}, err
		})
		l.examined += c.examined
		if err == nil {
			e.ChildDirectoryCount = c.n
		}
	}
	return e, ctx.Err()
}

// countChildren counts the directories in dir, and the links to directories
// inside the roots. A directory with too many entries counts as -1.
func (f *FS) countChildren(ctx context.Context, rs rootSet, root, dir string, includeHidden bool) (n int32, examined int, err error) {
	d, err := openDir(root, dir)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(f.maxCounted + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, 0, err
	}
	if len(entries) > f.maxCounted {
		return -1, len(entries), nil
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return 0, len(entries), err
		}
		name := e.Name()
		if !utf8.ValidString(name) || (!includeHidden && strings.HasPrefix(name, ".")) {
			continue
		}
		switch {
		case e.IsDir():
			n++
		case e.Type()&fs.ModeSymlink != 0:
			if res, err := f.resolve(ctx, rs, "path", filepath.Join(dir, name)); err == nil && res.isDir() {
				n++
			}
		}
	}
	return n, len(entries), nil
}
