package operation

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Scope says which operations a caller may see: all of them, or those UserID
// started. An operation the server started has no owner and is in All only.
type Scope struct {
	UserID string
	All    bool
}

func (s Scope) condition() filter.SQL {
	if s.All {
		return filter.SQL{}
	}
	return filter.SQL{Text: "o.user_id = ?", Args: []any{s.UserID}}
}

// filterSchema is what a list may filter by: the fields of the JSON.
var filterSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"done": {Column: "o.done", Type: filter.Bool},
	},
	Key: []string{"o.id"},
}

// orderSchema sorts by a field that is not part of the JSON, so it has no
// filterable fields: createTime may not be used in a filter.
var orderSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"createTime": {Column: "o.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"o.id"},
	DefaultOrder: "createTime desc",
}

const columns = "o.id, o.metadata, o.done, o.error, o.response"

func scan(sc store.Scanner) (*fractalv1.Operation, error) {
	var op fractalv1.Operation
	var metadata, errBlob, response []byte
	if err := sc.Scan(&op.Id, &metadata, &op.Done, &errBlob, &response); err != nil {
		return nil, err
	}
	op.Metadata = new(anypb.Any)
	if err := proto.Unmarshal(metadata, op.Metadata); err != nil {
		return nil, err
	}
	switch {
	case errBlob != nil:
		st := new(statuspb.Status)
		if err := proto.Unmarshal(errBlob, st); err != nil {
			return nil, err
		}
		op.Result = &fractalv1.Operation_Error{Error: st}
	case response != nil:
		a := new(anypb.Any)
		if err := proto.Unmarshal(response, a); err != nil {
			return nil, err
		}
		op.Result = &fractalv1.Operation_Response{Response: a}
	}
	return &op, nil
}

func internal(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apierr.Internal(err)
}

// Get returns an operation. One that does not exist, or that the scope does not
// include, is NOT_FOUND.
func (r *Runner) Get(ctx context.Context, s Scope, id string) (*fractalv1.Operation, error) {
	return get(ctx, r.db.Reader(), s, id)
}

func get(ctx context.Context, q store.Querier, s Scope, id string) (*fractalv1.Operation, error) {
	query := "SELECT " + columns + " FROM operations o WHERE o.id = ?"
	args := []any{id}
	if c := s.condition(); c.Text != "" {
		query += " AND " + c.Text
		args = append(args, c.Args...)
	}
	op, err := scan(q.QueryRowContext(ctx, query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("operation %q not found", id)
	}
	if err != nil {
		return nil, internal(err)
	}
	return op, nil
}

// List returns a page of the operations in the scope, newest first, and how
// many there are. The filter may use "done".
func (r *Runner) List(ctx context.Context, s Scope, filterExpr string, after filter.Cursor, size int) ([]*fractalv1.Operation, *filter.Cursor, int, error) {
	cond, err := filterSchema.Filter(filterExpr)
	if err != nil {
		return nil, nil, 0, err
	}
	order, err := orderSchema.Order("")
	if err != nil {
		return nil, nil, 0, err
	}
	q := store.Query{
		Select: filter.SQL{Text: columns},
		From:   filter.SQL{Text: "operations o"},
		Where:  []filter.SQL{s.condition(), cond},
		Order:  order,
	}
	var rows []*fractalv1.Operation
	var next *filter.Cursor
	var total int
	err = r.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if rows, next, err = store.Page(ctx, tx, q, after, size, scan); err != nil {
			return err
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		var e *apierr.Error
		if errors.As(err, &e) {
			return nil, nil, 0, err
		}
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}

// Cancel asks an operation to stop. It is best effort: one that finishes first
// keeps its result. Cancelling a finished operation does nothing. A queued
// operation ends at once and its function never runs.
func (r *Runner) Cancel(ctx context.Context, s Scope, id string) error {
	op, err := r.Get(ctx, s, id)
	if err != nil {
		return err
	}
	if op.Done {
		return nil
	}
	r.mu.Lock()
	u := r.active[id]
	if u == nil {
		r.mu.Unlock()
		// Not running in this process: nothing will ever finish it.
		if _, err := r.end(ctx, id, cancelled()); err != nil {
			return internal(err)
		}
		return nil
	}
	if i := slices.Index(r.queue, u); i >= 0 {
		r.queue = slices.Delete(r.queue, i, i+1)
		r.mu.Unlock()
		u.cancel(errCancelled)
		r.finish(u, cancelled(), nil)
		return nil
	}
	u.cancel(errCancelled)
	r.mu.Unlock()
	return nil
}

// Delete removes a finished operation. An unfinished one is
// FAILED_PRECONDITION: cancel it, then delete it once it is done.
func (r *Runner) Delete(ctx context.Context, s Scope, id string) error {
	op, err := r.Get(ctx, s, id)
	if err != nil {
		return err
	}
	if !op.Done {
		return apierr.FailedPrecondition("The operation has not finished; cancel it and delete it once it is done.",
			&errdetails.PreconditionFailure_Violation{
				Type: "OPERATION_NOT_DONE", Subject: id,
				Description: "the operation is still queued or running",
			})
	}
	var n int64
	err = r.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM operations WHERE id = ? AND done = 1", id)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	if err != nil {
		return internal(err)
	}
	if n == 0 { // deleted meanwhile
		return apierr.NotFound("operation %q not found", id)
	}
	return nil
}

// Wait blocks until the operation is no longer running in this process, or ctx
// ends. It returns at once for one that is not running here.
func (r *Runner) Wait(ctx context.Context, id string) error {
	r.mu.Lock()
	u := r.active[id]
	r.mu.Unlock()
	if u == nil {
		return nil
	}
	select {
	case <-u.finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
