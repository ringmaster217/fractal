package worker

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// oneTask is a server with one task to give, after which it has none.
type oneTask struct {
	Transport // the calls these tests do not make

	mu      sync.Mutex
	calls   []string
	given   bool
	held    []string      // what the second request said it held
	polling chan struct{} // closed when the worker asks again, and is kept waiting
}

func newOneTask() *oneTask { return &oneTask{polling: make(chan struct{})} }

func (s *oneTask) note(call string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
}

func (s *oneTask) said() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(slices.Clone(s.calls), " ")
}

func (s *oneTask) Register(context.Context, *fractalv1.RegisterWorkerRequest) (*fractalv1.RegisterWorkerResponse, error) {
	s.note("register")
	return &fractalv1.RegisterWorkerResponse{
		Worker: &fractalv1.Worker{Id: "w_1"}, HeartbeatInterval: durationpb.New(time.Hour),
		LeaseDuration: durationpb.New(time.Hour),
	}, nil
}

func (s *oneTask) Heartbeat(context.Context, *fractalv1.HeartbeatRequest) (*fractalv1.HeartbeatResponse, error) {
	return &fractalv1.HeartbeatResponse{}, nil
}

func (s *oneTask) Lease(ctx context.Context, req *fractalv1.LeaseTaskRequest) (*fractalv1.LeaseTaskResponse, error) {
	s.mu.Lock()
	first := !s.given
	s.given = true
	s.mu.Unlock()
	if first {
		return &fractalv1.LeaseTaskResponse{Leases: []*fractalv1.TaskLease{{
			Id: "l_1", Task: &fractalv1.TranscodeTask{Type: fractalv1.TranscodeTask_RENDITION},
			Input: &fractalv1.TaskLease_Input{SourceId: "m_1.2.3"},
		}}}, nil
	}
	s.held = req.HeldSourceIds
	close(s.polling)
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *oneTask) Complete(context.Context, *fractalv1.CompleteLeaseRequest) error {
	s.note("complete")
	return nil
}

func (s *oneTask) Release(context.Context, string) error {
	s.note("release")
	return nil
}

func (s *oneTask) Drain(context.Context) error {
	s.note("drain")
	return nil
}

func (s *oneTask) Deregister(context.Context) error {
	s.note("deregister")
	return nil
}

func (s *oneTask) PutLog(context.Context, *fractalv1.TaskLease, []byte) error { return nil }

// working starts an engine on a task that runs until finish is closed.
func working(t *testing.T, ctx context.Context) (server *oneTask, engine *Engine, finish chan struct{}, done chan error) {
	t.Helper()
	server, finish, done = newOneTask(), make(chan struct{}), make(chan error, 1)
	engine = New(Options{
		Transport: server, Registration: &fractalv1.RegisterWorkerRequest{},
		Handlers: Handlers{fractalv1.TranscodeTask_RENDITION: func(ctx context.Context, _ *Job) (*fractalv1.CompleteLeaseRequest, error) {
			select {
			case <-finish:
				return &fractalv1.CompleteLeaseRequest{}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}},
	})
	go func() { done <- engine.Run(ctx) }()
	select {
	case <-server.polling:
	case <-time.After(10 * time.Second):
		t.Fatal("the worker did not get to its second request for work")
	}
	return server, engine, finish, done
}

func ran(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestFinishLetsTheTaskEnd(t *testing.T) {
	server, engine, finish, done := working(t, t.Context())
	engine.Finish()
	engine.Finish() // harmless
	select {
	case err := <-done:
		t.Fatalf("returned with a task in hand: %v; calls: %s", err, server.said())
	case <-time.After(100 * time.Millisecond):
	}
	close(finish)
	ran(t, done)
	if got := server.said(); got != "register drain complete deregister" {
		t.Errorf("calls: %s", got)
	}
}

// A task's source counts as held from the moment it is leased.
func TestLeaseSaysWhatIsHeld(t *testing.T) {
	server, engine, finish, done := working(t, t.Context())
	if got := strings.Join(server.held, " "); got != "m_1.2.3" {
		t.Errorf("held: %q", got)
	}
	close(finish)
	engine.Finish()
	ran(t, done)
}

func TestStopWhileFinishing(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	server, engine, _, done := working(t, ctx)
	engine.Finish()
	stop()
	ran(t, done)
	if got := server.said(); got != "register drain release deregister" {
		t.Errorf("calls: %s", got)
	}
}

func TestFinishBeforeRunning(t *testing.T) {
	server := newOneTask()
	engine := New(Options{Transport: server, Registration: &fractalv1.RegisterWorkerRequest{}})
	engine.Finish()
	if err := engine.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := server.said(); strings.Contains(got, "complete") {
		t.Errorf("calls: %s", got)
	}
}

// beating is a server that notes the models of each heartbeat, or "-" for one
// that tells of no change.
type beating struct {
	*oneTask
	beats chan string
}

func (s beating) Register(context.Context, *fractalv1.RegisterWorkerRequest) (*fractalv1.RegisterWorkerResponse, error) {
	return &fractalv1.RegisterWorkerResponse{
		Worker: &fractalv1.Worker{Id: "w_1"}, HeartbeatInterval: durationpb.New(10 * time.Millisecond),
		LeaseDuration: durationpb.New(time.Hour),
	}, nil
}

func (s beating) Heartbeat(ctx context.Context, req *fractalv1.HeartbeatRequest) (*fractalv1.HeartbeatResponse, error) {
	said := "-"
	if c := req.Capabilities; c != nil {
		said = strings.Join(c.WhisperModels, " ")
	}
	select {
	case s.beats <- said:
	case <-ctx.Done():
	}
	return &fractalv1.HeartbeatResponse{}, nil
}

func TestHeartbeatTellsOfNewModels(t *testing.T) {
	dir := t.TempDir()
	server := beating{newOneTask(), make(chan string)}
	engine := New(Options{
		Transport: server, Tools: Tools{ModelsDir: dir},
		Registration: &fractalv1.RegisterWorkerRequest{
			Capabilities: &fractalv1.WorkerCapabilities{SupportsTranscription: true},
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- engine.Run(ctx) }()
	next := func() string {
		t.Helper()
		select {
		case said := <-server.beats:
			return said
		case <-time.After(10 * time.Second):
			t.Fatal("no heartbeat")
			return ""
		}
	}
	if said := next(); said != "-" {
		t.Errorf("first heartbeat: %q", said)
	}
	if err := os.WriteFile(modelPath(dir, "tiny"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	said := next()
	for i := 0; said == "-" && i < 3; i++ {
		said = next()
	}
	if said != "tiny" {
		t.Errorf("after a model appeared: %q", said)
	}
	if said := next(); said != "-" {
		t.Errorf("told twice: %q", said)
	}
	cancel()
	ran(t, done)
}
