package transcode

// The transcripts of items (spec section 6.3): what a TRANSCRIPTION task leaves
// behind. There is at most one for an item, and a new one takes its place.

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	transcriptName = "transcript.json"
	// MaxTranscript is the largest transcript taken, or read.
	MaxTranscript = 64 << 20
)

// transcriptOutput is what a task's finalized files hold.
type transcriptOutput struct {
	summary *fractalv1.TranscriptSummary
	dir     string // below the location
}

// readTranscript reads the transcript of the transcription task a lease holds;
// nil for any other lease. What the file holds is counted from the file; said
// tells what it does not.
func (w *Workers) readTranscript(ctx context.Context, workerID, leaseID string, said *fractalv1.TranscriptSummary,
) (*transcriptOutput, error) {
	f, err := w.finalizedOf(ctx, workerID, leaseID, fractalv1.TranscodeTask_TRANSCRIPTION)
	if f == nil || err != nil {
		return nil, err
	}
	wrong := func(why string) error { return apierr.FailedPrecondition("the transcript cannot be taken: " + why) }
	file, err := os.Open(filepath.Join(f.dir, transcriptName)) //nolint:gosec // Below the storage location.
	if errors.Is(err, fs.ErrNotExist) {
		return nil, wrong("it is not there")
	}
	if err != nil {
		return nil, apierr.From(diskError(err))
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxTranscript+1))
	if err != nil {
		return nil, apierr.From(diskError(err))
	}
	if len(data) > MaxTranscript {
		return nil, wrong("it is too large")
	}
	content := &fractalv1.TranscriptContent{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, content); err != nil {
		return nil, wrong("it is not a transcript")
	}
	words, timed := 0, false
	var last time.Duration
	for _, s := range content.Segments {
		start, end := s.StartTime.AsDuration(), s.EndTime.AsDuration()
		if start < last || end < start {
			return nil, wrong("its segments are not in order")
		}
		last = start
		if len(s.Words) > 0 {
			timed = true
		}
		words += len(s.Words)
		if len(s.Words) == 0 {
			words += len(strings.Fields(s.Text))
		}
	}
	short := func(s string) string {
		if len(s) > 100 || !utf8.ValidString(s) {
			return ""
		}
		return s
	}
	confidence := said.GetLanguageConfidence()
	if !(confidence >= 0 && confidence <= 1) {
		confidence = 0
	}
	return &transcriptOutput{dir: f.path, summary: &fractalv1.TranscriptSummary{
		LanguageCode: short(content.LanguageCode), LanguageConfidence: confidence, Model: short(said.GetModel()),
		EngineVersion: short(said.GetEngineVersion()), Duration: durationpb.New(f.duration), SegmentCount: int32(len(content.Segments)),
		WordCount: int32(words), HasWordTimestamps: timed, SizeBytes: int64(len(data)),
	}}, nil
}

// storeTranscript records the transcript the task of a lease made, and returns
// the directory of one it replaces elsewhere.
func (w *Workers) storeTranscript(ctx context.Context, tx *sql.Tx, h held, made *transcriptOutput) ([]outputDir, error) {
	if made == nil {
		return nil, apierr.FailedPrecondition("the output of the task has not been finalized")
	}
	var (
		itemID, location        string
		sourceSize, sourceMtime int64
		queued                  int64
	)
	if err := tx.QueryRowContext(ctx, "SELECT j.item_id, j.storage_location_id, i.file_size, i.file_mtime, t.create_time FROM "+needTables+
		" WHERE t.id = ?", h.id).Scan(&itemID, &location, &sourceSize, &sourceMtime, &queued); err != nil {
		return nil, err
	}
	now := w.now()
	var revision int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(revision), 0) FROM transcripts WHERE item_id = ?", itemID).
		Scan(&revision); err != nil {
		return nil, err
	}
	dirs, err := dropTranscript(ctx, tx, itemID)
	if err != nil {
		return nil, err
	}
	s := made.summary
	if _, err := tx.ExecContext(ctx, `INSERT INTO transcripts (item_id, storage_location_id, path, revision, language_code,
			language_confidence, model, engine_version, duration_us, segment_count, word_count, size_bytes, source_size,
			source_mtime, task_id, queued_time, create_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		itemID, location, made.dir, max(revision+1, now.Unix()), s.LanguageCode, s.LanguageConfidence, s.Model, s.EngineVersion,
		s.Duration.AsDuration().Microseconds(), s.SegmentCount, s.WordCount, s.SizeBytes, sourceSize, sourceMtime, h.id, queued,
		now.UnixMicro()); err != nil {
		return nil, err
	}
	var replaced []outputDir
	for _, d := range dirs {
		if d.location != location {
			replaced = append(replaced, d)
		}
	}
	return replaced, nil
}

// dropTranscript deletes the record of an item's transcript, if it has one, and
// returns the directory to remove.
func dropTranscript(ctx context.Context, tx *sql.Tx, itemID string) ([]outputDir, error) {
	var d outputDir
	err := tx.QueryRowContext(ctx, "DELETE FROM transcripts WHERE item_id = ? RETURNING storage_location_id, path", itemID).
		Scan(&d.location, &d.path)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return []outputDir{d}, nil
}

// GetTranscript describes the transcript of an item, or what there is instead
// of one. check, run in the transaction, is NOT_FOUND unless the path to the
// item holds, and reports whether the item is a movie.
func (j *Jobs) GetTranscript(ctx context.Context, itemID string, movie bool, check func(*sql.Tx) error) (*fractalv1.Transcript, error) {
	out := &fractalv1.Transcript{State: fractalv1.Transcript_ABSENT}
	path := "/v1/episodes/"
	if movie {
		path, out.Item = "/v1/movies/", &fractalv1.Transcript_MovieId{MovieId: itemID}
	} else {
		out.Item = &fractalv1.Transcript_EpisodeId{EpisodeId: itemID}
	}
	err := j.read(ctx, func(tx *sql.Tx) error {
		if err := check(tx); err != nil {
			return err
		}
		return fillTranscript(ctx, tx, itemID, path, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// fillTranscript fills in what there is of an item's transcript. path is what
// the item is addressed by.
func fillTranscript(ctx context.Context, tx *sql.Tx, itemID, path string, out *fractalv1.Transcript) error {
	var duration, queued, created int64
	err := tx.QueryRowContext(ctx, `SELECT language_code, language_confidence, model, engine_version, duration_us, segment_count,
		word_count, size_bytes, task_id, queued_time, create_time FROM transcripts WHERE item_id = ?`, itemID).
		Scan(&out.LanguageCode, &out.LanguageConfidence, &out.Model, &out.EngineVersion, &duration, &out.SegmentCount,
			&out.WordCount, &out.SizeBytes, &out.ProducedByTaskId, &queued, &created)
	switch {
	case err == nil:
		// One that is being made again is still served meanwhile.
		out.State = fractalv1.Transcript_SUCCEEDED
		out.Duration = durationpb.New(time.Duration(duration) * time.Microsecond)
		out.ContentPath = path + itemID + "/transcript/content"
		out.CreateTime, out.CompleteTime = stamp(queued), stamp(created)
		var result string
		err := tx.QueryRowContext(ctx, "SELECT result FROM transcode_tasks WHERE id = ?", out.ProducedByTaskId).Scan(&result)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// The task, and with it this, may have been purged since.
		out.HasWordTimestamps = out.WordCount > 0
		if result != "" {
			task := &fractalv1.TranscodeTask{}
			if err := protoParse(result, task); err != nil {
				return err
			}
			out.HasWordTimestamps = task.TranscriptOutput.GetHasWordTimestamps()
		}
		return nil
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}

	var (
		task            string
		state           int32
		failure         []byte
		start, finished sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, `SELECT t.id, t.state, t.error, t.create_time, t.end_time FROM transcode_tasks t
		JOIN transcode_jobs j ON j.id = t.job_id WHERE j.item_id = ? AND t.type = ? AND t.state IN (1, 2, 3, 5)
		ORDER BY t.state = 5, t.create_time DESC, t.id LIMIT 1`, itemID, int32(fractalv1.TranscodeTask_TRANSCRIPTION)).
		Scan(&task, &state, &failure, &start, &finished)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	out.ProducedByTaskId = task
	out.CreateTime = optionalStamp(start)
	switch fractalv1.TranscodeTask_State(state) {
	case fractalv1.TranscodeTask_RUNNING:
		out.State = fractalv1.Transcript_RUNNING
	case fractalv1.TranscodeTask_FAILED:
		out.State, out.CompleteTime = fractalv1.Transcript_FAILED, optionalStamp(finished)
		if out.Error, err = decodeStatus(failure); err != nil {
			return err
		}
	default:
		out.State = fractalv1.Transcript_QUEUED
	}
	return nil
}

// DeleteTranscript deletes the transcript of an item. check is as for
// GetTranscript; an item with none is NOT_FOUND.
func (j *Jobs) DeleteTranscript(ctx context.Context, itemID string, check func(*sql.Tx) error) error {
	var dirs []outputDir
	err := j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if err := check(tx); err != nil {
			return err
		}
		var err error
		if dirs, err = dropTranscript(ctx, tx, itemID); err != nil {
			return err
		}
		if len(dirs) == 0 {
			return apierr.NotFound("item %q has no transcript", itemID)
		}
		c.item(itemID)
		return nil
	})
	if err != nil {
		return err
	}
	j.removeOutput(ctx, dirs)
	return nil
}
