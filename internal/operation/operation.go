// Package operation runs long-running operations (spec section 2.15) in the
// background and keeps them in the database, so that a client can follow,
// cancel, list and delete them through /v1/operations.
//
// An operation is a function with typed metadata (its progress) and a typed
// response. A task that has a long method starts one with Start and returns the
// result, the Operation message, to its caller:
//
//	op, err := operation.Start(r.Context(), runner, p.UserID,
//		&fractalv1.ScanLibraryMetadata{LibraryId: id},
//		func(ctx context.Context, op *operation.Op[*fractalv1.ScanLibraryMetadata]) (*fractalv1.ScanLibraryMetadata, error) {
//			for _, file := range files {
//				if err := ctx.Err(); err != nil {
//					return nil, err
//				}
//				scan(file)
//				op.Update(func(m *fractalv1.ScanLibraryMetadata) { m.FilesProcessed++ })
//			}
//			return op.Metadata(), nil
//		})
//
// The function must watch ctx and return soon after it is done: a cancel, and a
// shutdown, are signalled only through it. Its ctx carries nothing of the
// request that started it. A function that needs the caller captures what it
// needs when it is started.
//
// # Lifecycle
//
// At most Options.MaxConcurrent operations run at once; the others wait in start
// order. An operation ends once, as done with a response, or done with an error
// (a google.rpc.Status). Operations are never resumed: one that is unfinished
// when the server stops, gracefully or by a crash, is ended as ABORTED by the
// next Open. Finished operations are deleted after Options.Retention.
//
// Every write that ends an operation is guarded by "done = 0", so whichever of
// the function, a cancel, Close and a later Open comes first decides the result.
package operation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/store"
)

// Defaults of Options.
const (
	DefaultMaxConcurrent    = 4
	DefaultProgressInterval = time.Second
	DefaultRetention        = 7 * 24 * time.Hour
)

// InterruptedMessage is the message of an operation that a stop cut short.
const InterruptedMessage = "The server restarted before the operation finished. Start it again."

// How an operation ends, other than by its function's error.
var (
	errCancelled = errors.New("operation cancelled")
	errShutdown  = errors.New("server shutting down")
)

func interrupted() *statuspb.Status {
	return &statuspb.Status{Code: int32(code.Code_ABORTED), Message: InterruptedMessage}
}

func cancelled() *statuspb.Status {
	return &statuspb.Status{Code: int32(code.Code_CANCELLED), Message: "The operation was cancelled."}
}

// Options configures a Runner.
type Options struct {
	Log           *slog.Logger     // nil discards
	Now           func() time.Time // nil = time.Now; tests inject a clock
	MaxConcurrent int              // operations running at once; 0 = DefaultMaxConcurrent
	// ProgressInterval is the least time between two writes of an operation's
	// metadata while it runs. 0 = DefaultProgressInterval; negative writes every
	// update (tests). It is measured on the real clock, never on Now.
	ProgressInterval time.Duration
	Retention        time.Duration // how long a finished operation is kept; 0 = DefaultRetention
}

type state int

const (
	stateNew state = iota
	stateOpen
	stateClosed
)

// Runner runs operations and answers for them.
type Runner struct {
	db   *store.DB
	log  *slog.Logger
	now  func() time.Time
	opts Options // defaults filled in

	wg      sync.WaitGroup
	stop    chan struct{} // closed by Close, to end the janitor
	janitor sync.WaitGroup

	mu      sync.Mutex // guards what follows
	state   state
	active  map[string]*run // every operation of this process that is not finished
	queue   []*run          // those waiting for a slot, in start order
	running int
}

// New returns a Runner. Open it once the database is migrated.
func New(db *store.DB, opts Options) *Runner {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MaxConcurrent <= 0 {
		opts.MaxConcurrent = DefaultMaxConcurrent
	}
	if opts.ProgressInterval == 0 {
		opts.ProgressInterval = DefaultProgressInterval
	}
	if opts.Retention <= 0 {
		opts.Retention = DefaultRetention
	}
	return &Runner{
		db: db, log: opts.Log, now: opts.Now, opts: opts,
		stop:   make(chan struct{}),
		active: map[string]*run{},
	}
}

// Open is called once the database is migrated. It ends every unfinished
// operation as interrupted, deletes expired ones, and starts the hourly
// retention sweep. Start is UNAVAILABLE until Open returns, so the sweep cannot
// catch an operation of this process.
func (r *Runner) Open(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state != stateNew {
		return errors.New("operation: Open called twice, or after Close")
	}
	n, err := r.interruptAll(ctx)
	if err != nil {
		return fmt.Errorf("ending interrupted operations: %w", err)
	}
	if n > 0 {
		r.log.Warn("operations interrupted by the last stop", "count", n)
	}
	if err := r.deleteExpired(ctx); err != nil {
		return fmt.Errorf("deleting expired operations: %w", err)
	}
	r.state = stateOpen
	r.janitor.Go(r.janitorLoop)
	return nil
}

// Close refuses new operations, cancels the running and queued ones, waits for
// them until ctx ends, then ends any that are still unfinished as interrupted.
// It is safe to call twice. Without Open it only marks the Runner closed and
// does not touch the database.
func (r *Runner) Close(ctx context.Context) error {
	r.mu.Lock()
	if r.state == stateClosed {
		r.mu.Unlock()
		return nil
	}
	opened := r.state == stateOpen
	r.state = stateClosed
	if !opened {
		// Never opened: it owns no operations, and the database may be one this
		// server refused to use, so leave it alone.
		r.mu.Unlock()
		close(r.stop)
		return nil
	}
	queued := r.queue
	r.queue = nil
	for _, run := range r.active {
		run.cancel(errShutdown)
	}
	r.mu.Unlock()

	close(r.stop)
	for _, run := range queued {
		r.finish(run, interrupted(), nil)
	}
	r.janitor.Wait()

	drained := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(drained)
	}()
	select {
	case <-drained:
	case <-ctx.Done():
	}

	// A function that ignored its ctx is recorded now. Its late result finds
	// the operation done and changes nothing.
	sweepCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if _, err := r.interruptAll(sweepCtx); err != nil {
		return fmt.Errorf("ending unfinished operations: %w", err)
	}
	return nil
}

const writeTimeout = 10 * time.Second

// Active is how many operations of this process are running or waiting to.
func (r *Runner) Active() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.active)
}

// interruptAll ends every unfinished operation as interrupted and returns how
// many there were.
func (r *Runner) interruptAll(ctx context.Context) (int64, error) {
	return r.end(ctx, "", interrupted())
}

// end ends the unfinished operation id, or every unfinished one if id is "",
// with an error. It returns how many it ended.
func (r *Runner) end(ctx context.Context, id string, st *statuspb.Status) (n int64, err error) {
	blob, err := proto.Marshal(st)
	if err != nil {
		return 0, err
	}
	now := r.now().UnixMicro()
	query := "UPDATE operations SET done = 1, error = ?, update_time = ?, end_time = ? WHERE done = 0"
	args := []any{blob, now, now}
	if id != "" {
		query += " AND id = ?"
		args = append(args, id)
	}
	err = r.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

func (r *Runner) deleteExpired(ctx context.Context) error {
	cutoff := r.now().Add(-r.opts.Retention).UnixMicro()
	return r.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM operations WHERE done = 1 AND end_time < ?", cutoff)
		return err
	})
}

func (r *Runner) janitorLoop() {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-tick.C:
		}
		ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
		if err := r.deleteExpired(ctx); err != nil {
			r.log.Warn("deleting expired operations", "error", err)
		}
		cancel()
	}
}

// statusFrom turns a function's error into the status that is stored. The cause
// of an internal error is logged and not stored.
func (r *Runner) statusFrom(id string, err error) *statuspb.Status {
	e := apierr.From(err)
	if e.Code == code.Code_INTERNAL {
		r.log.Error("operation failed", "operation", id, "error", err)
		return &statuspb.Status{Code: int32(code.Code_INTERNAL), Message: "internal error"}
	}
	st := &statuspb.Status{Code: int32(e.Code), Message: e.Message}
	for _, d := range e.Details {
		if a, err := anyOf(d); err == nil {
			st.Details = append(st.Details, a)
		}
	}
	return st
}
