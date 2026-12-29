package operation

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Func is the work of an operation. It must return soon after ctx is done.
type Func[M, R proto.Message] func(ctx context.Context, op *Op[M]) (R, error)

// Op is a running operation, as its function sees it.
type Op[M proto.Message] struct{ run *run }

// ID returns the operation's ID.
func (o *Op[M]) ID() string { return o.run.id }

// Update changes the metadata and schedules it to be written, at most once per
// Options.ProgressInterval. The newest value is always written in the end.
func (o *Op[M]) Update(change func(m M)) {
	o.run.update(func(m proto.Message) { change(m.(M)) })
}

// Metadata returns a copy of the current metadata.
func (o *Op[M]) Metadata() M {
	return o.run.metadata().(M)
}

// run is one operation of this process.
type run struct {
	r      *Runner
	id     string
	ctx    context.Context
	cancel context.CancelCauseFunc
	fn     func(ctx context.Context) (proto.Message, error)
	// finished is closed once the result has been written.
	finished chan struct{}
	started  time.Time

	// writeMu is held from marshalling the metadata to the end of its write, so
	// that an older snapshot can never be written after a newer one.
	writeMu sync.Mutex

	mu        sync.Mutex // guards what follows
	meta      proto.Message
	lastWrite time.Time // on the real clock; zero until the first progress write
	timer     *time.Timer
	closed    bool // the result is being written: no more progress
}

func (u *run) metadata() proto.Message {
	u.mu.Lock()
	defer u.mu.Unlock()
	return proto.Clone(u.meta)
}

func (u *run) update(change func(proto.Message)) {
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	change(u.meta)
	interval := u.r.opts.ProgressInterval
	var wait time.Duration
	if interval > 0 && !u.lastWrite.IsZero() {
		wait = interval - time.Since(u.lastWrite)
	}
	if wait > 0 {
		if u.timer == nil {
			u.timer = time.AfterFunc(wait, u.flush)
		}
		u.mu.Unlock()
		return
	}
	u.mu.Unlock()
	u.flush()
}

// flush writes the newest metadata.
func (u *run) flush() {
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return
	}
	if u.timer != nil {
		u.timer.Stop()
		u.timer = nil
	}
	blob, err := marshalAny(u.meta)
	u.lastWrite = time.Now()
	u.mu.Unlock()
	if err != nil {
		u.r.log.Warn("encoding operation metadata", "operation", u.id, "error", err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), writeTimeout)
	defer cancel()
	err = u.r.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE operations SET metadata = ?, update_time = ? WHERE id = ? AND done = 0",
			blob, u.r.now().UnixMicro(), u.id)
		return err
	})
	if err != nil {
		u.r.log.Log(ctx, u.r.writeFailureLevel(), "writing operation progress", "operation", u.id, "error", err)
	}
}

func marshalAny(m proto.Message) ([]byte, error) {
	a, err := anypb.New(m)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(a)
}

func anyOf(m proto.Message) (*anypb.Any, error) { return anypb.New(m) }

// Start inserts the operation with its initial metadata and runs fn in the
// background once a slot is free. owner is the starting user's ID, or "" for
// the server. ctx is used only for the insert: the operation outlives the
// request. Start returns the operation as stored, for the starting method to
// return. It is UNAVAILABLE before Open and after Close.
func Start[M, R proto.Message](ctx context.Context, r *Runner, owner string, metadata M, fn Func[M, R]) (*fractalv1.Operation, error) {
	return r.start(ctx, owner, proto.Clone(metadata), func(u *run) func(context.Context) (proto.Message, error) {
		op := &Op[M]{run: u}
		return func(ctx context.Context) (proto.Message, error) {
			resp, err := fn(ctx, op)
			return resp, err
		}
	})
}

func (r *Runner) start(ctx context.Context, owner string, meta proto.Message,
	bind func(*run) func(context.Context) (proto.Message, error),
) (*fractalv1.Operation, error) {
	packed, err := anypb.New(meta)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	blob, err := proto.Marshal(packed)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	switch r.state {
	case stateNew:
		return nil, apierr.New(code.Code_UNAVAILABLE, "the server is starting")
	case stateClosed:
		return nil, apierr.New(code.Code_UNAVAILABLE, "the server is shutting down")
	}

	id := store.NewID(store.PrefixOperation)
	now := r.now().UnixMicro()
	var ownerArg any
	if owner != "" {
		ownerArg = owner
	}
	err = r.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO operations (id, user_id, metadata, create_time, update_time) VALUES (?, ?, ?, ?, ?)",
			id, ownerArg, blob, now, now)
		return err
	})
	if err != nil {
		if store.IsForeignKeyViolation(err) {
			return nil, apierr.NotFound("user %q not found", owner)
		}
		return nil, apierr.Internal(err)
	}

	u := &run{r: r, id: id, finished: make(chan struct{}), meta: meta, started: time.Now()}
	u.ctx, u.cancel = context.WithCancelCause(context.Background())
	u.fn = bind(u)
	r.active[id] = u
	r.queue = append(r.queue, u)
	r.dispatchLocked()
	r.log.Debug("operation started", "operation", id, "metadata", meta.ProtoReflect().Descriptor().FullName())

	return &fractalv1.Operation{Id: id, Metadata: packed}, nil
}

// dispatchLocked starts queued operations while there are free slots. The
// caller holds r.mu. Start order is decided here, under the lock, whatever the
// scheduler does with the goroutines.
func (r *Runner) dispatchLocked() {
	for r.running < r.opts.MaxConcurrent && len(r.queue) > 0 {
		u := r.queue[0]
		r.queue[0] = nil
		r.queue = r.queue[1:]
		r.running++
		r.wg.Go(func() { r.execute(u) })
	}
}

// execute runs the function of u and records how it ended.
func (r *Runner) execute(u *run) {
	resp, err := r.call(u)
	cause := context.Cause(u.ctx)

	// The slot is free before the result is written.
	r.mu.Lock()
	r.running--
	r.dispatchLocked()
	r.mu.Unlock()

	var st *statuspb.Status
	var response *anypb.Any
	switch {
	case err != nil && errors.Is(cause, errCancelled):
		st = cancelled()
	case err != nil && errors.Is(cause, errShutdown):
		st = interrupted()
	case err != nil:
		st = r.statusFrom(u.id, err)
	default:
		// A function that finishes despite a cancel keeps its result.
		if resp == nil || !resp.ProtoReflect().IsValid() {
			resp = &emptypb.Empty{}
		}
		if response, err = anypb.New(resp); err != nil {
			st = r.statusFrom(u.id, err)
		}
	}
	r.finish(u, st, response)
}

// call runs the function, turning a panic into an error.
func (r *Runner) call(u *run) (resp proto.Message, err error) {
	defer func() {
		if p := recover(); p != nil {
			r.log.Error("operation panicked", "operation", u.id, "panic", p, "stack", string(debug.Stack()))
			resp, err = nil, apierr.Internal(fmt.Errorf("panic: %v", p))
		}
	}()
	return u.fn(u.ctx)
}

// finish records the result of u, once: a result already recorded by another
// path, such as Close, stands. It is the one way a run ends. Exactly one of st
// and response is set.
func (r *Runner) finish(u *run, st *statuspb.Status, response *anypb.Any) {
	u.writeMu.Lock()
	u.mu.Lock()
	u.closed = true
	if u.timer != nil {
		u.timer.Stop()
		u.timer = nil
	}
	meta, merr := marshalAny(u.meta)
	u.mu.Unlock()

	err := merr
	var errBlob, respBlob []byte
	if err == nil && st != nil {
		errBlob, err = proto.Marshal(st)
	}
	if err == nil && response != nil {
		respBlob, err = proto.Marshal(response)
	}
	var written bool
	if err == nil {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(u.ctx), writeTimeout)
		now := r.now().UnixMicro()
		err = r.db.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx,
				"UPDATE operations SET done = 1, metadata = ?, error = ?, response = ?, update_time = ?, end_time = ? WHERE id = ? AND done = 0",
				meta, errBlob, respBlob, now, now, u.id)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			written = n > 0
			return err
		})
		cancel()
	}
	u.writeMu.Unlock()
	if err != nil {
		r.log.Log(context.Background(), r.writeFailureLevel(), "recording the result of an operation", "operation", u.id, "error", err)
	} else if written {
		c := code.Code_OK
		if st != nil {
			c = code.Code(st.Code)
		}
		r.log.Info("operation finished", "operation", u.id,
			"metadata", u.meta.ProtoReflect().Descriptor().FullName(),
			"duration", time.Since(u.started).Round(time.Millisecond), "code", c)
	}

	r.mu.Lock()
	delete(r.active, u.id)
	r.mu.Unlock()
	u.cancel(errShutdown) // frees the context; the cause was read already
	close(u.finished)
}

// writeFailureLevel is Debug once the runner is closed, because a function that
// outlived Close may write to a closed database; Warn otherwise.
func (r *Runner) writeFailureLevel() slog.Level {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == stateClosed {
		return slog.LevelDebug
	}
	return slog.LevelWarn
}
