package fsaccess

// Whether a directory is, holds or is held by a library or a storage location.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// place is a directory to compare: its canonical path and, where the disk was
// asked, what it and the directories above it are.
type place struct {
	path  string
	info  fs.FileInfo   // nil if it does not exist
	above []fs.FileInfo // those that exist
}

type relation int

const (
	apart  relation = iota
	same            // one directory
	inside          // the first is inside the second
	holds           // the second is inside the first
)

// relate compares by name, and by identity to catch bind mounts and
// filesystems that ignore case.
func relate(a, b place) relation {
	isIn := func(infos []fs.FileInfo, x fs.FileInfo) bool {
		return x != nil && slices.ContainsFunc(infos, func(i fs.FileInfo) bool { return os.SameFile(i, x) })
	}
	switch {
	case a.path == b.path || (a.info != nil && b.info != nil && os.SameFile(a.info, b.info)):
		return same
	case Within(b.path, a.path) || isIn(a.above, b.info):
		return inside
	case Within(a.path, b.path) || isIn(b.above, a.info):
		return holds
	}
	return apart
}

// identify asks the disk what a canonical path and those above it are.
func identify(path string) place {
	out := place{path: path}
	for i, p := range prefixes(path) {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		if i == 0 {
			out.info = info
		} else {
			out.above = append(out.above, info)
		}
	}
	return out
}

// placeOf canonicalises and identifies a stored path, which is trusted, in a
// bounded call. One that does not answer is compared by its name.
func (f *FS) placeOf(ctx context.Context, path string) (place, error) {
	out, err := Do(ctx, f.system, "overlap\x00"+path, path, f.timeouts.Other, func(ctx context.Context) (place, error) {
		w, err := walk(ctx, path, nil, f.beforeIO)
		if errors.Is(err, errTooManyLinks) || errors.Is(err, errTooLong) {
			return place{path: path}, nil
		}
		if err != nil {
			return place{}, err
		}
		return identify(w.path), nil
	})
	if errors.Is(err, ErrHung) {
		return place{path: path}, nil
	}
	return out, err
}

// overlaps adds the issues of the canonical path against the libraries and
// storage locations.
func (f *FS) overlaps(ctx context.Context, resp *fractalv1.ValidateFilesystemPathResponse,
	path string, purpose Purpose, except string,
) error {
	forLibrary := purpose == fractalv1.ValidateFilesystemPathRequest_LIBRARY
	type other struct {
		path    string
		library bool
		byName  bool // without touching it
		at      place
		err     error
	}
	var others []*other
	if !forLibrary && f.libraries != nil {
		dirs, err := f.libraries(ctx)
		if err != nil {
			return err
		}
		for _, d := range dirs {
			others = append(others, &other{path: d, library: true})
		}
	}
	if f.storage != nil {
		locations, err := f.storage(ctx)
		if err != nil {
			return err
		}
		for _, l := range locations {
			if except == "" || l.ID != except {
				others = append(others, &other{path: l.Path, byName: l.Unreachable})
			}
		}
	}
	if len(others) == 0 {
		return nil
	}
	candidate := identify(path)
	var wg sync.WaitGroup
	for _, o := range others {
		if o.byName {
			o.at = place{path: o.path}
			continue
		}
		wg.Go(func() { o.at, o.err = f.placeOf(ctx, o.path) })
	}
	wg.Wait()

	const (
		warning = fractalv1.ValidateFilesystemPathResponse_WARNING
		failure = fractalv1.ValidateFilesystemPathResponse_ERROR
	)
	for _, o := range others {
		if o.err != nil {
			return o.err
		}
		rel := relate(candidate, o.at)
		switch {
		case rel == apart:
		case o.library && rel == holds:
			addIssue(resp, IssueContainsLibrary, failure, "a library directory is inside the path")
		case o.library:
			addIssue(resp, IssueNestedUnderLibrary, failure, "the path is a library directory or is inside one")
		case forLibrary && rel == holds:
			addIssue(resp, IssueContainsStorageLocation, failure, "a storage location is inside the path")
		case forLibrary:
			addIssue(resp, IssueNestedUnderStorageLocation, failure, "the path is a storage location or is inside one")
		case purpose == fractalv1.ValidateFilesystemPathRequest_IMAGE_CACHE:
			addIssue(resp, IssueOverlapsStorageLocation, warning, "the path overlaps a storage location")
		case rel == same:
			addIssue(resp, IssueAlreadyStorageLocation, warning, "the directory is already a storage location")
		default:
			addIssue(resp, IssueOverlapsStorageLocation, failure, "the path is inside a storage location or contains one")
		}
	}
	return nil
}
