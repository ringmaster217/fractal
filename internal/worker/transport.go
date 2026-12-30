package worker

import (
	"context"
	"errors"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Transport is how an Engine reaches the server. Errors that the server
// answered with are *apierr.Error. After Register it speaks for that worker.
type Transport interface {
	Register(ctx context.Context, req *fractalv1.RegisterWorkerRequest) (*fractalv1.RegisterWorkerResponse, error)
	Heartbeat(ctx context.Context, req *fractalv1.HeartbeatRequest) (*fractalv1.HeartbeatResponse, error)
	Lease(ctx context.Context, req *fractalv1.LeaseTaskRequest) (*fractalv1.LeaseTaskResponse, error)
	Extend(ctx context.Context, req *fractalv1.ExtendLeaseRequest) error
	Complete(ctx context.Context, req *fractalv1.CompleteLeaseRequest) error
	Fail(ctx context.Context, req *fractalv1.FailLeaseRequest) error
	Release(ctx context.Context, leaseID string) error
	Drain(ctx context.Context) error
	Deregister(ctx context.Context) error

	// Source is a local file holding the source of a task. done says that it is
	// no longer being read.
	Source(ctx context.Context, lease *fractalv1.TaskLease) (path string, done func(), err error)
	// Output is where the files of a task are written.
	Output(ctx context.Context, lease *fractalv1.TaskLease) (Output, error)
	// PutLog replaces the task's log.
	PutLog(ctx context.Context, lease *fractalv1.TaskLease, log []byte) error
}

// Output gathers the files a task produces.
type Output interface {
	// Dir is the directory to write them in.
	Dir() string
	// Commit delivers them and puts them in place.
	Commit(ctx context.Context) error
	// Close discards what is left locally.
	Close()
}

// codeOf is the code the server answered with, or OK for an error that is not
// an answer.
func codeOf(err error) code.Code {
	var e *apierr.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return code.Code_OK
}

// transient reports whether a call may succeed if tried again.
func transient(err error) bool {
	switch codeOf(err) {
	case code.Code_OK, code.Code_UNAVAILABLE, code.Code_INTERNAL, code.Code_DEADLINE_EXCEEDED, code.Code_UNKNOWN:
		return true
	}
	return false
}
