package transcode

import (
	"context"
	"database/sql"

	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func (j *Jobs) write(ctx context.Context, fn func(*sql.Tx, *changes) error) error {
	var c changes
	err := j.db.Write(ctx, func(tx *sql.Tx) error {
		c = changes{}
		return fn(tx, &c)
	})
	if err != nil {
		return internalUnlessAPI(err)
	}
	j.publish(ctx, &c)
	return nil
}

func wrongState(subject string, state interface{ String() string }, description string) error {
	return apierr.FailedPrecondition(description, &errdetails.PreconditionFailure_Violation{
		Type: "WRONG_STATE", Subject: subject, Description: "it is " + state.String(),
	})
}

// Update changes a queued job. change applies the request to it and returns an
// error for a field that cannot change; only priority is kept.
func (j *Jobs) Update(ctx context.Context, v catalog.Viewer, id string, change func(cur *fractalv1.TranscodeJob) error,
) (out *fractalv1.TranscodeJob, err error) {
	err = j.write(ctx, func(tx *sql.Tx, c *changes) error {
		cur, err := readJob(ctx, tx, v, id)
		if err != nil {
			return err
		}
		before := cur.Priority
		if err := change(cur); err != nil {
			return err
		}
		out = cur
		if cur.Priority == before {
			return nil
		}
		if cur.State != fractalv1.TranscodeJob_QUEUED {
			return wrongState(id, cur.State, "only a queued job can change")
		}
		if cur.Priority < -100 || cur.Priority > 100 {
			return apierr.InvalidField("transcodeJob.priority", "must be -100 to 100")
		}
		if _, err := tx.ExecContext(ctx, "UPDATE transcode_jobs SET priority = ?, update_time = ? WHERE id = ?",
			cur.Priority, j.now().UnixMicro(), id); err != nil {
			return err
		}
		c.job(id, fractalv1.Event_RESOURCE_UPDATED)
		out, err = readJob(ctx, tx, v, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// remove deletes a job and its tasks. A worker that holds a lease loses it.
func (j *Jobs) remove(ctx context.Context, tx *sql.Tx, id string, c *changes) error {
	var itemID, libraryID string
	if err := tx.QueryRowContext(ctx, "SELECT item_id, library_id FROM transcode_jobs WHERE id = ?", id).Scan(&itemID, &libraryID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM transcode_jobs WHERE id = ?", id); err != nil {
		return err
	}
	c.deleted = append(c.deleted, deletedJob{id, libraryID})
	return refreshPlayback(ctx, tx, itemID, c)
}

// Delete removes a job, whatever its state.
func (j *Jobs) Delete(ctx context.Context, v catalog.Viewer, id string) error {
	return j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if _, err := readJob(ctx, tx, v, id); err != nil {
			return err
		}
		return j.remove(ctx, tx, id, c)
	})
}

// Purge deletes the finished jobs that match cond, from JobListSchema, and
// returns how many.
func (j *Jobs) Purge(ctx context.Context, v catalog.Viewer, cond filter.SQL, validateOnly bool) (count int, err error) {
	where := filter.And(filter.SQL{Text: "j.state IN (3, 4, 5)"}, v.Libraries("j.library_id"), cond)
	err = j.write(ctx, func(tx *sql.Tx, c *changes) error {
		ids, err := column[string](ctx, tx, "SELECT j.id FROM transcode_jobs j WHERE "+where.Text, where.Args...)
		if err != nil {
			return err
		}
		count = len(ids)
		if validateOnly {
			return nil
		}
		for _, id := range ids {
			if err := j.remove(ctx, tx, id, c); err != nil {
				return err
			}
		}
		return nil
	})
	return count, err
}

// setTasks puts the tasks that a condition selects in a state, ending any
// lease, and notes them.
func (j *Jobs) setTasks(ctx context.Context, tx *sql.Tx, c *changes, state fractalv1.TranscodeTask_State, where string, args ...any) error {
	ids, err := column[string](ctx, tx, "SELECT id FROM transcode_tasks WHERE "+where, args...)
	if err != nil {
		return err
	}
	now := j.now().UnixMicro()
	for _, id := range ids {
		if state == fractalv1.TranscodeTask_QUEUED {
			// As new, but for its place in the queue.
			_, err = tx.ExecContext(ctx, `UPDATE transcode_tasks SET state = ?, attempt_count = 0, error = NULL, progress = '{}',
				progress_percent = 0, result = '{}', assigned_worker_id = '', lease_id = '', lease_expire_time = NULL,
				dispatch_tier = 0, start_time = NULL, end_time = NULL, update_time = ? WHERE id = ?`, int32(state), now, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE transcode_tasks SET state = ?, lease_id = '', lease_expire_time = NULL,
				end_time = ?, update_time = ? WHERE id = ?`, int32(state), now, now, id)
		}
		if err != nil {
			return err
		}
		c.tasks = append(c.tasks, id)
	}
	return nil
}

// Cancel stops what has not finished of a job. Cancelling a cancelled job does
// nothing.
func (j *Jobs) Cancel(ctx context.Context, v catalog.Viewer, id string) (out *fractalv1.TranscodeJob, err error) {
	err = j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if out, err = readJob(ctx, tx, v, id); err != nil {
			return err
		}
		switch out.State {
		case fractalv1.TranscodeJob_CANCELLED:
			return nil
		case fractalv1.TranscodeJob_QUEUED, fractalv1.TranscodeJob_RUNNING:
		default:
			return wrongState(id, out.State, "the job has finished")
		}
		if err := j.setTasks(ctx, tx, c, fractalv1.TranscodeTask_CANCELLED, "job_id = ? AND state IN (1, 2, 3)", id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE transcode_jobs SET cancelled = 1 WHERE id = ?", id); err != nil {
			return err
		}
		if err := j.recompute(ctx, tx, id, c); err != nil {
			return err
		}
		out, err = readJob(ctx, tx, v, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// requeue takes a job back into the queue after some of its tasks were.
func (j *Jobs) requeue(ctx context.Context, tx *sql.Tx, c *changes, id string) error {
	if _, err := tx.ExecContext(ctx, "UPDATE transcode_jobs SET cancelled = 0, start_time = NULL WHERE id = ?", id); err != nil {
		return err
	}
	return j.recompute(ctx, tx, id, c)
}

// Retry queues the failed and cancelled tasks of a failed or cancelled job
// again.
func (j *Jobs) Retry(ctx context.Context, v catalog.Viewer, id string) (out *fractalv1.TranscodeJob, err error) {
	err = j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if out, err = readJob(ctx, tx, v, id); err != nil {
			return err
		}
		if out.State != fractalv1.TranscodeJob_FAILED && out.State != fractalv1.TranscodeJob_CANCELLED {
			return wrongState(id, out.State, "only a failed or cancelled job can be retried")
		}
		if err := j.setTasks(ctx, tx, c, fractalv1.TranscodeTask_QUEUED, "job_id = ? AND state IN (5, 6)", id); err != nil {
			return err
		}
		if err := j.requeue(ctx, tx, c, id); err != nil {
			return err
		}
		out, err = readJob(ctx, tx, v, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// CancelTask stops one task. Cancelling a cancelled task does nothing.
func (j *Jobs) CancelTask(ctx context.Context, v catalog.Viewer, jobID, id string) (out *fractalv1.TranscodeTask, err error) {
	err = j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if out, err = j.readTask(ctx, tx, v, jobID, id); err != nil {
			return err
		}
		switch out.State {
		case fractalv1.TranscodeTask_CANCELLED:
			return nil
		case fractalv1.TranscodeTask_QUEUED, fractalv1.TranscodeTask_LEASED, fractalv1.TranscodeTask_RUNNING:
		default:
			return wrongState(id, out.State, "the task has finished")
		}
		if err := j.setTasks(ctx, tx, c, fractalv1.TranscodeTask_CANCELLED, "id = ?", id); err != nil {
			return err
		}
		if err := j.recompute(ctx, tx, jobID, c); err != nil {
			return err
		}
		if out, err = j.readTask(ctx, tx, v, jobID, id); err != nil {
			return err
		}
		return j.explain(ctx, tx, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// RetryTask queues one failed or cancelled task again.
func (j *Jobs) RetryTask(ctx context.Context, v catalog.Viewer, jobID, id string) (out *fractalv1.TranscodeTask, err error) {
	err = j.write(ctx, func(tx *sql.Tx, c *changes) error {
		if out, err = j.readTask(ctx, tx, v, jobID, id); err != nil {
			return err
		}
		if out.State != fractalv1.TranscodeTask_FAILED && out.State != fractalv1.TranscodeTask_CANCELLED {
			return wrongState(id, out.State, "only a failed or cancelled task can be retried")
		}
		if err := j.setTasks(ctx, tx, c, fractalv1.TranscodeTask_QUEUED, "id = ?", id); err != nil {
			return err
		}
		if err := j.requeue(ctx, tx, c, jobID); err != nil {
			return err
		}
		if out, err = j.readTask(ctx, tx, v, jobID, id); err != nil {
			return err
		}
		return j.explain(ctx, tx, out)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
