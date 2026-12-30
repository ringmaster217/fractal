package transcode

// What a worker reads and writes for a task it holds (spec sections 9.7 and
// 10.5): the source, its output, which is staged per lease and put into place
// all at once, and its log.

import (
	"context"
	"crypto/md5" //nolint:gosec // Content-MD5 is what the upload is checked by.
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	// stagingDir, in a storage location, holds output that is not in place.
	stagingDir = ".staging"
	// TaskLogName is the output path under which a worker uploads its log.
	TaskLogName = "task.log"
	// MaxTaskLog is the largest log kept for a task.
	MaxTaskLog = 8 << 20
)

// errNoOutput is what an upload to a task that writes no files is told.
func errNoOutput() error { return apierr.FailedPrecondition("this task produces no files") }

// liveTask is a task and the lease a worker holds on it.
type liveTask struct {
	id, job, item, lease, outputPath, location, finalized string
	typ                                                   fractalv1.TranscodeTask_Type
}

// liveTaskFor returns a task the worker holds a live lease on: NOT_FOUND if
// there is no such task, ABORTED if the worker does not hold it.
func (w *Workers) liveTaskFor(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, workerID, jobID, taskID string,
) (liveTask, error) {
	var (
		t      = liveTask{id: taskID, job: jobID}
		typ    int32
		worker string
		expire sql.NullInt64
	)
	err := q.QueryRowContext(ctx, `SELECT t.type, t.assigned_worker_id, t.lease_id, t.lease_expire_time, t.output_path,
		t.finalized_lease, j.storage_location_id, j.item_id FROM `+taskTables+" WHERE t.id = ? AND t.job_id = ?", taskID, jobID).
		Scan(&typ, &worker, &t.lease, &expire, &t.outputPath, &t.finalized, &t.location, &t.item)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return t, errTaskNotFound(taskID)
	case err != nil:
		return t, apierr.Internal(err)
	case worker != workerID || t.lease == "" || !expire.Valid || expire.Int64 <= w.now().UnixMicro():
		return t, errLeaseGone()
	}
	t.typ = fractalv1.TranscodeTask_Type(typ)
	return t, nil
}

// InputPath is where the source of a task is, for the worker that holds it.
func (w *Workers) InputPath(ctx context.Context, workerID, jobID, taskID string) (string, error) {
	t, err := w.liveTaskFor(ctx, w.db.Reader(), workerID, jobID, taskID)
	if err != nil {
		return "", err
	}
	var file string
	if err := w.db.Reader().QueryRowContext(ctx, "SELECT file_path FROM items WHERE id = ?", t.item).Scan(&file); err != nil {
		return "", apierr.Internal(err)
	}
	return file, nil
}

var (
	outputSegment = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
	renditionFile = regexp.MustCompile(`^(init\.mp4|media\.mp4|seg-[0-9]{5}\.m4s)$`)
	sheetFile     = regexp.MustCompile(`^[1-9][0-9]{1,4}/sheet-[0-9]{1,5}\.(jpg|webp)$`)
)

// cleanOutputPath reports whether p is a plain relative path: no "..", nothing
// hidden, nothing to interpret.
func cleanOutputPath(p string) bool {
	parts := strings.Split(p, "/")
	return len(parts) <= 3 && !slices.ContainsFunc(parts, func(s string) bool { return !outputSegment.MatchString(s) })
}

// expected reports whether a task of this type may produce a file of this name.
func expected(typ fractalv1.TranscodeTask_Type, file string) bool {
	switch typ {
	case fractalv1.TranscodeTask_RENDITION, fractalv1.TranscodeTask_AUDIO_RENDITION:
		return renditionFile.MatchString(file)
	case fractalv1.TranscodeTask_TRICKPLAY:
		return sheetFile.MatchString(file)
	case fractalv1.TranscodeTask_TRANSCRIPTION:
		return file == "transcript.json"
	}
	return false
}

// complete checks that the files are a whole output.
func complete(typ fractalv1.TranscodeTask_Type, files map[string]int64) error {
	bad := func(description string) error {
		return apierr.FailedPrecondition("the output is not complete: " + description)
	}
	if len(files) == 0 {
		return bad("nothing was uploaded")
	}
	if typ != fractalv1.TranscodeTask_RENDITION && typ != fractalv1.TranscodeTask_AUDIO_RENDITION {
		return nil
	}
	if _, single := files["media.mp4"]; single {
		if len(files) != 1 {
			return bad("media.mp4 comes alone")
		}
		return nil
	}
	if _, ok := files["init.mp4"]; !ok || len(files) < 2 {
		return bad("init.mp4 and the segments, or media.mp4, are needed")
	}
	for i := 1; i < len(files); i++ {
		n := strconv.Itoa(i)
		if _, ok := files["seg-"+strings.Repeat("0", max(0, 5-len(n)))+n+".m4s"]; !ok {
			return bad("segment " + n + " is missing")
		}
	}
	return nil
}

func diskError(err error) error {
	if fsaccess.DiskFull(err) {
		return apierr.ResourceExhausted("the storage location is full")
	}
	return apierr.Internal(err)
}

// Staging returns the directory where the output of the worker's lease on a
// task is gathered, making it.
func (w *Workers) Staging(ctx context.Context, workerID, jobID, taskID string) (string, error) {
	t, err := w.liveTaskFor(ctx, w.db.Reader(), workerID, jobID, taskID)
	if err != nil {
		return "", err
	}
	_, dir, err := w.staging(ctx, t)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // Media is readable by others, as the sources are.
		return "", diskError(err)
	}
	return dir, nil
}

// staging returns the location's directory and the staging directory of a
// lease.
func (w *Workers) staging(ctx context.Context, t liveTask) (root, dir string, err error) {
	if t.outputPath == "" {
		return "", "", errNoOutput()
	}
	if t.finalized == t.lease {
		return "", "", apierr.FailedPrecondition("the output of this lease is already in place")
	}
	if root, err = w.jobs.locations.Dir(ctx, t.location); err != nil {
		return "", "", err
	}
	return root, filepath.Join(root, stagingDir, t.id, t.lease), nil
}

// writeFile puts body in a file beside target and then renames it there, so
// that the target is never part written. check runs before the rename.
func writeFile(temp, target string, body io.Reader, md5sum []byte, limit int64, check func() error) (size int64, err error) {
	for _, dir := range []string{filepath.Dir(temp), filepath.Dir(target)} {
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // As above.
			return 0, diskError(err)
		}
	}
	f, err := os.CreateTemp(filepath.Dir(temp), filepath.Base(temp)+"*")
	if err != nil {
		return 0, diskError(err)
	}
	defer func() {
		_ = f.Close()
		_ = os.Remove(f.Name()) // gone already once renamed
	}()
	hash := md5.New() //nolint:gosec // As above.
	src := body
	if limit > 0 {
		src = io.LimitReader(body, limit+1)
	}
	out := &errorWriter{w: f}
	size, err = io.Copy(io.MultiWriter(out, hash), src)
	switch {
	case out.err != nil:
		return 0, diskError(out.err)
	case err != nil:
		// The body: the client went away, or sent what it should not.
		return 0, apierr.New(code.Code_INVALID_ARGUMENT, "the upload did not arrive whole")
	case limit > 0 && size > limit:
		return 0, apierr.InvalidField("body", "is larger than %d bytes", limit)
	case md5sum != nil && string(hash.Sum(nil)) != string(md5sum):
		return 0, apierr.InvalidField("Content-MD5", "does not match what arrived")
	}
	// Some filesystems refuse to change modes; the file works without.
	_ = f.Chmod(0o644)
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return 0, diskError(err)
	}
	if err := check(); err != nil {
		return 0, err
	}
	if err := os.Rename(f.Name(), target); err != nil {
		return 0, diskError(err)
	}
	return size, nil
}

// errorWriter remembers that it was the writing that failed.
type errorWriter struct {
	w   io.Writer
	err error
}

func (e *errorWriter) Write(p []byte) (int, error) {
	n, err := e.w.Write(p)
	if err != nil {
		e.err = err
	}
	return n, err
}

// Upload stores one file of a task's output in the staging area of the lease,
// replacing what that path had. md5sum, if given, must match. The path
// TaskLogName is the task's log.
func (w *Workers) Upload(ctx context.Context, workerID, jobID, taskID, file string, body io.Reader, md5sum []byte,
) (*fractalv1.UploadTaskOutputResponse, error) {
	if !cleanOutputPath(file) {
		return nil, apierr.InvalidField("path", "is not a plain relative path")
	}
	t, err := w.liveTaskFor(ctx, w.db.Reader(), workerID, jobID, taskID)
	if err != nil {
		return nil, err
	}
	stillHeld := func() error {
		now, err := w.liveTaskFor(ctx, w.db.Reader(), workerID, jobID, taskID)
		if err == nil && now.lease != t.lease {
			err = errLeaseGone()
		}
		return err
	}
	if file == TaskLogName {
		return w.uploadLog(ctx, t, body, md5sum, stillHeld)
	}
	if t.outputPath == "" {
		return nil, errNoOutput()
	}
	if !expected(t.typ, file) {
		return nil, apierr.InvalidField("path", "is not part of the output of a %s task",
			strings.ToLower(fractalv1.TranscodeTask_Type_name[int32(t.typ)]))
	}
	_, dir, err := w.staging(ctx, t)
	if err != nil {
		return nil, err
	}
	// The part file is beside the staged set, not in it.
	size, err := writeFile(dir+".part-", filepath.Join(dir, filepath.FromSlash(file)), body, md5sum, 0, stillHeld)
	if err != nil {
		return nil, err
	}
	return &fractalv1.UploadTaskOutputResponse{Path: file, SizeBytes: size}, nil
}

func (w *Workers) logFile(taskID string) string {
	return filepath.Join(w.jobs.dataDir, "tasklogs", taskID+".log")
}

func (w *Workers) uploadLog(ctx context.Context, t liveTask, body io.Reader, md5sum []byte, check func() error,
) (*fractalv1.UploadTaskOutputResponse, error) {
	target := w.logFile(t.id)
	size, err := writeFile(target+".part-", target, body, md5sum, MaxTaskLog, check)
	if err != nil {
		return nil, err
	}
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		res, err := tx.ExecContext(ctx, "UPDATE transcode_tasks SET log_path = ? WHERE id = ? AND log_path = ''",
			"/v1/transcodeJobs/"+t.job+"/tasks/"+t.id+"/log", t.id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		c.quiet = true
		c.tasks = append(c.tasks, t.id)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &fractalv1.UploadTaskOutputResponse{Path: TaskLogName, SizeBytes: size}, nil
}

// LogPath is the file holding the log of a task the viewer may see.
func (j *Jobs) LogPath(ctx context.Context, v catalog.Viewer, jobID, taskID string) (string, error) {
	where := filter.And(filter.SQL{Text: "t.id = ? AND t.job_id = ?", Args: []any{taskID, jobID}}, v.Libraries("j.library_id"))
	var logPath string
	err := j.db.Reader().QueryRowContext(ctx, "SELECT t.log_path FROM "+taskTables+" WHERE "+where.Text, where.Args...).Scan(&logPath)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", errTaskNotFound(taskID)
	case err != nil:
		return "", apierr.Internal(err)
	case logPath == "":
		return "", apierr.NotFound("task %q has no log", taskID)
	}
	return filepath.Join(j.dataDir, "tasklogs", taskID+".log"), nil
}

// stagedFiles lists the files below dir by their slash-separated paths.
func stagedFiles(dir string) (map[string]int64, error) {
	files := map[string]int64{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == dir {
			return fs.SkipAll
		}
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = info.Size()
		return err
	})
	return files, err
}

// replace moves the directory staged to target, taking the place of what was
// there.
func replace(root, staged, target string) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil { //nolint:gosec // As above.
		return err
	}
	old := filepath.Join(root, stagingDir, "old-"+newToken(""))
	if err := os.Rename(target, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		_ = os.Rename(old, target) // put back what was there, if anything was
		return err
	}
	if err := os.RemoveAll(old); err != nil {
		return nil //nolint:nilerr // The clean-up of staging tries again.
	}
	return nil
}

// Finalize puts the staged output of a lease in place, all at once. Repeating
// it under the same lease does nothing.
func (w *Workers) Finalize(ctx context.Context, workerID, jobID, taskID string, declared []*fractalv1.FinalizeTaskOutputRequest_File,
) (*fractalv1.FinalizeTaskOutputResponse, error) {
	w.finalizing.Lock()
	defer w.finalizing.Unlock()

	// A fresh term, so that the lease does not run out while the files move.
	var t liveTask
	err := w.write(ctx, func(tx *sql.Tx, _ *changes) error {
		var err error
		if t, err = w.liveTaskFor(ctx, tx, workerID, jobID, taskID); err != nil {
			return err
		}
		duration := w.jobs.settings.Current().GetWorkers().GetLeaseDuration().AsDuration()
		_, err = tx.ExecContext(ctx, "UPDATE transcode_tasks SET lease_expire_time = ? WHERE id = ?",
			w.now().Add(duration).UnixMicro(), taskID)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := &fractalv1.FinalizeTaskOutputResponse{}
	if t.finalized == t.lease {
		if err := w.db.Reader().QueryRowContext(ctx, "SELECT output_files, output_bytes FROM transcode_tasks WHERE id = ?", taskID).
			Scan(&out.FileCount, &out.SizeBytes); err != nil {
			return nil, apierr.Internal(err)
		}
		return out, nil
	}
	root, dir, err := w.staging(ctx, t)
	if err != nil {
		return nil, err
	}
	files, err := stagedFiles(dir)
	if err != nil {
		return nil, diskError(err)
	}
	if err := complete(t.typ, files); err != nil {
		return nil, err
	}
	if len(declared) > 0 {
		match := len(declared) == len(files)
		for _, f := range declared {
			size, ok := files[f.Path]
			match = match && ok && size == f.SizeBytes
		}
		if !match {
			return nil, apierr.FailedPrecondition("the staged files are not the ones listed")
		}
	}
	for _, size := range files {
		out.FileCount++
		out.SizeBytes += size
	}
	target := filepath.Join(root, filepath.FromSlash(path.Clean(t.outputPath)))
	if err := replace(root, dir, target); err != nil {
		return nil, diskError(err)
	}
	err = w.write(ctx, func(tx *sql.Tx, _ *changes) error {
		if _, err := w.liveTaskFor(ctx, tx, workerID, jobID, taskID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE transcode_tasks SET finalized_lease = ?, output_files = ?, output_bytes = ? WHERE id = ?",
			t.lease, out.FileCount, out.SizeBytes, taskID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// cleanInterval is how often Run clears away abandoned staging and logs.
const cleanInterval = time.Minute

// Clean removes the staged output of leases that are over, and the logs of
// tasks that are gone.
func (w *Workers) Clean(ctx context.Context) error {
	locations, err := w.jobs.locations.Paths(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, l := range locations {
		if l.Unreachable {
			continue
		}
		failures = append(failures, w.cleanStaging(ctx, filepath.Join(l.Path, stagingDir)))
	}
	failures = append(failures, w.cleanLogs(ctx))
	return errors.Join(failures...)
}

func readDir(dir string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return entries, err
}

func (w *Workers) cleanStaging(ctx context.Context, staging string) error {
	tasks, err := readDir(staging)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		dir := filepath.Join(staging, task.Name())
		if strings.HasPrefix(task.Name(), "old-") {
			if err := os.RemoveAll(dir); err != nil {
				return err
			}
			continue
		}
		entries, err := readDir(dir)
		if err != nil {
			return err
		}
		left := len(entries)
		for _, e := range entries {
			lease, _, _ := strings.Cut(e.Name(), ".part-")
			// Asked after the listing, so that a new lease is never missed.
			live, err := exists(ctx, w.db.Reader(), "SELECT 1 FROM transcode_tasks WHERE id = ? AND lease_id = ?", task.Name(), lease)
			if err != nil {
				return err
			}
			if !live {
				if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
					return err
				}
				left--
			}
		}
		if left == 0 {
			_ = os.Remove(dir) // fails if something has arrived
		}
	}
	return nil
}

func (w *Workers) cleanLogs(ctx context.Context) error {
	dir := filepath.Join(w.jobs.dataDir, "tasklogs")
	logs, err := readDir(dir)
	if err != nil {
		return err
	}
	for _, e := range logs {
		task, _, _ := strings.Cut(e.Name(), ".")
		known, err := exists(ctx, w.db.Reader(), "SELECT 1 FROM transcode_tasks WHERE id = ?", task)
		if err != nil {
			return err
		}
		if !known {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
