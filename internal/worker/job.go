package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Tools are the programs a worker runs.
type Tools struct {
	FFmpeg, FFprobe, WhisperCLI, Fpcalc string
	ModelsDir                           string // holds whisper.cpp models, ggml-{name}.bin
	// Downloads fetches the models that are not in ModelsDir; nil fetches none.
	Downloads *Downloader
	// Device lists the GPUs to use, separated by commas, the preferred first:
	// render nodes such as /dev/dri/renderD128 for VAAPI and QSV, numbers of
	// CUDA devices for NVENC, and "amd:N" for the AMD adapter N of Windows (AMF).
	// "" is every render node and AMD adapter, and the first CUDA device. A list
	// that names none of a kind leaves all of that kind in use.
	Device string
}

// Handler runs the task of a lease. It returns what the completion should
// report; the lease's IDs are filled in for it. It must stop when ctx ends. An
// error is retried elsewhere or later unless it is Permanent.
type Handler func(ctx context.Context, job *Job) (*fractalv1.CompleteLeaseRequest, error)

// Handlers are the task types a worker can run.
type Handlers map[fractalv1.TranscodeTask_Type]Handler

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// Permanent marks an error that no further attempt would avoid.
func Permanent(err error) error { return permanent{err} }

func isPermanent(err error) bool {
	var p permanent
	return errors.As(err, &p)
}

// Job is one leased task being run.
type Job struct {
	Lease *fractalv1.TaskLease
	Tools Tools
	// Accelerators are those the worker reported.
	Accelerators []*fractalv1.Accelerator

	transport Transport
	log       logBuffer

	mu       sync.Mutex
	progress *fractalv1.Progress
	output   Output
	release  []func()
}

// Log is where the task's log is written.
func (j *Job) Log() io.Writer { return &j.log }

// Logf adds a line to the log.
func (j *Job) Logf(format string, args ...any) { _, _ = fmt.Fprintf(&j.log, format+"\n", args...) }

// SetProgress says how far the task has got; it is reported with the next
// extension of the lease.
func (j *Job) SetProgress(p *fractalv1.Progress) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.progress = proto.CloneOf(p)
}

func (j *Job) currentProgress() *fractalv1.Progress {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.progress
}

// Source returns a local file holding the task's source, fetching it if need
// be.
func (j *Job) Source(ctx context.Context) (string, error) {
	path, done, err := j.transport.Source(ctx, j.Lease)
	if err != nil {
		return "", fmt.Errorf("fetching the source: %w", err)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.release = append(j.release, done)
	return path, nil
}

// OutputDir is the directory the task's files are written in. They are
// delivered if the task succeeds.
func (j *Job) OutputDir(ctx context.Context) (string, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.output == nil {
		out, err := j.transport.Output(ctx, j.Lease)
		if err != nil {
			return "", fmt.Errorf("preparing the output: %w", err)
		}
		j.output = out
	}
	return j.output.Dir(), nil
}

func (j *Job) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, done := range j.release {
		done()
	}
	if j.output != nil {
		j.output.Close()
	}
}
