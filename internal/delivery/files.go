package delivery

// The files of renditions, never anything outside an item's directory.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Locations says where a storage location is, or why it cannot be used.
type Locations interface {
	Dir(ctx context.Context, id string) (string, error)
}

// rendition is what delivery needs of a row of renditions.
type rendition struct {
	profileID     string
	stream        int32
	video         bool
	location, dir string
	revision      int64
	created       int64
	info          string
	durations     []int64
	single        bool
}

// name is the directory of the rendition below that of its item.
func (r rendition) name() string { return path.Base(r.dir) }

type item struct {
	renditions []rendition
	titles     map[int32]string // of its audio streams
}

// renditions reads what there is of a movie, or of an episode.
func (s *Service) renditions(ctx context.Context, itemID string, movie bool) (item, error) {
	var out item
	kind := 2
	if movie {
		kind = 1
	}
	q := s.db.Reader()
	var source string
	err := q.QueryRowContext(ctx, "SELECT source FROM items WHERE id = ? AND kind = ? AND missing_since IS NULL", itemID, kind).
		Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return out, apierr.NotFound("item %q not found", itemID)
	}
	if err != nil {
		return out, apierr.Internal(err)
	}
	if out.titles, err = audioTitles(source); err != nil {
		return out, apierr.Internal(err)
	}
	rows, err := q.QueryContext(ctx, `SELECT profile_id, stream_index, kind, storage_location_id, path, revision, create_time,
		info, segment_durations, coalesce(json_extract(spec, '$.packaging.singleFileSegments'), 0)
		FROM renditions WHERE item_id = ? ORDER BY profile_id, stream_index`, itemID)
	if err != nil {
		return out, apierr.Internal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			r         rendition
			task      int32
			durations string
		)
		if err := rows.Scan(&r.profileID, &r.stream, &task, &r.location, &r.dir, &r.revision, &r.created, &r.info, &durations,
			&r.single); err != nil {
			return out, apierr.Internal(err)
		}
		r.video, r.dir = task == int32(fractalv1.TranscodeTask_RENDITION), path.Clean(r.dir)
		if err := json.Unmarshal([]byte(durations), &r.durations); err != nil {
			return out, apierr.Internal(err)
		}
		out.renditions = append(out.renditions, r)
	}
	if err := rows.Err(); err != nil {
		return out, apierr.Internal(err)
	}
	return out, nil
}

// File is an open file of a rendition. The caller closes it.
type File struct {
	*os.File
	Info        fs.FileInfo
	ContentType string
	Revision    int64
	// VideoProfileID is the rung it is of, "" for audio.
	VideoProfileID string
}

var mediaFile = regexp.MustCompile(`^(init\.mp4|media\.mp4|seg-[0-9]{5}\.m4s)$`)

func errForbidden() error {
	return apierr.PermissionDenied("the path leads out of the item")
}

// Open returns the file at a path below an item's dash/. A path that tries to
// lead elsewhere is PERMISSION_DENIED before the disk is touched; anything
// else that is not a file of a rendition is NOT_FOUND.
func (s *Service) Open(ctx context.Context, itemID string, movie bool, name string) (*File, error) {
	parts := strings.Split(name, "/")
	for i, p := range parts {
		switch {
		case p == "" && i > 0 && i == len(parts)-1:
			return nil, apierr.NotFound("directories are not listed")
		case p == "" || p == "." || p == ".." || strings.ContainsAny(p, "\\\x00"):
			return nil, errForbidden()
		}
	}
	if len(parts) != 2 || !mediaFile.MatchString(parts[1]) {
		return nil, apierr.NotFound("no such file")
	}
	found, err := s.renditions(ctx, itemID, movie)
	if err != nil {
		return nil, err
	}
	for _, r := range found.renditions {
		if r.name() != parts[0] {
			continue
		}
		f, err := s.openFile(ctx, r, parts[1])
		if err != nil {
			return nil, err
		}
		f.Revision, f.ContentType = r.revision, "video/mp4"
		if strings.HasSuffix(parts[1], ".m4s") {
			f.ContentType = "video/iso.segment"
		}
		if r.video {
			f.VideoProfileID = r.profileID
		}
		return f, nil
	}
	return nil, apierr.NotFound("no such file")
}

// openFile opens a file of a rendition or of trickplay, confined to the directory of its item: a
// symbolic link that leads out of it is PERMISSION_DENIED.
func (s *Service) openFile(ctx context.Context, r rendition, file string) (*File, error) {
	base, err := s.locations.Dir(ctx, r.location)
	if err != nil {
		return nil, err
	}
	// Never shared with another request: the caller closes it.
	key := "delivery\x00" + base + "\x00" + r.dir + "\x00" + file + "\x00" + store.NewID(store.PrefixOperation)
	out, err := fsaccess.Request(ctx, s.fs, key, func(context.Context) (*File, error) {
		root, err := os.OpenRoot(base)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		itemDir, err := root.OpenRoot(path.Dir(r.dir))
		if err != nil {
			return nil, fileError(err)
		}
		defer func() { _ = itemDir.Close() }()
		f, err := itemDir.Open(path.Join(r.name(), file))
		if err != nil {
			return nil, fileError(err)
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			return nil, apierr.NotFound("no such file")
		}
		return &File{File: f, Info: info}, nil
	})
	var e *apierr.Error
	if err != nil && errors.As(err, &e) && e.HTTPStatus() == http.StatusInternalServerError {
		s.log.Warn("reading output", "storage_location", r.location, "path", r.dir, "error", err)
	}
	return out, err
}

// fileError is what a confined open failing means.
func fileError(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return apierr.NotFound("no such file")
	// os.Root does not export the error.
	case strings.Contains(err.Error(), "escapes"):
		return errForbidden()
	}
	return err
}

// media is what the manifest needs out of the files of a rendition.
type media struct {
	codec    trackCodec
	init     byteRange
	segments []byteRange
}

// cacheLimit is the most renditions whose files are remembered.
const cacheLimit = 4096

// media reads, once for each revision, what a rendition's files say.
func (s *Service) media(ctx context.Context, r rendition) (*media, error) {
	key := r.location + "\x00" + r.dir + "\x00" + strconv.FormatInt(r.revision, 10)
	s.mu.Lock()
	m := s.cache[key]
	s.mu.Unlock()
	if m != nil {
		// Still there? A location may have gone since.
		if _, err := s.locations.Dir(ctx, r.location); err != nil {
			return nil, err
		}
		return m, nil
	}
	name := "init.mp4"
	if r.single {
		name = "media.mp4"
	}
	f, err := s.openFile(ctx, r, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	m, err = fsaccess.Request(ctx, s.fs, "deliveryRead\x00"+key+"\x00"+store.NewID(store.PrefixOperation),
		func(context.Context) (*media, error) {
			var (
				m   media
				err error
			)
			if m.codec, err = codecOf(f, f.Info.Size()); err != nil {
				return nil, err
			}
			if r.single {
				m.init, m.segments, err = ranges(f, f.Info.Size())
			}
			return &m, err
		})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) >= cacheLimit {
		clear(s.cache)
	}
	s.cache[key] = m
	return m, nil
}
