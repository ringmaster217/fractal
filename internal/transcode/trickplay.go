package transcode

// The trickplay sets of items (spec section 6.8): what a TRICKPLAY task leaves
// behind. A task makes the sets of every width at once, and they take the
// place of those there were.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // sheets
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"time"

	_ "golang.org/x/image/webp" // sheets

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

var sheetExtensions = map[string]string{"jpeg": "jpg", "webp": "webp"}

// trickplayOutput is what a task's finalized files hold.
type trickplayOutput struct {
	sets []*fractalv1.TrickplaySet
	dir  string // below the location
}

// readSheets describes the sheets of each width of the spec in the directory
// dir: what they are is read from the files, not from what the worker says.
func readSheets(dir string, spec *fractalv1.TrickplaySpec, duration time.Duration) ([]*fractalv1.TrickplaySet, error) {
	extension := sheetExtensions[spec.GetImageFormat()]
	interval, columns, rows := spec.GetInterval().AsDuration(), spec.GetTileColumns(), spec.GetTileRows()
	if extension == "" || interval <= 0 || columns <= 0 || rows <= 0 {
		return nil, fmt.Errorf("a trickplay task of %v", spec)
	}
	wrong := func(format string, args ...any) error {
		return apierr.FailedPrecondition("the thumbnail sheets are not what was asked for: " + fmt.Sprintf(format, args...))
	}
	expected := max(1, int(math.Ceil(float64(duration)/float64(interval))))
	per := int(columns * rows)
	var out []*fractalv1.TrickplaySet
	for _, width := range spec.Widths {
		set := &fractalv1.TrickplaySet{
			Width: width, Interval: spec.Interval, Columns: columns, Rows: rows, ImageFormat: spec.ImageFormat,
		}
		for ; int(set.SheetCount)*per < expected; set.SheetCount++ {
			name := filepath.Join(dir, strconv.Itoa(int(width)), "sheet-"+strconv.Itoa(int(set.SheetCount))+"."+extension)
			f, err := os.Open(name) //nolint:gosec // Below the storage location, from the task's spec.
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return nil, diskError(err)
			}
			info, err := f.Stat()
			var config image.Config
			if err == nil && set.SheetCount == 0 {
				config, _, err = image.DecodeConfig(f)
				if err == nil && (config.Width != int(width*columns) || config.Height%int(rows) != 0 || config.Height == 0) {
					err = wrong("a %d pixel wide set has a sheet of %d by %d", width, config.Width, config.Height)
				} else if err != nil {
					err = wrong("sheet 0 of width %d is not a picture", width)
				}
				set.Height = int32(config.Height) / rows
			}
			if err := errors.Join(err, f.Close()); err != nil {
				return nil, err
			}
			set.SizeBytes += info.Size()
		}
		if set.SheetCount == 0 {
			return nil, wrong("there are none of width %d", width)
		}
		set.ThumbnailCount = int32(min(expected, int(set.SheetCount)*per))
		out = append(out, set)
	}
	return out, nil
}

// finalized is the task a lease holds, whose files are in place, if it is of a
// type.
type finalized struct {
	task     *fractalv1.TranscodeTask // its spec
	location string
	path     string // below the location
	dir      string // that on disk
	duration time.Duration
}

// finalizedOf is nil for any other lease: completing says what is wrong with
// it, if anything is.
func (w *Workers) finalizedOf(ctx context.Context, workerID, leaseID string, typ fractalv1.TranscodeTask_Type) (*finalized, error) {
	var (
		kind                   int32
		spec, output, location string
		duration               int64
	)
	err := w.db.Reader().QueryRowContext(ctx, `SELECT t.type, t.spec, t.output_path, j.storage_location_id, i.duration
		FROM `+needTables+" WHERE t.lease_id = ? AND t.assigned_worker_id = ? AND t.finalized_lease = t.lease_id", leaseID, workerID).
		Scan(&kind, &spec, &output, &location, &duration)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && fractalv1.TranscodeTask_Type(kind) != typ) {
		return nil, nil
	}
	if err != nil {
		return nil, apierr.Internal(err)
	}
	out := &finalized{
		task: &fractalv1.TranscodeTask{}, location: location, path: output, duration: time.Duration(duration) * time.Microsecond,
	}
	if err := protoParse(spec, out.task); err != nil {
		return nil, apierr.Internal(err)
	}
	root, err := w.jobs.locations.Dir(ctx, location)
	if err != nil {
		return nil, err
	}
	out.dir = filepath.Join(root, filepath.FromSlash(path.Clean(output)))
	return out, nil
}

// readTrickplay reads the files of the trickplay task a lease holds; nil for
// any other lease.
func (w *Workers) readTrickplay(ctx context.Context, workerID, leaseID string) (*trickplayOutput, error) {
	f, err := w.finalizedOf(ctx, workerID, leaseID, fractalv1.TranscodeTask_TRICKPLAY)
	if f == nil || err != nil {
		return nil, err
	}
	sets, err := readSheets(f.dir, f.task.TrickplaySpec, f.duration)
	if err != nil {
		return nil, apierr.From(err)
	}
	return &trickplayOutput{sets: sets, dir: f.path}, nil
}

// storeTrickplay records the sets the trickplay task of a lease made, and
// returns the directories of those it replaces elsewhere.
func (w *Workers) storeTrickplay(ctx context.Context, tx *sql.Tx, h held, made *trickplayOutput) ([]outputDir, error) {
	if made == nil {
		return nil, apierr.FailedPrecondition("the output of the task has not been finalized")
	}
	var (
		itemID, location        string
		sourceSize, sourceMtime int64
	)
	if err := tx.QueryRowContext(ctx, "SELECT j.item_id, j.storage_location_id, i.file_size, i.file_mtime FROM "+needTables+
		" WHERE t.id = ?", h.id).Scan(&itemID, &location, &sourceSize, &sourceMtime); err != nil {
		return nil, err
	}
	now := w.now()
	var revision int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(revision), 0) FROM trickplay_sets WHERE item_id = ?", itemID).
		Scan(&revision); err != nil {
		return nil, err
	}
	// As for renditions: it goes up even after the sets were deleted.
	revision = max(revision+1, now.Unix())
	dirs, err := dropTrickplay(ctx, tx, []string{itemID})
	if err != nil {
		return nil, err
	}
	for _, s := range made.sets {
		if _, err := tx.ExecContext(ctx, `INSERT INTO trickplay_sets (item_id, width, storage_location_id, path, revision, height,
				interval_us, tile_columns, tile_rows, thumbnail_count, sheet_count, image_format, size_bytes, source_size,
				source_mtime, task_id, create_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			itemID, s.Width, location, made.dir, revision, s.Height, s.Interval.AsDuration().Microseconds(), s.Columns, s.Rows,
			s.ThumbnailCount, s.SheetCount, s.ImageFormat, s.SizeBytes, sourceSize, sourceMtime, h.id, now.UnixMicro()); err != nil {
			return nil, err
		}
	}
	// Those just replaced are in the same place, unless the job was placed
	// elsewhere.
	var replaced []outputDir
	for _, d := range dirs {
		if d.location != location {
			replaced = append(replaced, d)
		}
	}
	return replaced, nil
}

// dropTrickplay deletes the records of the sets of items and returns the
// directories to remove.
func dropTrickplay(ctx context.Context, tx *sql.Tx, itemIDs []string) ([]outputDir, error) {
	ids, err := jsonOf(itemIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT DISTINCT storage_location_id, path FROM trickplay_sets WHERE item_id IN (SELECT value FROM json_each(?))", ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []outputDir
	for rows.Next() {
		var d outputDir
		if err := rows.Scan(&d.location, &d.path); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM trickplay_sets WHERE item_id IN (SELECT value FROM json_each(?))", ids)
	return out, err
}

// DeleteTrickplay deletes the sets of an item. check, run in the transaction,
// is NOT_FOUND unless the path to the item holds; an item with none is
// NOT_FOUND too.
func (j *Jobs) DeleteTrickplay(ctx context.Context, itemID string, check func(*sql.Tx) error) error {
	var dirs []outputDir
	err := j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if err := check(tx); err != nil {
			return err
		}
		var err error
		if dirs, err = dropTrickplay(ctx, tx, []string{itemID}); err != nil {
			return err
		}
		if len(dirs) == 0 {
			return apierr.NotFound("item %q has no trickplay", itemID)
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

// GenerateTrickplay queues a job that only makes trickplay.
func (j *Jobs) GenerateTrickplay(ctx context.Context, v catalog.Viewer, userID string, check func(*sql.Tx) error,
	req *fractalv1.GenerateTrickplayRequest,
) (*fractalv1.TranscodeJob, error) {
	yes, no := true, false
	r := request{
		itemID: req.ItemId, noProfiles: true, priority: req.Priority, transcription: &no, trickplay: &yes, markers: &no,
	}
	return j.one(ctx, v, userID, "", false, req, check, r)
}

// trickplayCurrent reports whether an item has the sets a spec asks for, made
// from the file it has now.
func trickplayCurrent(ctx context.Context, tx *sql.Tx, itemID string, spec *fractalv1.TrickplaySpec) (bool, error) {
	for _, width := range spec.GetWidths() {
		ok, err := exists(ctx, tx, `SELECT 1 FROM trickplay_sets s JOIN items i ON i.id = s.item_id
			WHERE s.item_id = ? AND s.width = ? AND s.interval_us = ? AND s.tile_columns = ? AND s.tile_rows = ?
				AND s.image_format = ? AND s.source_size = i.file_size AND s.source_mtime = i.file_mtime`,
			itemID, width, spec.GetInterval().AsDuration().Microseconds(), spec.GetTileColumns(), spec.GetTileRows(),
			spec.GetImageFormat())
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}
