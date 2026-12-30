package catalog

// Walking the directories of a library. Every directory is read in a bounded
// call, as a dead mount blocks for ever, and a symbolic link is followed only
// where it stays within the browse roots.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ringmaster217/fractal/internal/fsaccess"
)

const (
	readDirTimeout = time.Minute
	maxDepth       = 24
)

var mediaExtensions = []string{
	".avi", ".flv", ".m2ts", ".m4v", ".mkv", ".mov", ".mp4", ".mpeg", ".mpg", ".mts", ".ogv", ".ts", ".webm", ".wmv",
}

func isMedia(name string) bool {
	return slices.Contains(mediaExtensions, strings.ToLower(filepath.Ext(name)))
}

// mediaFile is a file the walk found.
type mediaFile struct {
	path  string // absolute
	rel   string // relative to its library directory, with "/"
	root  string // that directory
	size  int64
	mtime int64 // Unix microseconds
}

// ignore says which names the scanner passes over.
type ignore struct {
	names, paths []*regexp.Regexp
}

// compileIgnore reads ScanSettings.ignored_patterns. "*" and "?" match within
// a name and "**" across names, in either case. A pattern with a "/" is
// matched against the path below the library directory, any other against
// each name.
func compileIgnore(patterns []string) ignore {
	var out ignore
	for _, p := range patterns {
		p = strings.Trim(p, "/")
		if p == "" {
			continue
		}
		var b strings.Builder
		b.WriteString("(?i)^")
		for i := 0; i < len(p); i++ {
			switch {
			case strings.HasPrefix(p[i:], "**/"):
				b.WriteString("(?:.*/)?")
				i += 2
			case strings.HasPrefix(p[i:], "**"):
				b.WriteString(".*")
				i++
			case p[i] == '*':
				b.WriteString("[^/]*")
			case p[i] == '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(p[i : i+1]))
			}
		}
		b.WriteString("$")
		re, err := regexp.Compile(b.String())
		if err != nil {
			continue // a pattern that is not UTF-8
		}
		if strings.Contains(p, "/") {
			out.paths = append(out.paths, re)
		} else {
			out.names = append(out.names, re)
		}
	}
	return out
}

func (i ignore) match(rel string) bool {
	name := path.Base(rel)
	if strings.HasPrefix(name, ".") {
		return true
	}
	for _, re := range i.names {
		if re.MatchString(name) {
			return true
		}
	}
	for _, re := range i.paths {
		if re.MatchString(rel) {
			return true
		}
	}
	return false
}

type dirEntry struct {
	name  string
	mode  fs.FileMode
	size  int64
	mtime time.Time
}

func (s *Service) readDir(ctx context.Context, dir string) ([]dirEntry, error) {
	return fsaccess.Do(ctx, s.fs.Background(), "scan\x00"+dir, dir, readDirTimeout, func(context.Context) ([]dirEntry, error) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		out := make([]dirEntry, 0, len(entries))
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				continue // gone since it was listed
			}
			out = append(out, dirEntry{e.Name(), info.Mode(), info.Size(), info.ModTime()})
		}
		return out, nil
	})
}

// follow resolves a symbolic link, within the browse roots, and says what it
// points to.
func (s *Service) follow(ctx context.Context, link string) (string, dirEntry, error) {
	target, err := s.fs.Canonical(ctx, "path", link)
	if err != nil {
		return "", dirEntry{}, err
	}
	e, err := fsaccess.Do(ctx, s.fs.Background(), "scanStat\x00"+target, target, readDirTimeout, func(context.Context) (dirEntry, error) {
		info, err := os.Stat(target)
		if err != nil {
			return dirEntry{}, err
		}
		return dirEntry{info.Name(), info.Mode(), info.Size(), info.ModTime()}, nil
	})
	return target, e, err
}

type walkResult struct {
	files []mediaFile
	// sidecars are the other files with one of the extensions asked for.
	sidecars []ScannedFile
	// unreadable are the directories below the root that could not be read:
	// what is under them is not known to be gone.
	unreadable []string
}

// walk lists the media files under a library directory, whose canonical path
// is real, and the files that have one of the extensions in beside. It fails
// only when the directory itself cannot be read.
func (s *Service) walk(ctx context.Context, root, real string, skip ignore, beside []string) (walkResult, error) {
	var out walkResult
	seen := map[string]bool{}
	var visit func(dir, real, rel string, depth int) error
	visit = func(dir, real, rel string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if seen[real] || depth > maxDepth {
			return nil
		}
		seen[real] = true
		entries, err := s.readDir(ctx, dir)
		if err != nil {
			if ctx.Err() != nil || depth == 0 {
				return err
			}
			s.log.Warn("scanning: a directory cannot be read", "path", dir, "error", err)
			out.unreadable = append(out.unreadable, dir)
			return nil
		}
		for _, e := range entries {
			full := filepath.Join(dir, e.name)
			childRel := path.Join(rel, e.name)
			if skip.match(childRel) {
				continue
			}
			childReal := filepath.Join(real, e.name)
			if e.mode&fs.ModeSymlink != 0 {
				target, followed, err := s.follow(ctx, full)
				if err != nil {
					// A link to nothing is a file that is gone. Any other may
					// only be unreachable for now.
					if !errors.Is(err, fs.ErrNotExist) {
						s.log.Debug("scanning: a link is passed over", "path", full, "error", err)
						out.unreadable = append(out.unreadable, full)
					}
					continue
				}
				childReal = target
				e.mode, e.size, e.mtime = followed.mode, followed.size, followed.mtime
			}
			switch {
			case e.mode.IsDir():
				if err := visit(full, childReal, childRel, depth+1); err != nil {
					return err
				}
			case e.mode.IsRegular() && isMedia(e.name) && e.size > 0:
				out.files = append(out.files, mediaFile{
					path: full, rel: childRel, root: root, size: e.size, mtime: e.mtime.UnixMicro(),
				})
			case e.mode.IsRegular() && slices.ContainsFunc(beside, func(ext string) bool {
				return strings.EqualFold(ext, filepath.Ext(e.name))
			}):
				out.sidecars = append(out.sidecars, ScannedFile{Path: full, Size: e.size, Mtime: e.mtime.UnixMicro()})
			}
		}
		return nil
	}
	if err := visit(root, real, "", 0); err != nil {
		return walkResult{}, err
	}
	return out, nil
}
