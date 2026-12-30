package subtitles

// Tracks made from what is in a video file and what is beside it: by a scan,
// and by :extractEmbeddedSubtitles.
//
// A stream or sidecar file has at most one track. It is made again, keeping
// the track's ID, timing and flags, when its file has changed. A track whose
// sidecar file or stream has gone stays. One that was deleted, or could not be
// read, is not tried again until its file changes.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/store"
)

// extractTimeout bounds one run of ffmpeg, which reads the whole file.
const extractTimeout = 30 * time.Minute

// video is an item with its file and the subtitle streams in it.
type video struct {
	id, path    string
	movie       bool
	size, mtime int64
	streams     []*fractalv1.SubtitleStream
}

// sourceKey is what a track was made from.
type sourceKey struct {
	item   string
	origin int32
	stream int32
	path   string
}

type fileVersion struct{ size, mtime int64 }

// ingested is what there is already of a set of items.
type ingested struct {
	tracks    map[sourceKey]*track
	dismissed map[sourceKey]fileVersion
}

// existing reads the tracks and dismissals of the items that where selects.
func (s *Service) existing(ctx context.Context, where string, arg any) (ingested, error) {
	out := ingested{tracks: map[sourceKey]*track{}, dismissed: map[sourceKey]fileVersion{}}
	rows, err := s.db.Reader().QueryContext(ctx, "SELECT "+columns+" FROM "+tables+" WHERE "+where, arg)
	if err != nil {
		return out, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return out, err
		}
		if t.origin == int32(fractalv1.SubtitleTrack_EMBEDDED) || t.origin == int32(fractalv1.SubtitleTrack_SIDECAR) {
			out.tracks[sourceKey{t.itemID, t.origin, t.streamIndex, t.sourcePath}] = t
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	gone, err := s.db.Reader().QueryContext(ctx, `SELECT s.item_id, s.origin, s.source_stream_index, s.source_file_path,
		s.source_size, s.source_mtime FROM dismissed_subtitles s JOIN items i ON i.id = s.item_id WHERE `+where, arg)
	if err != nil {
		return out, err
	}
	defer func() { _ = gone.Close() }()
	for gone.Next() {
		var k sourceKey
		var v fileVersion
		if err := gone.Scan(&k.item, &k.origin, &k.stream, &k.path, &v.size, &v.mtime); err != nil {
			return out, err
		}
		out.dismissed[k] = v
	}
	return out, gone.Err()
}

func (s *Service) videos(ctx context.Context, where string, arg any) ([]video, error) {
	rows, err := s.db.Reader().QueryContext(ctx,
		"SELECT i.id, i.kind = 1, i.file_path, i.file_size, i.file_mtime, i.source FROM items i WHERE i.missing_since IS NULL AND "+where+
			" ORDER BY i.file_path", arg)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []video
	for rows.Next() {
		var v video
		var source string
		if err := rows.Scan(&v.id, &v.movie, &v.path, &v.size, &v.mtime, &source); err != nil {
			return nil, err
		}
		m := &fractalv1.MediaSource{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(source), m); err != nil {
			return nil, err
		}
		v.streams = m.Subtitles
		out = append(out, v)
	}
	return out, rows.Err()
}

func text(s *fractalv1.SubtitleStream) bool {
	return s.ExtractionState == fractalv1.SubtitleStream_EXTRACTABLE
}

func streamLanguage(s *fractalv1.SubtitleStream) string {
	if s.LanguageCode == "" {
		return undetermined
	}
	return s.LanguageCode
}

// wanted reports whether a scan is to extract a stream of the language:
// preferred lists the languages, and none means all.
func wanted(preferred []string, lang string) bool {
	if len(preferred) == 0 || lang == undetermined {
		return true
	}
	base, _, _ := strings.Cut(lang, "-")
	return slices.ContainsFunc(preferred, func(p string) bool {
		if code := media.Language(p); code != "" {
			p = code
		}
		// "pt" takes "pt-BR", but "pt-BR" takes only itself.
		return strings.EqualFold(p, lang) || strings.EqualFold(p, base)
	})
}

// Scanned is a catalog.ScannedFunc: it imports the sidecar files and extracts
// the embedded streams of a library's items, as the settings say.
func (s *Service) Scanned(ctx context.Context, scan catalog.Scanned) error {
	o := s.o.Settings.Current().GetSubtitles()
	if !o.GetImportSidecarFiles() && !o.GetExtractEmbeddedOnScan() {
		return nil
	}
	videos, err := s.videos(ctx, "i.library_id = ?", scan.LibraryID)
	if err != nil {
		return err
	}
	have, err := s.existing(ctx, "i.library_id = ?", scan.LibraryID)
	if err != nil {
		return err
	}
	changed := map[string]bool{}
	read := map[string][]string{} // the tracks of each item whose cues are new
	defer func() {
		ids := make([]string, 0, len(changed))
		for id := range changed {
			ids = append(ids, id)
		}
		if len(ids) > 0 {
			s.o.Changed(context.WithoutCancel(ctx), ids)
		}
		for itemID, tracks := range read {
			if ctx.Err() == nil {
				s.imported(ctx, itemID, tracks)
			}
		}
	}()
	if o.GetImportSidecarFiles() {
		if err := s.sidecars(ctx, scan, videos, have, changed, read); err != nil {
			return err
		}
	}
	if !o.GetExtractEmbeddedOnScan() {
		return nil
	}
	// What there is to do is found first, to say how far along it is.
	type extraction struct {
		video   video
		streams []*fractalv1.SubtitleStream
	}
	var work []extraction
	for _, v := range videos {
		var streams []*fractalv1.SubtitleStream
		for _, stream := range v.streams {
			if !text(stream) || !wanted(o.GetPreferredLanguageCodes(), streamLanguage(stream)) {
				continue
			}
			key := sourceKey{item: v.id, origin: int32(fractalv1.SubtitleTrack_EMBEDDED), stream: stream.StreamIndex}
			t := have.tracks[key]
			switch gone, dismissed := have.dismissed[key]; {
			case t != nil && (fileVersion{t.sourceSize, t.sourceMtime}) == fileVersion{v.size, v.mtime}:
			case t == nil && dismissed && gone == fileVersion{v.size, v.mtime}:
			default:
				streams = append(streams, stream)
			}
		}
		if len(streams) > 0 {
			work = append(work, extraction{v, streams})
		}
	}
	for i, w := range work {
		v := w.video
		scan.Extracting(i, len(work))
		made, err := s.extract(ctx, v, w.streams, have)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.o.Log.Warn("extracting subtitles", "path", v.path, "error", err)
			continue
		}
		if len(made) > 0 {
			changed[v.id] = true
			read[v.id] = append(read[v.id], made...)
			scan.Count(0, len(made))
		}
	}
	if len(work) > 0 {
		scan.Extracting(len(work), len(work))
	}
	return nil
}

// sidecars imports the files beside the videos of a library.
func (s *Service) sidecars(ctx context.Context, scan catalog.Scanned, videos []video, have ingested, changed map[string]bool,
	read map[string][]string,
) error {
	byDir := map[string][]video{}
	for _, v := range videos {
		dir := filepath.Dir(v.path)
		byDir[dir] = append(byDir[dir], v)
	}
	present := map[string]bool{}
	for _, f := range scan.Sidecars {
		present[f.Path] = true
	}
	for _, f := range scan.Sidecars {
		if err := ctx.Err(); err != nil {
			return err
		}
		var (
			of    video
			named sidecarName
			most  int
		)
		for _, v := range byDir[filepath.Dir(f.Path)] {
			if n, length, ok := matchSidecar(filepath.Base(v.path), filepath.Base(f.Path)); ok && length > most {
				of, named, most = v, n, length
			}
		}
		if most == 0 {
			continue
		}
		key := sourceKey{item: of.id, origin: int32(fractalv1.SubtitleTrack_SIDECAR), path: f.Path}
		version := fileVersion{f.Size, f.Mtime}
		t := have.tracks[key]
		if t != nil && (fileVersion{t.sourceSize, t.sourceMtime}) == version {
			continue
		}
		if gone, ok := have.dismissed[key]; ok && t == nil && gone == version {
			continue
		}
		if t == nil {
			// A renamed file, or one that followed its renamed video, keeps its
			// track.
			if moved := renamed(have, key, version, present); moved != nil {
				err := s.db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE subtitle_tracks SET source_file_path = ?, revision = revision + 1 WHERE id = ?",
						f.Path, moved.id)
					return err
				})
				if err != nil {
					return err
				}
				changed[of.id] = true
				continue
			}
		}
		data, parsed, err := s.readSidecar(ctx, f, named.language)
		if err != nil {
			s.o.Log.Warn("importing a subtitle file", "path", f.Path, "error", err)
			// One that was imported before keeps what it last held.
			if t == nil {
				gone := &track{
					itemID: of.id, origin: key.origin, sourcePath: f.Path, sourceSize: f.Size, sourceMtime: f.Mtime,
				}
				if err := s.db.Write(ctx, func(tx *sql.Tx) error { return dismiss(ctx, tx, gone) }); err != nil {
					return ignoreGone(err)
				}
			}
			continue
		}
		if t != nil {
			t.sourceSize, t.sourceMtime = f.Size, f.Mtime
			if err := s.replace(ctx, t, parsed, data); err != nil {
				return err
			}
		} else {
			t = &track{
				itemID: of.id, language: named.language, origin: key.origin, sourcePath: f.Path,
				sourceSize: f.Size, sourceMtime: f.Mtime, forced: named.forced, hearing: named.hearingImpaired,
				// The first of its language to say so.
				preset: named.preset && !hasDefault(have, of.id, named.language),
			}
			if err := s.add(ctx, t, parsed, data, nil); err != nil {
				return ignoreGone(err)
			}
			scan.Count(1, 0)
		}
		have.tracks[key] = t
		changed[of.id] = true
		read[of.id] = append(read[of.id], t.id)
	}
	return nil
}

// ignoreGone passes over an item that was deleted while it was worked on.
func ignoreGone(err error) error {
	var e *apierr.Error
	if store.IsForeignKeyViolation(err) || (errors.As(err, &e) && e.Code == apierr.NotFound("").Code) {
		return nil
	}
	return err
}

func hasDefault(have ingested, itemID, lang string) bool {
	for _, t := range have.tracks {
		if t.itemID == itemID && t.language == lang && t.preset {
			return true
		}
	}
	return false
}

// renamed is the sidecar track of an item whose file has gone and was the
// same as this one.
func renamed(have ingested, key sourceKey, version fileVersion, present map[string]bool) *track {
	for k, t := range have.tracks {
		if k.item == key.item && k.origin == key.origin && !present[k.path] && (fileVersion{t.sourceSize, t.sourceMtime}) == version {
			delete(have.tracks, k)
			return t
		}
	}
	return nil
}

// diskTimeout bounds reading a subtitle file: a dead drive never answers.
const diskTimeout = time.Minute

func (s *Service) readSidecar(ctx context.Context, f catalog.ScannedFile, lang string) ([]byte, *File, error) {
	if f.Size > MaxFile {
		return nil, nil, errors.New("the file is too large to be subtitles")
	}
	data, err := fsaccess.Do(ctx, s.o.FS.Background(), "subtitle\x00"+f.Path, f.Path, diskTimeout,
		func(context.Context) ([]byte, error) {
			file, err := os.Open(f.Path)
			if err != nil {
				return nil, err
			}
			defer func() { _ = file.Close() }()
			return io.ReadAll(io.LimitReader(file, MaxFile+1))
		})
	if err != nil {
		return nil, nil, err
	}
	if len(data) > MaxFile {
		return nil, nil, errors.New("the file is too large to be subtitles")
	}
	parsed, err := Parse(data, lang)
	return data, parsed, err
}

// replace puts new contents in a track.
func (s *Service) replace(ctx context.Context, t *track, f *File, data []byte) error {
	t.measure(f, len(data))
	if err := s.write(t.id, data); err != nil {
		return err
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE subtitle_tracks SET format = ?, source_size = ?, source_mtime = ?, cue_count = ?,
				size_bytes = ?, character_encoding = ?, first_cue_us = ?, last_cue_us = ?, revision = revision + 1, update_time = ?
			WHERE id = ?`,
			t.format, t.sourceSize, t.sourceMtime, t.cues, t.size, t.encoding, t.firstCue, t.lastCue, s.o.Now().UnixMicro(), t.id)
		return err
	})
}

// codecs are how ffmpeg is to write each kind of stream out: the codec and the
// muxer. Anything else is written as SRT.
var codecs = map[string]string{"ass": "ass", "ssa": "ass", "webvtt": "webvtt"}

// run runs ffmpeg once over a video, writing each stream to its file.
func (s *Service) run(ctx context.Context, path string, streams []*fractalv1.SubtitleStream, files []string) error {
	ctx, cancel := context.WithTimeout(ctx, extractTimeout)
	defer cancel()
	args := []string{"-nostdin", "-v", "error", "-y", "-i", media.FileArg(path)}
	for i, stream := range streams {
		format := codecs[stream.Codec]
		if format == "" {
			format = "srt"
		}
		args = append(args, "-map", "0:"+strconv.Itoa(int(stream.StreamIndex)), "-c:s", format, "-f", format,
			"-fs", strconv.Itoa(MaxFile), media.FileArg(files[i]))
	}
	cmd := exec.CommandContext(ctx, s.o.FFmpeg, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		return fmt.Errorf("ffmpeg: %w: %s", err, line)
	}
	return nil
}

// extract makes or remakes the tracks of embedded streams of a video, and
// returns their IDs. A stream that cannot be read is dismissed.
func (s *Service) extract(ctx context.Context, v video, streams []*fractalv1.SubtitleStream, have ingested) ([]string, error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(s.dir, ".extract-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	files := make([]string, len(streams))
	for i := range streams {
		files[i] = filepath.Join(dir, strconv.Itoa(i))
	}
	if err := s.run(ctx, v.path, streams, files); err != nil {
		if ctx.Err() != nil || errors.Is(err, exec.ErrNotFound) {
			return nil, err
		}
		_, serr := fsaccess.Do(ctx, s.o.FS.Background(), "subtitleStat\x00"+v.path, v.path, diskTimeout,
			func(context.Context) (os.FileInfo, error) { return os.Stat(v.path) })
		if serr != nil {
			return nil, err // the file is not there to be read, which says nothing of its streams
		}
		// One bad stream fails the run: take them one at a time.
		for i := range streams {
			if err := s.run(ctx, v.path, streams[i:i+1], files[i:i+1]); err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				s.o.Log.Warn("extracting a subtitle stream", "path", v.path, "stream", streams[i].StreamIndex, "error", err)
				_ = os.Remove(files[i])
			}
		}
	}

	var made []string
	for i, stream := range streams {
		key := sourceKey{item: v.id, origin: int32(fractalv1.SubtitleTrack_EMBEDDED), stream: stream.StreamIndex}
		data, err := os.ReadFile(files[i])
		var parsed *File
		if err == nil {
			parsed, err = Parse(data, streamLanguage(stream))
		}
		t := have.tracks[key]
		if err != nil {
			s.o.Log.Warn("reading an extracted subtitle stream", "path", v.path, "stream", stream.StreamIndex, "error", err)
			if t == nil {
				gone := &track{itemID: v.id, origin: key.origin, streamIndex: key.stream, sourceSize: v.size, sourceMtime: v.mtime}
				if err := s.db.Write(ctx, func(tx *sql.Tx) error { return dismiss(ctx, tx, gone) }); err != nil {
					return made, ignoreGone(err)
				}
			}
			continue
		}
		if t != nil {
			t.sourceSize, t.sourceMtime = v.size, v.mtime
			if err := s.replace(ctx, t, parsed, data); err != nil {
				return made, err
			}
		} else {
			title, err := labelText("", stream.Title)
			if err != nil {
				title = ""
			}
			lang := streamLanguage(stream)
			t = &track{
				itemID: v.id, language: lang, label: title, origin: key.origin, streamIndex: key.stream,
				sourceSize: v.size, sourceMtime: v.mtime, forced: stream.IsForced, hearing: stream.IsHearingImpaired,
				preset: stream.IsDefault && !hasDefault(have, v.id, lang),
			}
			// Another extraction of the same stream may have got there first.
			absent := func(tx *sql.Tx) (bool, error) {
				var n int
				err := tx.QueryRowContext(ctx, `SELECT count(*) FROM subtitle_tracks
					WHERE item_id = ? AND origin = ? AND source_stream_index = ?`, v.id, key.origin, key.stream).Scan(&n)
				return n == 0, err
			}
			if err := s.add(ctx, t, parsed, data, absent); err != nil {
				return made, ignoreGone(err)
			}
			have.tracks[key] = t
		}
		made = append(made, t.id)
	}
	return made, nil
}

// ExtractEmbedded starts making tracks of the text streams of an item's file:
// those named, or all. Its response holds their tracks, including any there
// already were.
func (s *Service) ExtractEmbedded(ctx context.Context, owner string, v catalog.Viewer, item Item, indexes []int32) (
	*fractalv1.Operation, error,
) {
	if _, err := check(ctx, s.db.Reader(), v, item); err != nil {
		return nil, internal(err)
	}
	videos, err := s.videos(ctx, "i.id = ?", item.ID)
	if err != nil {
		return nil, internal(err)
	}
	if len(videos) == 0 {
		return nil, apierr.FailedPrecondition("the item's file is missing")
	}
	of := videos[0]
	for _, index := range indexes {
		if !slices.ContainsFunc(of.streams, func(s *fractalv1.SubtitleStream) bool { return s.StreamIndex == index }) {
			return nil, apierr.InvalidField("streamIndexes", "the file has no subtitle stream %d", index)
		}
	}
	// Image-based streams are passed over, not refused.
	var streams []*fractalv1.SubtitleStream
	for _, stream := range of.streams {
		if text(stream) && (len(indexes) == 0 || slices.Contains(indexes, stream.StreamIndex)) {
			streams = append(streams, stream)
		}
	}
	return operation.Start(ctx, s.o.Operations, owner, &fractalv1.ExtractEmbeddedSubtitlesMetadata{ItemId: item.ID},
		func(ctx context.Context, _ *operation.Op[*fractalv1.ExtractEmbeddedSubtitlesMetadata]) (
			*fractalv1.ExtractEmbeddedSubtitlesResponse, error,
		) {
			return s.runExtraction(ctx, of, streams)
		})
}

func (s *Service) runExtraction(ctx context.Context, of video, streams []*fractalv1.SubtitleStream) (
	*fractalv1.ExtractEmbeddedSubtitlesResponse, error,
) {
	have, err := s.existing(ctx, "i.id = ?", of.id)
	if err != nil {
		return nil, internal(err)
	}
	var missing []*fractalv1.SubtitleStream
	keys := make([]sourceKey, len(streams))
	for i, stream := range streams {
		keys[i] = sourceKey{item: of.id, origin: int32(fractalv1.SubtitleTrack_EMBEDDED), stream: stream.StreamIndex}
		if t := have.tracks[keys[i]]; t == nil || (fileVersion{t.sourceSize, t.sourceMtime}) != (fileVersion{of.size, of.mtime}) {
			missing = append(missing, stream)
		}
	}
	var made []string
	if len(missing) > 0 {
		// Asking for a stream undoes its dismissal.
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			for _, stream := range missing {
				_, err := tx.ExecContext(ctx, "DELETE FROM dismissed_subtitles WHERE item_id = ? AND origin = ? AND source_stream_index = ?",
					of.id, int32(fractalv1.SubtitleTrack_EMBEDDED), stream.StreamIndex)
				if err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, internal(err)
		}
		if made, err = s.extract(ctx, of, missing, have); err != nil {
			return nil, apierr.From(err)
		}
	}
	if len(made) > 0 {
		s.o.Changed(ctx, []string{of.id})
		s.imported(ctx, of.id, made)
	}
	if have, err = s.existing(ctx, "i.id = ?", of.id); err != nil {
		return nil, internal(err)
	}
	out := &fractalv1.ExtractEmbeddedSubtitlesResponse{}
	for _, key := range keys {
		if t := have.tracks[key]; t != nil {
			m, err := t.message()
			if err != nil {
				return nil, internal(err)
			}
			out.Subtitles = append(out.Subtitles, m)
		}
	}
	if len(out.Subtitles) == 0 && len(streams) > 0 {
		return nil, apierr.FailedPrecondition("none of the subtitle streams could be read")
	}
	return out, nil
}
