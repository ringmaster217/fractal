package transcode

// A job's state is that of its tasks (spec section 8.2). Every change to a task
// is followed, in the same transaction, by recompute; what is to be announced
// is collected in changes and published after the commit.

import (
	"context"
	"database/sql"

	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

type changes struct {
	jobs    map[string]fractalv1.Event_Type
	tasks   []string
	deleted []deletedJob
	items   []string // whose playback information changed
	// progress lists the tasks that are further along and nothing else, which
	// is told as a sample and not as a change.
	progress []string

	workers map[string]fractalv1.Event_Type
	pools   map[string]fractalv1.Event_Type

	quiet bool // only progress changed: nothing new to give a worker
}

func note(m *map[string]fractalv1.Event_Type, id string, typ fractalv1.Event_Type) {
	if *m == nil {
		*m = map[string]fractalv1.Event_Type{}
	}
	if (*m)[id] != fractalv1.Event_RESOURCE_CREATED || typ == fractalv1.Event_RESOURCE_DELETED {
		(*m)[id] = typ
	}
}

func (c *changes) worker(id string, typ fractalv1.Event_Type) { note(&c.workers, id, typ) }
func (c *changes) pool(id string, typ fractalv1.Event_Type)   { note(&c.pools, id, typ) }

type deletedJob struct{ id, libraryID string }

func (c *changes) job(id string, typ fractalv1.Event_Type) {
	if c.jobs == nil {
		c.jobs = map[string]fractalv1.Event_Type{}
	}
	if c.jobs[id] != fractalv1.Event_RESOURCE_CREATED {
		c.jobs[id] = typ
	}
}

// recompute writes what follows from the tasks of a job.
func (j *Jobs) recompute(ctx context.Context, tx *sql.Tx, jobID string, c *changes) error {
	rows, err := tx.QueryContext(ctx, "SELECT state, progress_percent, error FROM transcode_tasks WHERE job_id = ? ORDER BY position", jobID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var (
		count    = map[fractalv1.TranscodeTask_State]int{}
		total    int
		progress int
		failure  []byte
	)
	for rows.Next() {
		var (
			state   int32
			percent int
			taskErr []byte
		)
		if err := rows.Scan(&state, &percent, &taskErr); err != nil {
			return err
		}
		s := fractalv1.TranscodeTask_State(state)
		count[s]++
		total++
		switch s {
		case fractalv1.TranscodeTask_SKIPPED:
		case fractalv1.TranscodeTask_SUCCEEDED:
			progress += 100
		default:
			progress += percent
		}
		if s == fractalv1.TranscodeTask_FAILED && failure == nil {
			failure = taskErr
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var (
		cancelled bool
		started   sql.NullInt64
		itemID    string
	)
	if err := tx.QueryRowContext(ctx, "SELECT cancelled, start_time, item_id FROM transcode_jobs WHERE id = ?", jobID).
		Scan(&cancelled, &started, &itemID); err != nil {
		return err
	}
	now := j.now().UnixMicro()
	leased := count[fractalv1.TranscodeTask_LEASED] + count[fractalv1.TranscodeTask_RUNNING]
	open := count[fractalv1.TranscodeTask_QUEUED] + leased
	if leased > 0 && !started.Valid {
		started = sql.NullInt64{Int64: now, Valid: true}
	}
	var state fractalv1.TranscodeJob_State
	switch {
	case cancelled:
		state = fractalv1.TranscodeJob_CANCELLED
	case open > 0 && started.Valid:
		state = fractalv1.TranscodeJob_RUNNING
	case open > 0:
		state = fractalv1.TranscodeJob_QUEUED
	case count[fractalv1.TranscodeTask_FAILED] > 0:
		state = fractalv1.TranscodeJob_FAILED
	case count[fractalv1.TranscodeTask_CANCELLED] > 0:
		state = fractalv1.TranscodeJob_CANCELLED
	default:
		state = fractalv1.TranscodeJob_SUCCEEDED
	}
	var ended sql.NullInt64
	if state != fractalv1.TranscodeJob_QUEUED && state != fractalv1.TranscodeJob_RUNNING {
		ended = sql.NullInt64{Int64: now, Valid: true}
	}
	if state != fractalv1.TranscodeJob_FAILED {
		failure = nil
	}
	percent := 100
	if work := total - count[fractalv1.TranscodeTask_SKIPPED]; work > 0 {
		percent = progress / work
	}
	if _, err := tx.ExecContext(ctx, `UPDATE transcode_jobs SET state = ?, progress_percent = ?, task_count = ?, succeeded_count = ?,
		failed_count = ?, skipped_count = ?, error = ?, start_time = ?, end_time = coalesce(CASE WHEN ? IS NOT NULL THEN end_time END, ?),
		update_time = ? WHERE id = ?`,
		int32(state), percent, total, count[fractalv1.TranscodeTask_SUCCEEDED], count[fractalv1.TranscodeTask_FAILED],
		count[fractalv1.TranscodeTask_SKIPPED], failure, started, ended, ended, now, jobID); err != nil {
		return err
	}
	c.job(jobID, fractalv1.Event_RESOURCE_UPDATED)
	return refreshPlayback(ctx, tx, itemID, c)
}

// publish announces what a committed transaction changed.
func (j *Jobs) publish(ctx context.Context, c *changes) {
	ctx = context.WithoutCancel(ctx)
	if !c.quiet && len(c.jobs)+len(c.tasks)+len(c.workers)+len(c.deleted) > 0 {
		j.notify()
	}
	if len(c.items) > 0 && j.itemsChanged != nil {
		j.itemsChanged(ctx, c.items)
	}
	if j.events == nil {
		return
	}
	for _, d := range c.deleted {
		j.events.Publish(events.Event{
			Topics: []string{events.TranscodeJobTopic(d.id), events.TopicTranscodeJobs}, Type: fractalv1.Event_RESOURCE_DELETED,
			ResourceType: "TranscodeJob", ResourceID: d.id, LibraryID: d.libraryID, Payload: &fractalv1.ResourceDeletedPayload{Id: d.id},
		})
	}
	for _, id := range c.tasks {
		var jobID, libraryID string
		if err := j.db.Reader().QueryRowContext(ctx, "SELECT t.job_id, j.library_id FROM "+taskTables+" WHERE t.id = ?", id).
			Scan(&jobID, &libraryID); err != nil {
			continue // deleted meanwhile
		}
		task, err := j.readTask(ctx, j.db.Reader(), catalog.Viewer{}, jobID, id)
		if err != nil || j.explain(ctx, j.db.Reader(), task) != nil {
			continue
		}
		j.events.Publish(events.Event{
			Topics: []string{events.TranscodeJobTopic(jobID), events.TopicTranscodeTasks}, Type: fractalv1.Event_RESOURCE_UPDATED,
			ResourceType: "TranscodeTask", ResourceID: id, LibraryID: libraryID, Payload: task,
		})
	}
	for _, id := range c.progress {
		j.publishProgress(ctx, id)
	}
	for id, typ := range c.jobs {
		var libraryID string
		if err := j.db.Reader().QueryRowContext(ctx, "SELECT library_id FROM transcode_jobs WHERE id = ?", id).Scan(&libraryID); err != nil {
			continue
		}
		job, err := readJob(ctx, j.db.Reader(), catalog.Viewer{}, id)
		if err != nil {
			continue
		}
		j.events.Publish(events.Event{
			Topics: []string{events.TranscodeJobTopic(id), events.TopicTranscodeJobs}, Type: typ,
			ResourceType: "TranscodeJob", ResourceID: id, LibraryID: libraryID, Payload: job,
		})
	}
}

// publishProgress tells a job's topic how far one of its tasks has got (spec
// sections 11.4 and 11.5). The events are coalesced, and lost ones are not
// sent again.
func (j *Jobs) publishProgress(ctx context.Context, taskID string) {
	var jobID, libraryID string
	var percent int32
	if err := j.db.Reader().QueryRowContext(ctx,
		"SELECT t.job_id, j.library_id, j.progress_percent FROM "+taskTables+" WHERE t.id = ?", taskID).
		Scan(&jobID, &libraryID, &percent); err != nil {
		return // deleted meanwhile
	}
	task, err := j.readTask(ctx, j.db.Reader(), catalog.Viewer{}, jobID, taskID)
	if err != nil {
		return
	}
	j.events.Publish(events.Event{
		Topics: []string{events.TranscodeJobTopic(jobID)}, Type: fractalv1.Event_PROGRESS,
		ResourceType: "TranscodeTask", ResourceID: taskID, LibraryID: libraryID,
		Payload: &fractalv1.TaskProgressPayload{
			JobId: jobID, TaskId: taskID, TaskType: task.Type, State: task.State, WorkerId: task.AssignedWorkerId,
			Progress: task.Progress, JobProgressPercent: percent,
		},
	})
}
