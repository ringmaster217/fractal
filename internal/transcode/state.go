package transcode

// A job's state is that of its tasks (spec section 8.2). Every change to a task
// is followed, in the same transaction, by recompute; what is to be announced
// is collected in changes and published after the commit.

import (
	"context"
	"database/sql"
	"slices"

	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

type changes struct {
	jobs    map[string]fractalv1.Event_Type
	tasks   []string
	deleted []deletedJob
	items   []string // whose playback information changed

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

// refreshPlayback keeps PlaybackInfo.state of an item: TRANSCODING while a
// worker has one of its renditions. Task 21 of plan.md adds what the finished
// renditions say.
func refreshPlayback(ctx context.Context, tx *sql.Tx, itemID string, c *changes) error {
	busy, err := exists(ctx, tx, `SELECT 1 FROM transcode_tasks t JOIN transcode_jobs j ON j.id = t.job_id
		WHERE j.item_id = ? AND t.type IN (1, 3) AND t.state IN (2, 3)`, itemID)
	if err != nil {
		return err
	}
	state := fractalv1.PlaybackInfo_NOT_TRANSCODED
	if busy {
		state = fractalv1.PlaybackInfo_TRANSCODING
	}
	res, err := tx.ExecContext(ctx, "UPDATE items SET playback_state = ? WHERE id = ? AND playback_state != ?",
		int32(state), itemID, int32(state))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n > 0 && !slices.Contains(c.items, itemID) {
		c.items = append(c.items, itemID)
	}
	return nil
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
		task, err := readTask(ctx, j.db.Reader(), catalog.Viewer{}, jobID, id)
		if err != nil || j.explain(ctx, j.db.Reader(), task) != nil {
			continue
		}
		j.events.Publish(events.Event{
			Topics: []string{events.TranscodeJobTopic(jobID), events.TopicTranscodeTasks}, Type: fractalv1.Event_RESOURCE_UPDATED,
			ResourceType: "TranscodeTask", ResourceID: id, LibraryID: libraryID, Payload: task,
		})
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

// ItemsDeleting is a catalog.DeletingFunc: the jobs of an item go with it.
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
	return func(ctx context.Context) { j.publish(ctx, c) }, rows.Err()
}
