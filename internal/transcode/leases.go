package transcode

// Dispatch and the life of a lease (spec sections 9.5 and 9.6).

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// maxLeaseBatch is the most leases one request is given.
	maxLeaseBatch = 16
	// leaseRecheck is how often a waiting request looks again for changes that
	// nothing announces, such as a storage location coming back.
	leaseRecheck = 5 * time.Second
	// maxErrorBytes bounds the error a worker reports.
	maxErrorBytes = 32 << 10
	// MaxHeldSources and maxSourceIDBytes bound what a worker says it holds.
	MaxHeldSources   = 64
	maxSourceIDBytes = 200
)

// sourceID is the source_id of the item i of a query. It changes when a scan
// finds the file changed.
const sourceID = "(i.id || '.' || i.file_size || '.' || i.file_mtime)"

// errLeaseGone is what a worker is told when it no longer holds a task.
func errLeaseGone() error { return apierr.Aborted("the lease is not held: abandon the task's output") }

// Stop sends home the workers waiting for work. It is safe to call twice.
func (w *Workers) Stop() { w.stopOnce.Do(func() { close(w.stop) }) }

// Lease gives a worker tasks, waiting up to req.Wait for there to be some.
func (w *Workers) Lease(ctx context.Context, workerID string, req *fractalv1.LeaseTaskRequest,
) (*fractalv1.LeaseTaskResponse, error) {
	count := int(req.MaxTasks)
	switch {
	case count < 0:
		return nil, apierr.InvalidField("maxTasks", "must not be negative")
	case count == 0:
		count = 1
	case count > maxLeaseBatch:
		count = maxLeaseBatch
	}
	wait := req.Wait.AsDuration()
	if wait < 0 {
		return nil, apierr.InvalidField("wait", "must not be negative")
	}
	wait = min(wait, w.jobs.settings.Current().GetWorkers().GetLeasePollTimeout().AsDuration())
	for _, t := range req.AcceptTypes {
		if _, ok := fractalv1.TranscodeTask_Type_name[int32(t)]; !ok || t == 0 {
			return nil, apierr.InvalidField("acceptTypes", "has an unknown type")
		}
	}
	held := req.HeldSourceIds
	if len(held) > MaxHeldSources || slices.ContainsFunc(held, func(id string) bool { return len(id) > maxSourceIDBytes }) {
		return nil, apierr.InvalidField("heldSourceIds", "is too large")
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	out := &fractalv1.LeaseTaskResponse{}
	for {
		wake := w.jobs.wakes()
		var err error
		if out.Leases, err = w.grant(ctx, workerID, count, req.AcceptTypes, held); err != nil {
			return nil, err
		}
		if len(out.Leases) > 0 || wait == 0 {
			return out, nil
		}
		recheck := time.NewTimer(leaseRecheck)
		select {
		case <-wake:
		case <-recheck.C:
		case <-deadline.C:
			wait = 0
		case <-w.stop:
			recheck.Stop()
			return out, nil
		case <-ctx.Done():
			recheck.Stop()
			return out, nil
		}
		recheck.Stop()
	}
}

// grant leases up to count tasks to a worker, without waiting.
func (w *Workers) grant(ctx context.Context, workerID string, count int, accept []fractalv1.TranscodeTask_Type,
	sources []string,
) ([]*fractalv1.TaskLease, error) {
	// Most polls find nothing: look before taking the write lock.
	queued, err := exists(ctx, w.db.Reader(), "SELECT 1 FROM transcode_tasks WHERE state = 1")
	if err != nil {
		return nil, apierr.Internal(err)
	}
	if !queued {
		return nil, nil
	}
	var out []*fractalv1.TaskLease
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		out = nil
		for len(out) < count {
			lease, err := w.grantOne(ctx, tx, workerID, accept, sources, c)
			if err != nil || lease == nil {
				return err
			}
			out = append(out, lease)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// candidate is a queued task in the order a worker would take it.
type candidate struct {
	need        *need
	id, job     string
	pinnedOther string
}

// grantOne leases the first task that the worker is eligible for, or none:
// those of the sources it holds come first, then by tier, priority and age.
func (w *Workers) grantOne(ctx context.Context, tx *sql.Tx, workerID string, accept []fractalv1.TranscodeTask_Type,
	sources []string, c *changes,
) (*fractalv1.TaskLease, error) {
	s, err := readSession(ctx, tx, workerID)
	if err != nil {
		return nil, err
	}
	if state := w.stateOf(s); state != fractalv1.Worker_IDLE && state != fractalv1.Worker_BUSY {
		return nil, nil
	}
	var (
		capabilities, labels string
		admin, reported      int32
	)
	if err := tx.QueryRowContext(ctx, `SELECT capabilities, labels, admin_max_tasks, reported_max_tasks FROM workers
		WHERE id = ?`, workerID).Scan(&capabilities, &labels, &admin, &reported); err != nil {
		return nil, err
	}
	if s.leases >= int(effectiveMax(admin, reported)) {
		return nil, nil
	}
	a, err := newAgent(capabilities, labels)
	if err != nil {
		return nil, err
	}
	l, err := readLoads(ctx, tx)
	if err != nil {
		return nil, err
	}
	writable, err := w.jobs.writable(ctx, tx)
	if err != nil {
		return nil, err
	}
	chosen, err := w.choose(ctx, tx, workerID, accept, sources, a, l, writable)
	if err != nil || chosen == nil {
		return nil, err
	}

	// Pin the job to the first worker to touch it (spec 9.6.2).
	res, err := tx.ExecContext(ctx, "UPDATE transcode_jobs SET pinned_worker_id = ? WHERE id = ? AND pinned_worker_id = ''",
		workerID, chosen.job)
	if err != nil {
		return nil, err
	}
	pinned, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	tier := fractalv1.TranscodeTask_PINNED_OWN
	switch {
	case pinned > 0:
		tier = fractalv1.TranscodeTask_UNPINNED
	case chosen.pinnedOther != "":
		tier = fractalv1.TranscodeTask_ASSISTED
	}
	now := w.now()
	duration := w.jobs.settings.Current().GetWorkers().GetLeaseDuration().AsDuration()
	leaseID := store.NewID(store.PrefixLease)
	if _, err := tx.ExecContext(ctx, `UPDATE transcode_tasks SET state = 2, assigned_worker_id = ?, lease_id = ?,
		lease_time = ?, lease_expire_time = ?, lease_extensions = 0, dispatch_tier = ?, progress = '{}', progress_percent = 0,
		start_time = ?, end_time = NULL, update_time = ? WHERE id = ?`,
		workerID, leaseID, now.UnixMicro(), now.Add(duration).UnixMicro(), int32(tier), now.UnixMicro(), now.UnixMicro(),
		chosen.id); err != nil {
		return nil, err
	}
	// The hardware setting the task was chosen with is now its own.
	if chosen.need.serverHardware {
		spec, err := protojson.Marshal(chosen.need.spec)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE transcode_tasks SET spec = ? WHERE id = ?", string(spec), chosen.id); err != nil {
			return nil, err
		}
	}
	c.tasks = append(c.tasks, chosen.id)
	if err := w.jobs.recompute(ctx, tx, chosen.job, c); err != nil {
		return nil, err
	}
	if err := w.refresh(ctx, tx, workerID, c); err != nil {
		return nil, err
	}
	return w.lease(ctx, tx, leaseID)
}

func (w *Workers) choose(ctx context.Context, tx *sql.Tx, workerID string, accept []fractalv1.TranscodeTask_Type,
	sources []string, a *agent, l loads, writable map[string]bool,
) (*candidate, error) {
	// A source the worker holds spares it a download, which is worth more than
	// the pin or the priority.
	var (
		held string
		args []any
	)
	if len(sources) > 0 {
		held = sourceID + " IN (?" + strings.Repeat(", ?", len(sources)-1) + ") DESC, "
		for _, id := range sources {
			args = append(args, id)
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+needColumns+", t.id, t.job_id, j.pinned_worker_id FROM "+needTables+`
		WHERE t.state = 1
		ORDER BY `+held+`CASE j.pinned_worker_id WHEN ? THEN 1 WHEN '' THEN 2 ELSE 3 END,
			j.priority DESC, j.create_time, j.id, t.position`, append(args, workerID)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	st := w.jobs.settings.Current().GetTranscoding()
	for rows.Next() {
		var (
			got    candidate
			pinned string
		)
		if got.need, err = scanNeed(rows, st, &got.id, &got.job, &pinned); err != nil {
			return nil, err
		}
		if pinned != workerID {
			got.pinnedOther = pinned
		}
		switch {
		case len(accept) > 0 && !slices.Contains(accept, got.need.typ):
		case got.need.writes() && !writable[got.need.location]:
		case capped(st, l, got.job):
		case capable(a, got.need):
			return &got, rows.Err()
		}
	}
	return nil, rows.Err()
}

// lease describes a live lease as its worker is told of it.
func (w *Workers) lease(ctx context.Context, q store.Querier, leaseID string) (*fractalv1.TaskLease, error) {
	var (
		taskID, jobID, worker, path, source string
		size                                int64
	)
	if err := q.QueryRowContext(ctx, "SELECT t.id, t.job_id, t.assigned_worker_id, i.file_path, i.file_size, "+sourceID+
		" FROM "+needTables+" WHERE t.lease_id = ?", leaseID).Scan(&taskID, &jobID, &worker, &path, &size, &source); err != nil {
		return nil, err
	}
	task, err := w.jobs.readTask(ctx, q, catalog.Viewer{}, jobID, taskID)
	if err != nil {
		return nil, err
	}
	base := "/v1/transcodeJobs/" + jobID + "/tasks/" + taskID
	return &fractalv1.TaskLease{
		Id: leaseID, WorkerId: worker, JobId: jobID, TaskId: taskID, DispatchTier: task.DispatchTier, Task: task,
		Input:             &fractalv1.TaskLease_Input{Url: base + "/input", SizeBytes: size, SourcePath: path, SourceId: source},
		Output:            &fractalv1.TaskLease_Output{UploadUrlPrefix: base + "/output/", ExpectedLayout: task.OutputPath},
		LeaseExpireTime:   task.LeaseExpireTime,
		HeartbeatInterval: durationpb.New(w.heartbeatInterval()),
	}, nil
}

// LeaseListSchema is how ListWorkerLeases pages.
var LeaseListSchema = &filter.Schema{
	Fields:       map[string]filter.Field{"id": {Column: "t.lease_id", Type: filter.String, Sortable: true, NotNull: true}},
	Key:          []string{"t.lease_id"},
	DefaultOrder: "id",
}

// ListLeases returns a page of the leases of a worker, or of every worker for
// "-".
func (w *Workers) ListLeases(ctx context.Context, workerID string, order filter.Order, after filter.Cursor, size int) (
	out []*fractalv1.TaskLease, next *filter.Cursor, total int, err error,
) {
	where := []filter.SQL{{Text: "t.state IN (2, 3) AND t.lease_id != ''"}}
	if workerID != "-" {
		where = append(where, filter.SQL{Text: "t.assigned_worker_id = ?", Args: []any{workerID}})
	}
	q := store.Query{Select: filter.SQL{Text: "t.lease_id"}, From: filter.SQL{Text: "transcode_tasks t"}, Where: where, Order: order}
	err = w.db.Read(ctx, func(tx *sql.Tx) error {
		if workerID != "-" {
			if _, err := w.readWorker(ctx, tx, workerID); err != nil {
				return err
			}
		}
		ids, n, err := store.Page(ctx, tx, q, after, size, func(sc store.Scanner) (string, error) {
			var id string
			return id, sc.Scan(&id)
		})
		if err != nil {
			return err
		}
		next = n
		for _, id := range ids {
			lease, err := w.lease(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, lease)
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internalUnlessAPI(err)
	}
	return out, next, total, nil
}

// held is a task under lease.
type held struct {
	id, job, worker string
	attempts, limit int
}

const heldColumns = "id, job_id, assigned_worker_id, attempt_count, max_attempts"

func scanHeld(sc store.Scanner) (held, error) {
	var h held
	err := sc.Scan(&h.id, &h.job, &h.worker, &h.attempts, &h.limit)
	return h, err
}

func (j *Jobs) heldWhere(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]held, error) {
	rows, err := tx.QueryContext(ctx, "SELECT "+heldColumns+" FROM transcode_tasks WHERE state IN (2, 3) AND lease_id != '' AND "+
		where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []held
	for rows.Next() {
		h, err := scanHeld(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ending is how a lease ends without success.
type ending struct {
	counts  bool // an attempt is used up
	final   bool // no further attempt would do better
	failure *statuspb.Status
}

// endLease takes a task back: into the queue, or to FAILED once its attempts
// are used.
func (j *Jobs) endLease(ctx context.Context, tx *sql.Tx, h held, e ending, c *changes) error {
	now := j.now().UnixMicro()
	attempts, state := h.attempts, fractalv1.TranscodeTask_QUEUED
	if e.counts {
		attempts++
		if e.final || attempts >= h.limit {
			state = fractalv1.TranscodeTask_FAILED
		}
	}
	var (
		failure []byte
		ended   sql.NullInt64
	)
	if e.failure != nil {
		var err error
		if failure, err = proto.Marshal(e.failure); err != nil {
			return err
		}
	}
	if state == fractalv1.TranscodeTask_FAILED {
		ended = sql.NullInt64{Int64: now, Valid: true}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE transcode_tasks SET state = ?, attempt_count = ?, error = coalesce(?, error),
		lease_id = '', lease_expire_time = NULL, progress = '{}', progress_percent = 0, end_time = ?, update_time = ? WHERE id = ?`,
		int32(state), attempts, failure, ended, now, h.id); err != nil {
		return err
	}
	c.tasks = append(c.tasks, h.id)
	return j.recompute(ctx, tx, h.job, c)
}

func aborted(message string) *statuspb.Status {
	return &statuspb.Status{Code: int32(code.Code_ABORTED), Message: message}
}

// requeueLeases takes back the tasks a worker holds. With countAttempt the
// lease counts as a failed attempt.
func (j *Jobs) requeueLeases(ctx context.Context, tx *sql.Tx, workerID string, countAttempt bool, c *changes) error {
	tasks, err := j.heldWhere(ctx, tx, "assigned_worker_id = ?", workerID)
	if err != nil {
		return err
	}
	e := ending{counts: countAttempt}
	if countAttempt {
		e.failure = aborted("the worker stopped responding")
	}
	for _, h := range tasks {
		if err := j.endLease(ctx, tx, h, e, c); err != nil {
			return err
		}
	}
	return nil
}

// expireLeases takes back the tasks whose leases have run out.
func (w *Workers) expireLeases(ctx context.Context, tx *sql.Tx, c *changes) error {
	tasks, err := w.jobs.heldWhere(ctx, tx, "lease_expire_time <= ?", w.now().UnixMicro())
	if err != nil {
		return err
	}
	for _, h := range tasks {
		if err := w.jobs.endLease(ctx, tx, h, ending{counts: true, failure: aborted("the lease expired")}, c); err != nil {
			return err
		}
		if err := w.count(ctx, tx, h.worker, &fractalv1.WorkerStats{LeasesExpired: 1}, c); err != nil {
			return err
		}
	}
	return nil
}

// resumeLeases gives the leases that were live when the server stopped a full
// term again: their workers could not extend them meanwhile.
func (w *Workers) resumeLeases(ctx context.Context) error {
	duration := w.jobs.settings.Current().GetWorkers().GetLeaseDuration().AsDuration()
	return w.db.Write(ctx, func(tx *sql.Tx) error {
		until := w.now().Add(duration).UnixMicro()
		_, err := tx.ExecContext(ctx, `UPDATE transcode_tasks SET lease_expire_time = ?
			WHERE state IN (2, 3) AND lease_id != '' AND lease_expire_time < ?`, until, until)
		return err
	})
}

// count adds to the statistics of a worker, if it is still there.
func (w *Workers) count(ctx context.Context, tx *sql.Tx, workerID string, add *fractalv1.WorkerStats, c *changes) error {
	var stored string
	err := tx.QueryRowContext(ctx, "SELECT stats FROM workers WHERE id = ?", workerID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	total := &fractalv1.WorkerStats{}
	if err := protoParse(stored, total); err != nil {
		return err
	}
	addStats(total, add)
	encoded, err := protoString(total)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE workers SET stats = ? WHERE id = ?", encoded, workerID); err != nil {
		return err
	}
	if err := w.refresh(ctx, tx, workerID, c); err != nil {
		return err
	}
	c.worker(workerID, fractalv1.Event_RESOURCE_UPDATED)
	return nil
}

// withLease runs fn on the task a worker holds under a lease that has not run
// out, or returns ABORTED.
func (w *Workers) withLease(ctx context.Context, workerID, leaseID string, fn func(*sql.Tx, held, *changes) error) error {
	return w.write(ctx, func(tx *sql.Tx, c *changes) error {
		tasks, err := w.jobs.heldWhere(ctx, tx, "lease_id = ? AND assigned_worker_id = ? AND lease_expire_time > ?",
			leaseID, workerID, w.now().UnixMicro())
		if err != nil {
			return err
		}
		if len(tasks) != 1 {
			return errLeaseGone()
		}
		return fn(tx, tasks[0], c)
	})
}

func checkProgress(p *fractalv1.Progress) error {
	switch {
	case p.GetPercent() < 0 || p.GetPercent() > 100:
		return apierr.InvalidField("progress.percent", "must be 0 to 100")
	case p.GetSpeedFactor() < 0 || p.GetFramesPerSecond() < 0 || p.GetOutputSizeBytes() < 0 ||
		p.GetProcessedDuration().AsDuration() < 0 || p.GetTotalDuration().AsDuration() < 0:
		return apierr.InvalidField("progress", "must not be negative")
	}
	return nil
}

// Extend keeps a lease and records how far its task has got.
func (w *Workers) Extend(ctx context.Context, workerID, leaseID string, req *fractalv1.ExtendLeaseRequest,
) (out *fractalv1.TaskLease, err error) {
	if err := checkProgress(req.Progress); err != nil {
		return nil, err
	}
	settings := w.jobs.settings.Current().GetWorkers()
	var spent bool
	err = w.withLease(ctx, workerID, leaseID, func(tx *sql.Tx, h held, c *changes) error {
		var extensions int32
		var state fractalv1.TranscodeTask_State
		if err := tx.QueryRowContext(ctx, "SELECT lease_extensions, state FROM transcode_tasks WHERE id = ?", h.id).
			Scan(&extensions, &state); err != nil {
			return err
		}
		if limit := settings.GetMaxLeaseExtensions(); limit > 0 && extensions >= limit {
			spent = true
			if err := w.jobs.endLease(ctx, tx, h, ending{
				counts: true, failure: aborted("the lease was extended " + strconv.Itoa(int(limit)) + " times, as often as allowed"),
			}, c); err != nil {
				return err
			}
			return w.refresh(ctx, tx, workerID, c)
		}
		now := w.now()
		set, args := "lease_extensions = lease_extensions + 1, lease_expire_time = ?, update_time = ?",
			[]any{now.Add(settings.GetLeaseDuration().AsDuration()).UnixMicro(), now.UnixMicro()}
		if req.Progress != nil {
			encoded, err := protojson.Marshal(req.Progress)
			if err != nil {
				return err
			}
			set += ", state = 3, progress = ?, progress_percent = ?"
			args = append(args, string(encoded), req.Progress.Percent)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE transcode_tasks SET "+set+" WHERE id = ?", append(args, h.id)...); err != nil {
			return err
		}
		if req.Progress != nil {
			c.quiet = true
			// A first report starts the task, which is a change like any
			// other. Later ones leave the states as they were.
			derived := &changes{}
			if err := w.jobs.recompute(ctx, tx, h.job, derived); err != nil {
				return err
			}
			c.items = append(c.items, derived.items...)
			if state == fractalv1.TranscodeTask_RUNNING {
				c.progress = append(c.progress, h.id)
			} else {
				c.tasks = append(c.tasks, h.id)
				c.job(h.job, fractalv1.Event_RESOURCE_UPDATED)
			}
		}
		out, err = w.lease(ctx, tx, leaseID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if spent {
		return nil, errLeaseGone()
	}
	return out, nil
}

// outputOf is what a completion reports, as the output field of its task, and
// the type of task that has it.
func outputOf(req *fractalv1.CompleteLeaseRequest) (*fractalv1.TranscodeTask, fractalv1.TranscodeTask_Type, string) {
	out := &fractalv1.TranscodeTask{}
	switch o := req.Output.(type) {
	case *fractalv1.CompleteLeaseRequest_RenditionOutput:
		out.RenditionOutput = o.RenditionOutput
		return out, fractalv1.TranscodeTask_RENDITION, "renditionOutput"
	case *fractalv1.CompleteLeaseRequest_AudioRenditionOutput:
		out.AudioRenditionOutput = o.AudioRenditionOutput
		return out, fractalv1.TranscodeTask_AUDIO_RENDITION, "audioRenditionOutput"
	case *fractalv1.CompleteLeaseRequest_TranscriptOutput:
		out.TranscriptOutput = o.TranscriptOutput
		return out, fractalv1.TranscodeTask_TRANSCRIPTION, "transcriptOutput"
	case *fractalv1.CompleteLeaseRequest_TrickplayOutput:
		out.TrickplayOutput = o.TrickplayOutput
		return out, fractalv1.TranscodeTask_TRICKPLAY, "trickplayOutput"
	case *fractalv1.CompleteLeaseRequest_MarkerOutput:
		out.MarkerOutput = o.MarkerOutput
		return out, fractalv1.TranscodeTask_MARKER_DETECTION, "markerOutput"
	}
	return out, fractalv1.TranscodeTask_TYPE_UNSPECIFIED, ""
}

func (w *Workers) taskOf(ctx context.Context, q store.Querier, h held) (*fractalv1.TranscodeTask, error) {
	task, err := w.jobs.readTask(ctx, q, catalog.Viewer{}, h.job, h.id)
	if err != nil {
		return nil, err
	}
	return task, w.jobs.explain(ctx, q, task)
}

// Complete ends a lease with its task done.
func (w *Workers) Complete(ctx context.Context, workerID, leaseID string, req *fractalv1.CompleteLeaseRequest,
) (out *fractalv1.TranscodeTask, err error) {
	result, typ, field := outputOf(req)
	var replaced []outputDir
	// Read before the transaction, which holds up every other write.
	var (
		sheets *trickplayOutput
		text   *transcriptOutput
		// The item whose transcript this is.
		transcribed string
	)
	switch typ {
	case fractalv1.TranscodeTask_TRICKPLAY:
		sheets, err = w.readTrickplay(ctx, workerID, leaseID)
	case fractalv1.TranscodeTask_TRANSCRIPTION:
		text, err = w.readTranscript(ctx, workerID, leaseID, req.GetTranscriptOutput())
	}
	if err != nil {
		return nil, err
	}
	markers, done, err := w.detected(ctx, workerID, leaseID, req)
	if err != nil {
		return nil, err
	}
	defer done()
	err = w.withLease(ctx, workerID, leaseID, func(tx *sql.Tx, h held, c *changes) error {
		var (
			taskType, leased, media, size int64
			percent                       string
		)
		if err := tx.QueryRowContext(ctx, "SELECT t.type, t.lease_time, i.duration, t.progress, t.output_bytes FROM "+needTables+
			" WHERE t.id = ?", h.id).Scan(&taskType, &leased, &media, &percent, &size); err != nil {
			return err
		}
		if typ != fractalv1.TranscodeTask_TYPE_UNSPECIFIED && int64(typ) != taskType {
			return apierr.InvalidField(field, "is not what a %s task produces",
				strings.ToLower(fractalv1.TranscodeTask_Type_name[int32(taskType)]))
		}
		if typ == fractalv1.TranscodeTask_TYPE_UNSPECIFIED {
			return apierr.InvalidField("output", "is required")
		}
		progress := &fractalv1.Progress{}
		if err := protoParse(percent, progress); err != nil {
			return err
		}
		if size == 0 {
			size = progress.OutputSizeBytes
		}
		now := w.now()
		if typ == fractalv1.TranscodeTask_RENDITION || typ == fractalv1.TranscodeTask_AUDIO_RENDITION {
			info, old, err := w.storeRendition(ctx, tx, h, leaseID, req)
			if err != nil {
				return err
			}
			replaced = old
			switch info := info.(type) {
			case *fractalv1.VideoRendition:
				result.RenditionOutput = info
			case *fractalv1.AudioRendition:
				result.AudioRenditionOutput = info
			}
			var itemID string
			if err := tx.QueryRowContext(ctx, "SELECT item_id FROM transcode_jobs WHERE id = ?", h.job).Scan(&itemID); err != nil {
				return err
			}
			c.item(itemID)
		}
		if typ == fractalv1.TranscodeTask_TRICKPLAY {
			old, err := w.storeTrickplay(ctx, tx, h, sheets)
			if err != nil {
				return err
			}
			// The first width stands for them all.
			replaced, result.TrickplayOutput = old, sheets.sets[0]
			var itemID string
			if err := tx.QueryRowContext(ctx, "SELECT item_id FROM transcode_jobs WHERE id = ?", h.job).Scan(&itemID); err != nil {
				return err
			}
			c.item(itemID)
		}
		if typ == fractalv1.TranscodeTask_TRANSCRIPTION {
			old, err := w.storeTranscript(ctx, tx, h, text)
			if err != nil {
				return err
			}
			replaced, result.TranscriptOutput = old, text.summary
			var itemID string
			if err := tx.QueryRowContext(ctx, "SELECT item_id FROM transcode_jobs WHERE id = ?", h.job).Scan(&itemID); err != nil {
				return err
			}
			c.item(itemID)
			transcribed = itemID
		}
		if typ == fractalv1.TranscodeTask_MARKER_DETECTION && markers != nil {
			summary, items, err := markers(ctx, tx)
			if err != nil {
				return err
			}
			result.MarkerOutput = summary
			for _, itemID := range items {
				c.item(itemID)
			}
		}
		encoded, err := protojson.Marshal(result)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE transcode_tasks SET state = 4, result = ?, error = NULL, lease_id = '',
			lease_expire_time = NULL, progress_percent = 100, end_time = ?, update_time = ? WHERE id = ?`,
			string(encoded), now.UnixMicro(), now.UnixMicro(), h.id); err != nil {
			return err
		}
		c.tasks = append(c.tasks, h.id)
		if err := w.jobs.recompute(ctx, tx, h.job, c); err != nil {
			return err
		}
		if err := w.count(ctx, tx, workerID, &fractalv1.WorkerStats{
			TasksSucceeded: 1, BytesWritten: size,
			TotalProcessingTime: durationpb.New(now.Sub(time.UnixMicro(leased))),
			TotalMediaDuration:  durationpb.New(time.Duration(media) * time.Microsecond),
		}, c); err != nil {
			return err
		}
		out, err = w.taskOf(ctx, tx, h)
		return err
	})
	if err != nil {
		return nil, err
	}
	w.jobs.removeOutput(ctx, replaced)
	if transcribed != "" && w.jobs.transcribed != nil {
		// The worker's request may end before the work this starts does.
		w.jobs.transcribed(context.WithoutCancel(ctx), transcribed)
	}
	return out, nil
}

// Fail ends a lease with its task not done. A retryable failure is tried again
// while the task has attempts left.
func (w *Workers) Fail(ctx context.Context, workerID, leaseID string, req *fractalv1.FailLeaseRequest,
) (out *fractalv1.TranscodeTask, err error) {
	failure := req.Error
	switch {
	case failure.GetCode() <= 0 || failure.GetCode() > int32(code.Code_DATA_LOSS):
		return nil, apierr.InvalidField("error.code", "must be a google.rpc.Code other than OK")
	case proto.Size(failure) > maxErrorBytes:
		return nil, apierr.InvalidField("error", "is too large")
	}
	err = w.withLease(ctx, workerID, leaseID, func(tx *sql.Tx, h held, c *changes) error {
		if err := w.jobs.endLease(ctx, tx, h, ending{counts: true, final: !req.Retryable, failure: failure}, c); err != nil {
			return err
		}
		if err := w.count(ctx, tx, workerID, &fractalv1.WorkerStats{TasksFailed: 1}, c); err != nil {
			return err
		}
		out, err = w.taskOf(ctx, tx, h)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Release puts a task back in the queue without using an attempt.
func (w *Workers) Release(ctx context.Context, workerID, leaseID string) (out *fractalv1.TranscodeTask, err error) {
	err = w.withLease(ctx, workerID, leaseID, func(tx *sql.Tx, h held, c *changes) error {
		if err := w.jobs.endLease(ctx, tx, h, ending{}, c); err != nil {
			return err
		}
		if err := w.refresh(ctx, tx, workerID, c); err != nil {
			return err
		}
		out, err = w.taskOf(ctx, tx, h)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
