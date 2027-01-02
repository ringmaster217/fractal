package worker

import (
	"bytes"
	"context"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transcode"
)

// Local is the Transport of the built-in worker: the same service calls a
// remote worker's requests reach, with the files read and written where they
// are.
type Local struct {
	Workers *transcode.Workers // required

	id string
}

// Register implements Transport.
func (l *Local) Register(ctx context.Context, req *fractalv1.RegisterWorkerRequest) (*fractalv1.RegisterWorkerResponse, error) {
	out, err := l.Workers.RegisterBuiltin(ctx, req)
	if err != nil {
		return nil, err
	}
	l.id = out.Worker.Id
	return out, nil
}

// Heartbeat implements Transport.
func (l *Local) Heartbeat(ctx context.Context, req *fractalv1.HeartbeatRequest) (*fractalv1.HeartbeatResponse, error) {
	return l.Workers.Heartbeat(ctx, transcode.Client{}, l.id, req)
}

// Lease implements Transport. Sources are read where they are, so none counts
// as held and the queue keeps its order.
func (l *Local) Lease(ctx context.Context, req *fractalv1.LeaseTaskRequest) (*fractalv1.LeaseTaskResponse, error) {
	req = proto.CloneOf(req)
	req.HeldSourceIds = nil
	return l.Workers.Lease(ctx, l.id, req)
}

// Extend implements Transport.
func (l *Local) Extend(ctx context.Context, req *fractalv1.ExtendLeaseRequest) error {
	_, err := l.Workers.Extend(ctx, l.id, req.LeaseId, req)
	return err
}

// Complete implements Transport.
func (l *Local) Complete(ctx context.Context, req *fractalv1.CompleteLeaseRequest) error {
	_, err := l.Workers.Complete(ctx, l.id, req.LeaseId, req)
	return err
}

// Fail implements Transport.
func (l *Local) Fail(ctx context.Context, req *fractalv1.FailLeaseRequest) error {
	_, err := l.Workers.Fail(ctx, l.id, req.LeaseId, req)
	return err
}

// Release implements Transport.
func (l *Local) Release(ctx context.Context, leaseID string) error {
	_, err := l.Workers.Release(ctx, l.id, leaseID)
	return err
}

// Drain implements Transport.
func (l *Local) Drain(ctx context.Context) error {
	_, err := l.Workers.Drain(ctx, l.id)
	return err
}

// Deregister implements Transport.
func (l *Local) Deregister(ctx context.Context) error { return l.Workers.Deregister(ctx, l.id) }

// Source implements Transport.
func (l *Local) Source(ctx context.Context, lease *fractalv1.TaskLease) (string, func(), error) {
	path, err := l.Workers.InputPath(ctx, l.id, lease.JobId, lease.TaskId)
	return path, func() {}, err
}

type localOutput struct {
	l     *Local
	lease *fractalv1.TaskLease
	dir   string
}

// Output implements Transport: the staging directory itself is written in.
func (l *Local) Output(ctx context.Context, lease *fractalv1.TaskLease) (Output, error) {
	if lease.Output.GetExpectedLayout() == "" {
		return nil, apierr.New(code.Code_FAILED_PRECONDITION, "this task produces no files")
	}
	dir, err := l.Workers.Staging(ctx, l.id, lease.JobId, lease.TaskId)
	if err != nil {
		return nil, err
	}
	return &localOutput{l: l, lease: lease, dir: dir}, nil
}

func (o *localOutput) Dir() string { return o.dir }

// Close leaves what was not committed to the server's clean-up of staging.
func (o *localOutput) Close() {}

func (o *localOutput) Commit(ctx context.Context) error {
	_, err := o.l.Workers.Finalize(ctx, o.l.id, o.lease.JobId, o.lease.TaskId, nil)
	return err
}

// PutLog implements Transport.
func (l *Local) PutLog(ctx context.Context, lease *fractalv1.TaskLease, log []byte) error {
	_, err := l.Workers.Upload(ctx, l.id, lease.JobId, lease.TaskId, transcode.TaskLogName, bytes.NewReader(log), nil)
	return err
}
