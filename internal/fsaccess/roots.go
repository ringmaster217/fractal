package fsaccess

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// ListRoots describes the configured browse roots, in their order. One that is
// missing or does not answer is listed as unreadable.
func (f *FS) ListRoots(ctx context.Context) (*fractalv1.ListFilesystemRootsResponse, error) {
	out, err := Request(ctx, f, "listRoots", func(ctx context.Context) (*fractalv1.ListFilesystemRootsResponse, error) {
		rs, err := f.resolveRoots(ctx)
		if err != nil {
			return nil, err
		}
		l := &listing{f: f, rs: rs}
		out := &fractalv1.ListFilesystemRootsResponse{}
		for _, root := range f.roots {
			e, err := l.describeRoot(ctx, root)
			if err != nil {
				return nil, err
			}
			out.Roots = append(out.Roots, e)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return proto.CloneOf(out), nil
}

// describeRoot is describe for a configured root, which is trusted and keeps
// the path it was configured with.
func (l *listing) describeRoot(ctx context.Context, root string) (*fractalv1.FilesystemEntry, error) {
	name := strings.ToValidUTF8(filepath.Base(root), "\uFFFD")
	e := &fractalv1.FilesystemEntry{
		Name:                name,
		Path:                strings.ToValidUTF8(root, "\uFFFD"),
		Type:                fractalv1.FilesystemEntry_OTHER,
		Hidden:              strings.HasPrefix(name, "."),
		ChildDirectoryCount: -1,
	}
	if l.rs.isHung(root) {
		return e, nil
	}
	type rootStat struct {
		statted
		link bool
	}
	st, err := entryCall(ctx, l, "rootEntry\x00"+root, root, func(context.Context) (rootStat, error) {
		var out rootStat
		info, err := os.Lstat(root)
		if err != nil {
			return out, err
		}
		if out.link = info.Mode()&fs.ModeSymlink != 0; out.link {
			// A dangling root has nothing to describe.
			target, targetErr := os.Stat(root)
			if targetErr != nil {
				info = nil
			} else {
				info = target
			}
		}
		if out.info = info; info != nil {
			out.readable, out.writable = access(root, info.IsDir())
		}
		return out, nil
	})
	if err != nil {
		return e, ctx.Err()
	}
	e.IsSymlink = st.link
	if st.info == nil {
		return e, nil
	}
	e.Type = typeOf(st.info.Mode())
	e.Readable, e.Writable = st.readable, st.writable
	e.ModifyTime = timestamppb.New(st.info.ModTime())
	if st.info.Mode().IsRegular() {
		e.SizeBytes = st.info.Size()
	}
	if st.info.IsDir() && st.readable {
		n, err := entryCall(ctx, l, "rootCount\x00"+root, root, func(ctx context.Context) (int32, error) {
			res, err := l.f.resolve(ctx, l.rs, "path", root)
			if err != nil {
				return -1, err
			}
			n, _, err := l.f.countChildren(ctx, l.rs, res.root, res.path, false)
			return n, err
		})
		if err == nil {
			e.ChildDirectoryCount = n
		}
	}
	return e, ctx.Err()
}
