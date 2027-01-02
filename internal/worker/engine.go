package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Options configures an Engine.
type Options struct {
	Transport Transport // required
	// Registration is what to register with; its capabilities are those of
	// the handlers' task types.
	Registration *fractalv1.RegisterWorkerRequest // required
	Handlers     Handlers
	Tools        Tools
	Log          *slog.Logger // nil discards
}

// Engine is a worker.
type Engine struct {
	transport    Transport
	registration *fractalv1.RegisterWorkerRequest
	handlers     Handlers
	tools        Tools
	log          *slog.Logger
	// reported is the capabilities the server was last told. register sets
	// it, and the heartbeats of that session then keep it.
	reported *fractalv1.WorkerCapabilities

	mu    sync.Mutex
	tasks map[string]running // by lease
	done  sync.WaitGroup

	finishing  chan struct{} // closed by Finish
	finishOnce sync.Once
}

// running is a task in hand.
type running struct {
	cancel context.CancelCauseFunc
	source string // the source_id of its input
}

// New returns an engine.
func New(opts Options) *Engine {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{
		transport: opts.Transport, registration: opts.Registration, handlers: opts.Handlers, tools: opts.Tools,
		log: log, tasks: map[string]running{}, finishing: make(chan struct{}),
	}
}

// Finish has Run take no more work, finish the tasks it holds, deregister and
// return. It does not wait for that. Cancelling Run's context still stops the
// tasks.
func (e *Engine) Finish() { e.finishOnce.Do(func() { close(e.finishing) }) }

// untilFinishing is ctx, cancelled too once Finish is called.
func (e *Engine) untilFinishing(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-e.finishing:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// Why a running task was stopped.
var (
	errShutdown  = errors.New("the worker is shutting down")
	errLeaseLost = errors.New("the lease is no longer held")
)

var errSessionLost = errors.New("the server no longer knows this session")

const (
	// farewell is how long a stopping worker tries to hand its work back.
	farewell = 15 * time.Second
	// pollPause is the least between two requests for work that gave none.
	pollPause = time.Second
	maxPause  = 30 * time.Second
	// logInterval is how often the log of a running task is sent.
	logInterval = 10 * time.Second
)

// pause waits, unless ctx ends first.
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// Run works until ctx ends, then hands back what it holds and deregisters. It
// returns an error if the server will not have the worker.
func (e *Engine) Run(ctx context.Context) error {
	takeover := e.registration.Takeover
	wanted, stop := e.untilFinishing(ctx)
	defer stop()
	for {
		reg, err := e.register(wanted, takeover)
		switch {
		case errors.Is(err, errShutdown):
			return nil
		case err != nil:
			return err
		}
		// Only the first registration may push another instance aside.
		takeover = false
		if err := e.session(ctx, reg); !errors.Is(err, errSessionLost) {
			return err
		}
		e.log.Warn("the session was lost; registering again")
		if !pause(wanted, pollPause) {
			return nil
		}
	}
}

// capabilities is what the worker can do now: the models in its directory may
// have changed since it was looked at, by a download or by hand.
func (e *Engine) capabilities() *fractalv1.WorkerCapabilities {
	c := proto.CloneOf(e.registration.GetCapabilities())
	if c.GetSupportsTranscription() && e.tools.ModelsDir != "" {
		c.WhisperModels = models(e.tools.ModelsDir)
	}
	return c
}

// register keeps trying while the server cannot be reached or an earlier
// session is still alive. It returns errShutdown if ctx ends.
func (e *Engine) register(ctx context.Context, takeover bool) (*fractalv1.RegisterWorkerResponse, error) {
	req := proto.CloneOf(e.registration)
	req.Takeover = takeover
	req.Capabilities = e.capabilities()
	for wait := pollPause; ; wait = min(2*wait, maxPause) {
		out, err := e.transport.Register(ctx, req)
		switch {
		case ctx.Err() != nil:
			return nil, errShutdown
		case err == nil:
			e.log.Info("registered", "worker_id", out.Worker.GetId())
			e.reported = req.Capabilities
			return out, nil
		case !transient(err) && codeOf(err) != code.Code_ALREADY_EXISTS:
			return nil, fmt.Errorf("registering: %w", err)
		}
		e.log.Warn("registering", "error", err, "retry_in", wait)
		if !pause(ctx, wait) {
			return nil, errShutdown
		}
	}
}

// session works under one registration.
func (e *Engine) session(ctx context.Context, reg *fractalv1.RegisterWorkerResponse) error {
	sctx, lose := context.WithCancelCause(ctx)
	defer lose(nil)
	// Heartbeats go on while the work is being handed back.
	beat, stopBeat := context.WithCancel(context.WithoutCancel(ctx))
	var beating sync.WaitGroup
	beating.Go(func() { e.heartbeats(beat, reg, lose) })
	defer func() { stopBeat(); beating.Wait() }()

	leaseTerm := reg.LeaseDuration.AsDuration()
	// Finish ends the asking for work, and nothing else.
	asking, stopAsking := e.untilFinishing(sctx)
	defer stopAsking()
	if len(e.handlers) == 0 {
		<-asking.Done() // nothing to ask for: an empty list would ask for anything
	}
	for asking.Err() == nil {
		started := time.Now()
		out, err := e.transport.Lease(asking, &fractalv1.LeaseTaskRequest{
			MaxTasks: 1, Wait: durationpb.New(reg.LeasePollTimeout.AsDuration()),
			AcceptTypes: slices.Sorted(maps.Keys(e.handlers)),
			// A task just started may not have asked for its source yet.
			HeldSourceIds: e.sources(),
		})
		switch {
		case asking.Err() != nil:
		case codeOf(err) == code.Code_UNAUTHENTICATED:
			lose(errSessionLost)
		case err != nil:
			e.log.Warn("asking for work", "error", err)
			pause(asking, pollPause)
		case len(out.Leases) == 0:
			pause(asking, pollPause-time.Since(started))
		}
		// Even while stopping: what was given must be handed back.
		for _, lease := range out.GetLeases() {
			e.start(context.WithoutCancel(ctx), lease, leaseTerm)
		}
	}

	if errors.Is(context.Cause(sctx), errSessionLost) && ctx.Err() == nil {
		e.stopTasks(errLeaseLost)
		return errSessionLost
	}
	drain, drained := context.WithTimeout(context.WithoutCancel(ctx), farewell)
	defer drained()
	if err := e.transport.Drain(drain); err != nil {
		e.log.Warn("draining", "error", err)
	}
	// Asked to finish, not to stop: the tasks run to their end.
	if sctx.Err() == nil {
		finished := make(chan struct{})
		go func() {
			e.done.Wait()
			close(finished)
		}()
		select {
		case <-finished:
		case <-sctx.Done():
			if errors.Is(context.Cause(sctx), errSessionLost) && ctx.Err() == nil {
				e.stopTasks(errLeaseLost)
				return nil
			}
		}
	}
	e.stopTasks(errShutdown)
	bye, cancel := context.WithTimeout(context.WithoutCancel(ctx), farewell)
	defer cancel()
	if err := e.transport.Deregister(bye); err != nil {
		e.log.Warn("deregistering", "error", err)
	}
	return nil
}

func (e *Engine) stopTasks(why error) {
	e.mu.Lock()
	for _, t := range e.tasks {
		t.cancel(why)
	}
	e.mu.Unlock()
	e.done.Wait()
}

func (e *Engine) leases() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Sorted(maps.Keys(e.tasks))
}

// sources are those of the tasks in hand.
func (e *Engine) sources() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, t := range e.tasks {
		if t.source != "" {
			out = append(out, t.source)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (e *Engine) heartbeats(ctx context.Context, reg *fractalv1.RegisterWorkerResponse, lose context.CancelCauseFunc) {
	interval := reg.HeartbeatInterval.AsDuration()
	for {
		ids := e.leases()
		state := fractalv1.Worker_IDLE
		if len(ids) > 0 {
			state = fractalv1.Worker_BUSY
		}
		req := &fractalv1.HeartbeatRequest{State: state, LeaseIds: ids}
		if now := e.capabilities(); !proto.Equal(now, e.reported) {
			req.Capabilities = now
		}
		call, cancel := context.WithTimeout(ctx, max(interval, 5*time.Second))
		out, err := e.transport.Heartbeat(call, req)
		cancel()
		if err == nil && req.Capabilities != nil {
			e.reported = req.Capabilities
		}
		switch {
		case codeOf(err) == code.Code_UNAUTHENTICATED:
			lose(errSessionLost)
			return
		case err != nil && ctx.Err() == nil:
			e.log.Warn("heartbeat", "error", err)
		case err == nil && out.HeartbeatInterval.AsDuration() > 0:
			interval = out.HeartbeatInterval.AsDuration()
		}
		if !pause(ctx, interval) {
			return
		}
	}
}

func (e *Engine) start(parent context.Context, lease *fractalv1.TaskLease, term time.Duration) {
	ctx, cancel := context.WithCancelCause(parent)
	e.mu.Lock()
	e.tasks[lease.Id] = running{cancel: cancel, source: lease.Input.GetSourceId()}
	e.mu.Unlock()
	e.done.Go(func() {
		defer func() {
			e.mu.Lock()
			delete(e.tasks, lease.Id)
			e.mu.Unlock()
			cancel(nil)
		}()
		e.run(ctx, cancel, lease, term)
	})
}

// keep extends the lease, and sends the log, until ctx ends.
func (e *Engine) keep(ctx context.Context, job *Job, term time.Duration, lose context.CancelCauseFunc) {
	extend := time.NewTicker(max(term/3, time.Second))
	defer extend.Stop()
	logs := time.NewTicker(logInterval)
	defer logs.Stop()
	sent := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-extend.C:
			err := e.transport.Extend(ctx, &fractalv1.ExtendLeaseRequest{LeaseId: job.Lease.Id, Progress: job.currentProgress()})
			switch {
			case ctx.Err() != nil:
				return
			case codeOf(err) == code.Code_ABORTED:
				lose(errLeaseLost)
				return
			case err != nil:
				e.log.Warn("extending a lease", "task_id", job.Lease.TaskId, "error", err)
			}
		case <-logs.C:
			if data, n := job.log.snapshot(); n != sent {
				if err := e.transport.PutLog(ctx, job.Lease, data); err == nil {
					sent = n
				}
			}
		}
	}
}

func (e *Engine) run(ctx context.Context, cancel context.CancelCauseFunc, lease *fractalv1.TaskLease, term time.Duration) {
	log := e.log.With("job_id", lease.JobId, "task_id", lease.TaskId)
	log.Info("task started", "type", lease.Task.GetType())
	job := &Job{
		Lease: lease, Tools: e.tools, Accelerators: e.registration.GetCapabilities().GetAccelerators(), transport: e.transport,
	}
	defer job.close()

	keeping, stopKeeping := context.WithCancel(ctx)
	var keeper sync.WaitGroup
	keeper.Go(func() { e.keep(keeping, job, term, cancel) })
	defer func() { stopKeeping(); keeper.Wait() }()

	result, err := e.handle(ctx, job)
	if err == nil && ctx.Err() == nil && job.output != nil {
		if err = job.output.Commit(ctx); codeOf(err) == code.Code_ABORTED {
			cancel(errLeaseLost)
		} else if err != nil {
			err = fmt.Errorf("delivering the output: %w", err)
		}
	}
	stopKeeping()
	keeper.Wait()

	cause := context.Cause(ctx)
	if errors.Is(cause, errLeaseLost) {
		log.Warn("task abandoned: the lease was lost")
		return
	}
	report, done := context.WithTimeout(context.WithoutCancel(ctx), farewell)
	defer done()
	if err != nil {
		job.Logf("error: %v", err)
	}
	if data, n := job.log.snapshot(); n > 0 {
		if err := e.transport.PutLog(report, lease, data); err != nil {
			log.Warn("sending the log", "error", err)
		}
	}
	switch {
	case cause != nil:
		log.Info("task released")
		err = e.transport.Release(report, lease.Id)
	case err != nil:
		log.Warn("task failed", "error", err)
		message := err.Error()
		if len(message) > 4000 {
			message = message[len(message)-4000:]
		}
		err = e.transport.Fail(report, &fractalv1.FailLeaseRequest{
			LeaseId: lease.Id, Retryable: !isPermanent(err),
			Error: &statuspb.Status{Code: int32(code.Code_INTERNAL), Message: validText(message)},
		})
	default:
		log.Info("task finished")
		result.LeaseId = lease.Id
		err = e.transport.Complete(report, result)
	}
	if err != nil {
		log.Warn("reporting the end of a task", "error", err)
	}
}

// handle runs the task's handler, turning a panic into a failure.
func (e *Engine) handle(ctx context.Context, job *Job) (result *fractalv1.CompleteLeaseRequest, err error) {
	handler := e.handlers[job.Lease.Task.GetType()]
	if handler == nil {
		return nil, fmt.Errorf("this worker cannot run %s tasks", job.Lease.Task.GetType())
	}
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the task handler panicked: %v", p)
		}
	}()
	return handler(ctx, job)
}

// validText is s without the bytes a protobuf string cannot hold.
func validText(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }
