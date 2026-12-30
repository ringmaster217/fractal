package fsaccess

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// BrowseQuery is one page of a BrowseFilesystem request.
type BrowseQuery struct {
	Path          string
	IncludeFiles  bool
	IncludeHidden bool
	Size          int     // at least 1
	After         *Cursor // nil for the first page
}

func errUnreadable(cause error) error {
	e := apierr.FailedPrecondition("the server cannot read the directory")
	e.Cause = cause
	return e
}

// listError is the refusal for a directory that could not be opened or read.
func (f *FS) listError(err error) error {
	switch {
	case errors.Is(err, errTooManyEntries):
		return apierr.FailedPrecondition(fmt.Sprintf("the directory has more than %d entries", f.maxEntries))
	case errors.Is(err, fs.ErrNotExist):
		return apierr.NotFound("no such directory")
	case errors.Is(err, syscall.ENOTDIR):
		return apierr.InvalidField("path", "is not a directory")
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return err
	}
	return errUnreadable(err)
}

// readDir reads a directory that resolve has confined.
func (f *FS) readDir(ctx context.Context, res resolved) ([]fs.DirEntry, error) {
	dir, err := openDir(res.root, res.path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	return readEntries(ctx, dir, f.maxEntries)
}

// Browse lists a directory. The second result is where the next page starts,
// nil on the last one.
func (f *FS) Browse(ctx context.Context, q BrowseQuery) (*fractalv1.BrowseFilesystemResponse, *Cursor, error) {
	if err := CheckPath("path", q.Path); err != nil {
		return nil, nil, err
	}
	type page struct {
		resp *fractalv1.BrowseFilesystemResponse
		next *Cursor
	}
	var after Cursor
	if q.After != nil {
		after = *q.After
	}
	key := fmt.Sprintf("browse\x00%q %t %t %d %t %q", q.Path, q.IncludeFiles, q.IncludeHidden, q.Size, q.After != nil, fmt.Sprint(after.Rank, "\x00", after.Fold, "\x00", after.Name))
	out, err := Request(ctx, f, key, func(ctx context.Context) (page, error) {
		rs, err := f.resolveRoots(ctx)
		if err != nil {
			return page{}, err
		}
		res, err := f.resolve(ctx, rs, "path", q.Path)
		switch {
		case err != nil:
			return page{}, err
		case res.denied:
			return page{}, errUnreadable(nil)
		case res.info == nil:
			return page{}, apierr.NotFound("no such directory")
		case !res.info.IsDir():
			return page{}, apierr.InvalidField("path", "is not a directory")
		}
		if readable, _ := access(res.path, true); !readable {
			return page{}, errUnreadable(nil)
		}
		entries, err := f.readDir(ctx, res)
		if err != nil {
			return page{}, f.listError(err)
		}
		l := &listing{f: f, rs: rs}
		items, err := l.classify(ctx, res.path, entries, func(name string) bool {
			return q.IncludeHidden || !strings.HasPrefix(name, ".")
		})
		if err != nil {
			return page{}, err
		}
		if !q.IncludeFiles {
			// A link that leaves the roots, or does not answer, stays: what
			// it is, is not known.
			items = slices.DeleteFunc(items, func(it item) bool {
				return it.typ != fractalv1.FilesystemEntry_DIRECTORY && it.link != outside && it.link != unanswered
			})
		}
		slices.SortFunc(items, compareItems)

		total := int32(len(items))
		out := page{resp: &fractalv1.BrowseFilesystemResponse{Path: res.path, TotalSize: &total}}
		if parent := filepath.Dir(res.path); parent != res.path {
			if _, ok := rs.inRoot(parent); ok {
				out.resp.ParentPath = parent
			}
		}
		if q.After != nil {
			start, found := slices.BinarySearchFunc(items, after, func(it item, c Cursor) int { return compareCursors(it.cursor(), c) })
			if found {
				start++
			}
			items = items[start:]
		}
		if len(items) > q.Size {
			items = items[:q.Size]
			next := items[len(items)-1].cursor()
			out.next = &next
		}
		for _, it := range items {
			e, err := l.describe(ctx, res.root, res.path, it, true, q.IncludeHidden)
			if err != nil {
				return page{}, err
			}
			out.resp.Entries = append(out.resp.Entries, e)
		}
		return out, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return proto.CloneOf(out.resp), out.next, nil
}
