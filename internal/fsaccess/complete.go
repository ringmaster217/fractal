package fsaccess

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The number of candidates Complete returns (spec section 7.9).
const (
	defaultCandidates = 20
	maxCandidates     = 100
)

// Complete returns the entries that extend prefix. limit 0 takes the default.
func (f *FS) Complete(ctx context.Context, prefix string, limit int) (*fractalv1.CompleteFilesystemPathResponse, error) {
	if err := CheckPath("prefix", prefix); err != nil {
		return nil, err
	}
	switch {
	case limit < 0:
		return nil, apierr.InvalidField("limit", "must not be negative")
	case limit == 0:
		limit = defaultCandidates
	}
	limit = min(limit, maxCandidates)
	// What follows the last separator is only ever the start of a name, even
	// when it is "." or "..".
	cut := strings.LastIndexAny(prefix, "/"+string(os.PathSeparator)) + 1
	dirText, base := prefix[:cut], prefix[cut:]

	key := "complete\x00" + strconv.Itoa(limit) + "\x00" + prefix
	out, err := Request(ctx, f, key, func(ctx context.Context) (*fractalv1.CompleteFilesystemPathResponse, error) {
		rs, err := f.resolveRoots(ctx)
		if err != nil {
			return nil, err
		}
		res, err := f.resolve(ctx, rs, "prefix", dirText)
		if err != nil {
			return nil, err
		}
		// Nothing to complete in what is missing, not a directory or unreadable.
		none := &fractalv1.CompleteFilesystemPathResponse{CommonPrefix: prefix}
		if res.denied || !res.isDir() {
			return none, nil
		}
		if readable, _ := access(res.path, true); !readable {
			return none, nil
		}
		entries, err := f.readDir(ctx, res)
		if err != nil {
			switch {
			case ctx.Err() != nil:
				return nil, ctx.Err()
			case errors.Is(err, errTooManyEntries):
				return nil, f.listError(err)
			}
			return none, nil
		}
		l := &listing{f: f, rs: rs}
		items, err := l.classify(ctx, res.path, entries, func(name string) bool {
			return strings.HasPrefix(name, base) && (strings.HasPrefix(base, ".") || !strings.HasPrefix(name, "."))
		})
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return none, nil
		}
		slices.SortFunc(items, compareItems)

		out := &fractalv1.CompleteFilesystemPathResponse{CommonPrefix: dirText + commonPrefix(items)}
		if len(items) == 1 && items[0].typ == fractalv1.FilesystemEntry_DIRECTORY {
			out.CommonPrefix += "/"
		}
		for _, it := range items[:min(limit, len(items))] {
			e, err := l.describe(ctx, res.root, res.path, it, false, false)
			if err != nil {
				return nil, err
			}
			// It extends what was typed, which need not be canonical.
			e.Path = dirText + it.name
			out.Candidates = append(out.Candidates, e)
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return proto.CloneOf(out), nil
}

// commonPrefix is what the names of all the items start with.
func commonPrefix(items []item) string {
	common := items[0].name
	for _, it := range items[1:] {
		n := 0
		for n < len(common) && n < len(it.name) && common[n] == it.name[n] {
			n++
		}
		common = common[:n]
	}
	// Names are UTF-8, so this only cuts a rune that two names share in part.
	for !utf8.ValidString(common) {
		common = common[:len(common)-1]
	}
	return common
}
