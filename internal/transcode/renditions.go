package transcode

// The renditions a job leaves behind (spec sections 4.1 and 10.1), and what
// becomes of them: they are replaced, go stale, or are deleted with their item.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// maxSegment is the longest a segment may be said to be.
const maxSegment = 10 * time.Minute

// rendition is a row of renditions, as far as its state goes.
type rendition struct {
	profileID string
	stream    int32
	kind      fractalv1.TranscodeTask_Type
	location  string
	path      string
	size      int64
	// stale: its file or the encoding of its profile has changed since.
	stale bool
}

func renditionsOf(ctx context.Context, tx *sql.Tx, itemID string) ([]rendition, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.profile_id, r.stream_index, r.kind, r.storage_location_id, r.path, r.size_bytes,
		r.spec, r.source_size != i.file_size OR r.source_mtime != i.file_mtime
		FROM renditions r JOIN items i ON i.id = r.item_id WHERE r.item_id = ? ORDER BY r.profile_id, r.stream_index`, itemID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var (
		out   []rendition
		specs []string
	)
	for rows.Next() {
		var (
			r    rendition
			kind int32
			spec string
		)
		if err := rows.Scan(&r.profileID, &r.stream, &kind, &r.location, &r.path, &r.size, &spec, &r.stale); err != nil {
			return nil, err
		}
		r.kind = fractalv1.TranscodeTask_Type(kind)
		out, specs = append(out, r), append(specs, spec)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for i := range out {
		if out[i].stale {
			continue
		}
		profile, _, err := scanProfile(tx.QueryRowContext(ctx,
			"SELECT "+profileColumns+" FROM transcode_profiles p WHERE p.id = ?", out[i].profileID))
		switch {
		case errors.Is(err, sql.ErrNoRows):
			continue // a deleted profile leaves what it made as it is
		case err != nil:
			return nil, err
		}
		made := &fractalv1.ProfileSpec{}
		if err := protoParse(specs[i], made); err != nil {
			return nil, err
		}
		out[i].stale = encodingChanged(made, profile)
	}
	return out, nil
}

// encodingChanged reports whether a profile would now make something else than
// it did from made. Where and how it is run does not count.
func encodingChanged(made *fractalv1.ProfileSpec, p *fractalv1.TranscodeProfile) bool {
	return made.Kind != p.Kind || !proto.Equal(made.Video, p.Video) || !proto.Equal(made.Audio, p.Audio) ||
		made.DynamicRangeHandling != p.DynamicRangeHandling ||
		made.Packaging.GetSingleFileSegments() != p.Packaging.GetSingleFileSegments() ||
		made.AudioTracks.GetMaxChannels() != p.AudioTracks.GetMaxChannels()
}

// refreshPlayback keeps PlaybackInfo.state of an item. With nothing made it is
// TRANSCODING while a worker has one of its renditions. With something made it
// is STALE if any of that is, PARTIAL while a rung or track is still to come,
// or there is no video or no audio to play, and otherwise READY.
func refreshPlayback(ctx context.Context, tx *sql.Tx, itemID string, c *changes) error {
	have, err := renditionsOf(ctx, tx, itemID)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.state, t.profile_id, t.stream_index FROM transcode_tasks t
		JOIN transcode_jobs j ON j.id = t.job_id WHERE j.item_id = ? AND t.type IN (1, 3) AND t.state IN (1, 2, 3)`, itemID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	busy, coming := false, false
	for rows.Next() {
		var (
			taskState, stream int32
			profile           string
		)
		if err := rows.Scan(&taskState, &profile, &stream); err != nil {
			return err
		}
		busy = busy || taskState != int32(fractalv1.TranscodeTask_QUEUED)
		coming = coming || !slices.ContainsFunc(have, func(r rendition) bool { return r.profileID == profile && r.stream == stream })
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}

	state := fractalv1.PlaybackInfo_NOT_TRANSCODED
	switch {
	case len(have) == 0:
		if busy {
			state = fractalv1.PlaybackInfo_TRANSCODING
		}
	case slices.ContainsFunc(have, func(r rendition) bool { return r.stale }):
		state = fractalv1.PlaybackInfo_STALE
	default:
		var audio int
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(json_array_length(source, '$.audio'), 0) FROM items WHERE id = ?", itemID).
			Scan(&audio); err != nil {
			return err
		}
		has := func(kind fractalv1.TranscodeTask_Type) bool {
			return slices.ContainsFunc(have, func(r rendition) bool { return r.kind == kind })
		}
		state = fractalv1.PlaybackInfo_READY
		if coming || !has(fractalv1.TranscodeTask_RENDITION) || audio > 0 && !has(fractalv1.TranscodeTask_AUDIO_RENDITION) {
			state = fractalv1.PlaybackInfo_PARTIAL
		}
	}
	res, err := tx.ExecContext(ctx, "UPDATE items SET playback_state = ? WHERE id = ? AND playback_state != ?",
		int32(state), itemID, int32(state))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		c.item(itemID)
	}
	return nil
}

func (c *changes) item(id string) {
	if !slices.Contains(c.items, id) {
		c.items = append(c.items, id)
	}
}

// outputDir is a directory of output below a storage location.
type outputDir struct{ location, path string }

// removeOutput deletes directories of output, and the item's directory once it
// is empty. A location that is not there keeps its files.
func (j *Jobs) removeOutput(ctx context.Context, dirs []outputDir) {
	ctx = context.WithoutCancel(ctx)
	for _, d := range dirs {
		root, err := j.locations.Dir(ctx, d.location)
		clean := path.Clean(d.path)
		if err == nil && (clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean)) {
			err = errors.New("not a directory of output")
		}
		if err == nil {
			target := filepath.Join(root, filepath.FromSlash(clean))
			err = os.RemoveAll(target)
			if parent := filepath.Dir(target); parent != filepath.Clean(root) {
				_ = os.Remove(parent) // only if it is empty
			}
		}
		if err != nil {
			j.log.Warn("output left behind", "storage_location", d.location, "path", d.path, "error", err)
		}
	}
}

// storeRendition records what the rendition task of a lease produced, whose
// files are in place. It returns what is to be reported of it and the directory
// of a copy it replaces elsewhere.
func (w *Workers) storeRendition(ctx context.Context, tx *sql.Tx, h held, leaseID string, req *fractalv1.CompleteLeaseRequest,
) (proto.Message, []outputDir, error) {
	var (
		itemID, profileID, spec, dir, finalized, location, source string
		kind, stream, files                                       int32
		size, sourceSize, sourceMtime                             int64
	)
	if err := tx.QueryRowContext(ctx, `SELECT j.item_id, t.profile_id, t.spec, t.output_path, t.finalized_lease, j.storage_location_id,
		i.source, t.type, t.stream_index, t.output_files, t.output_bytes, i.file_size, i.file_mtime
		FROM `+needTables+" WHERE t.id = ?", h.id).Scan(&itemID, &profileID, &spec, &dir, &finalized, &location, &source, &kind, &stream,
		&files, &size, &sourceSize, &sourceMtime); err != nil {
		return nil, nil, err
	}
	if finalized != leaseID {
		return nil, nil, apierr.FailedPrecondition("the output of the task has not been finalized")
	}
	task := &fractalv1.TranscodeTask{}
	if err := protoParse(spec, task); err != nil {
		return nil, nil, err
	}
	single := task.ProfileSpec.GetPackaging().GetSingleFileSegments()
	durations := make([]int64, len(req.SegmentDurations))
	var total time.Duration
	for i, d := range req.SegmentDurations {
		v := d.AsDuration()
		if v <= 0 || v > maxSegment {
			return nil, nil, apierr.InvalidField("segmentDurations", "must each be more than 0 and at most %s", maxSegment)
		}
		durations[i], total = v.Microseconds(), total+v
	}
	// Each file but init.mp4 is a segment.
	if len(durations) == 0 || !single && len(durations) != int(files)-1 {
		return nil, nil, apierr.InvalidField("segmentDurations", "must list the duration of every segment")
	}
	bitrate := int64(float64(size) * 8 / total.Seconds())
	now := w.now()

	var info proto.Message
	switch kind := fractalv1.TranscodeTask_Type(kind); kind {
	case fractalv1.TranscodeTask_RENDITION:
		out := proto.CloneOf(req.GetRenditionOutput())
		if out.Width <= 0 || out.Width > 16384 || out.Height <= 0 || out.Height > 16384 {
			return nil, nil, apierr.InvalidField("renditionOutput", "needs the width and height of the picture")
		}
		if out.DynamicRange == fractalv1.VideoStream_DYNAMIC_RANGE_UNSPECIFIED {
			out.DynamicRange = fractalv1.VideoStream_SDR
		}
		out.ProfileId, out.StorageLocationId, out.ProducedByWorkerId = profileID, location, h.worker
		out.SizeBytes, out.BitrateBps, out.CreateTime = size, bitrate, stamp(now.UnixMicro())
		info = out
	default:
		out := proto.CloneOf(req.GetAudioRenditionOutput())
		if out.Channels <= 0 || out.Channels > 64 {
			return nil, nil, apierr.InvalidField("audioRenditionOutput.channels", "is required")
		}
		media := &fractalv1.MediaSource{}
		if err := protoParse(source, media); err != nil {
			return nil, nil, err
		}
		describeAudio(out, media.Audio, stream)
		out.ProfileId, out.StorageLocationId, out.ProducedByWorkerId = profileID, location, h.worker
		out.SizeBytes, out.BitrateBps, out.CreateTime = size, bitrate, stamp(now.UnixMicro())
		info = out
	}

	var (
		oldLocation, oldPath string
		revision             int64
	)
	err := tx.QueryRowContext(ctx, `SELECT storage_location_id, path, revision FROM renditions
		WHERE item_id = ? AND profile_id = ? AND stream_index = ?`, itemID, profileID, stream).Scan(&oldLocation, &oldPath, &revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, err
	}
	var replaced []outputDir
	if oldLocation != "" && oldLocation != location {
		replaced = []outputDir{{oldLocation, oldPath}}
	}
	// The clock, so that it goes up even after a rendition was deleted: a
	// browser may still hold the old files under their address.
	revision = max(revision+1, now.Unix())
	encoded, err := protojson.Marshal(info)
	if err != nil {
		return nil, nil, err
	}
	segments, err := json.Marshal(durations)
	if err != nil {
		return nil, nil, err
	}
	profileSpec, err := protojson.Marshal(task.ProfileSpec)
	if err != nil {
		return nil, nil, err
	}
	_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO renditions (item_id, profile_id, stream_index, kind, storage_location_id,
		path, revision, size_bytes, info, segment_durations, spec, source_size, source_mtime, create_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		itemID, profileID, stream, kind, location, dir, revision, size, string(encoded), string(segments), string(profileSpec),
		sourceSize, sourceMtime, now.UnixMicro())
	return info, replaced, err
}

// describeAudio says of an audio rendition what its source stream says.
func describeAudio(out *fractalv1.AudioRendition, streams []*fractalv1.AudioStream, index int32) {
	out.SourceStreamIndex = index
	anyDefault := slices.ContainsFunc(streams, func(s *fractalv1.AudioStream) bool { return s.IsDefault })
	for i, s := range streams {
		if s.StreamIndex != index {
			continue
		}
		out.LanguageCode, out.IsOriginal = s.LanguageCode, s.IsDefault
		out.IsDefault = s.IsDefault || !anyDefault && i == 0
		out.IsDownmix = out.Channels < s.Channels
		out.DisplayLabel = audioLabel(s, out.Channels)
	}
}

// audioLabel names a track: its language, its layout if it is not stereo, and
// what its title says it is.
func audioLabel(s *fractalv1.AudioStream, channels int32) string {
	label := ""
	if tag, err := language.Parse(s.LanguageCode); err == nil && s.LanguageCode != "" {
		label = display.English.Tags().Name(tag)
	}
	if label == "" {
		label = "Audio"
		if s.Title != "" {
			label = s.Title
		}
	}
	switch channels {
	case 1:
		label += " Mono"
	case 6:
		label += " 5.1"
	case 8:
		label += " 7.1"
	}
	switch title := strings.ToLower(s.Title); {
	case strings.Contains(title, "commentary"):
		label += " (Commentary)"
	case strings.Contains(title, "descri"):
		label += " (Audio Description)"
	}
	return label
}

// DeleteRenditions deletes the renditions of an item, those of profileIDs or,
// with none, all of them. check, run in the transaction, is NOT_FOUND unless
// the path to the item holds.
func (j *Jobs) DeleteRenditions(ctx context.Context, v catalog.Viewer, itemID string, check func(*sql.Tx) error, profileIDs []string,
) (*fractalv1.DeleteRenditionsResponse, error) {
	var (
		out  *fractalv1.DeleteRenditionsResponse
		dirs []outputDir
	)
	err := j.write(ctx, func(tx *sql.Tx, c *changes) error {
		out, dirs = &fractalv1.DeleteRenditionsResponse{}, nil
		if err := check(tx); err != nil {
			return err
		}
		have, err := renditionsOf(ctx, tx, itemID)
		if err != nil {
			return err
		}
		for _, r := range have {
			if len(profileIDs) > 0 && !slices.Contains(profileIDs, r.profileID) {
				continue
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM renditions WHERE item_id = ? AND profile_id = ? AND stream_index = ?",
				itemID, r.profileID, r.stream); err != nil {
				return err
			}
			out.DeletedCount++
			out.FreedBytes += r.size
			dirs = append(dirs, outputDir{r.location, r.path})
		}
		if len(dirs) == 0 {
			return nil
		}
		c.item(itemID)
		return refreshPlayback(ctx, tx, itemID, c)
	})
	if err != nil {
		return nil, err
	}
	j.removeOutput(ctx, dirs)
	return out, nil
}

// dropRenditions deletes the records of the renditions of items and returns the
// directories to remove.
func dropRenditions(ctx context.Context, tx *sql.Tx, itemIDs []string, c *changes) ([]outputDir, error) {
	var dirs []outputDir
	for _, id := range itemIDs {
		have, err := renditionsOf(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		if len(have) == 0 {
			continue
		}
		for _, r := range have {
			dirs = append(dirs, outputDir{r.location, r.path})
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM renditions WHERE item_id = ?", id); err != nil {
			return nil, err
		}
		c.item(id)
	}
	return dirs, nil
}

// ItemsDeleting is a catalog.ItemsFunc: the jobs and renditions of an item go
// with it.
func (j *Jobs) ItemsDeleting(ctx context.Context, tx *sql.Tx, itemIDs []string) (func(context.Context), error) {
	ids, err := jsonOf(itemIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, library_id FROM transcode_jobs WHERE item_id IN (SELECT value FROM json_each(?))", ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	c := &changes{}
	for rows.Next() {
		var d deletedJob
		if err := rows.Scan(&d.id, &d.libraryID); err != nil {
			return nil, err
		}
		c.deleted = append(c.deleted, d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	dirs, err := dropRenditions(ctx, tx, itemIDs, c)
	if err != nil {
		return nil, err
	}
	sheets, err := dropTrickplay(ctx, tx, itemIDs)
	if err != nil {
		return nil, err
	}
	dirs = append(dirs, sheets...)
	for _, id := range itemIDs {
		text, err := dropTranscript(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		dirs = append(dirs, text...)
	}
	c.items = nil // the items are going: nothing to announce about them
	return func(ctx context.Context) {
		j.publish(ctx, c)
		j.removeOutput(ctx, dirs)
	}, nil
}

// ItemsMissing is a catalog.ItemsFunc: with deleteRenditionsOnSourceRemoval
// on, the renditions and trickplay of a file that has gone go too.
func (j *Jobs) ItemsMissing(ctx context.Context, tx *sql.Tx, itemIDs []string) (func(context.Context), error) {
	if !j.settings.Current().GetTranscoding().GetDeleteRenditionsOnSourceRemoval() {
		return nil, nil
	}
	c := &changes{}
	dirs, err := dropRenditions(ctx, tx, itemIDs, c)
	if err != nil {
		return nil, err
	}
	sheets, err := dropTrickplay(ctx, tx, itemIDs)
	if err != nil {
		return nil, err
	}
	dirs = append(dirs, sheets...)
	for _, id := range itemIDs {
		if err := refreshPlayback(ctx, tx, id, c); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) {
		j.publish(ctx, c)
		j.removeOutput(ctx, dirs)
	}, nil
}

// ItemsFileChanged is a catalog.ItemsFunc: renditions of another file than the
// one there now are stale.
func (j *Jobs) ItemsFileChanged(ctx context.Context, tx *sql.Tx, itemIDs []string) (func(context.Context), error) {
	c := &changes{}
	for _, id := range itemIDs {
		if err := refreshPlayback(ctx, tx, id, c); err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) { j.publish(ctx, c) }, nil
}

// ProfileChanged is a ProfileChangedFunc: what a profile made is stale once it
// encodes differently.
func (j *Jobs) ProfileChanged(ctx context.Context, tx *sql.Tx, profileID string) (func(context.Context), error) {
	ids, err := column[string](ctx, tx, "SELECT DISTINCT item_id FROM renditions WHERE profile_id = ?", profileID)
	if err != nil {
		return nil, err
	}
	return j.ItemsFileChanged(ctx, tx, ids)
}
