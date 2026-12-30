package fsaccess

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// Options configures an FS.
type Options struct {
	// Roots are the browse roots, absolute and cleaned. With none, every path
	// is refused.
	Roots []string
	// LibraryDirectories returns the directories of all libraries. Nil means
	// there are none.
	LibraryDirectories func(ctx context.Context) ([]string, error)
	// StorageLocations returns all storage locations. Nil means there are none.
	StorageLocations func(ctx context.Context) ([]StoragePath, error)
	// Timeouts of the disk calls; a zero one takes its default.
	Timeouts Timeouts
	// BeforeIO is for tests only: it is called inside each bounded call, and
	// before the resolver looks at a path.
	BeforeIO func(path string)
}

// StoragePath is where one storage location is.
type StoragePath struct {
	ID, Path string
	// Unreachable locations are compared by name only, without touching them.
	Unreachable bool
}

// Timeouts bound how long disk calls are waited for.
type Timeouts struct {
	Request time.Duration // the work of one client request: 15s
	Root    time.Duration // one browse root: 2s
	Entry   time.Duration // one symlink, entry or child count of a listing: 2s
	Other   time.Duration // one other storage location or library: 2s
	Probe   time.Duration // one health probe: 5s
	Marker  time.Duration // one marker write or removal: 5s
	// Budget is how long one listing may spend waiting on entries that do not
	// answer before it stops asking: 6s.
	Budget time.Duration
}

func (t Timeouts) withDefaults() Timeouts {
	for _, d := range []struct {
		v   *time.Duration
		def time.Duration
	}{
		{&t.Request, 15 * time.Second},
		{&t.Root, 2 * time.Second},
		{&t.Entry, 2 * time.Second},
		{&t.Other, 2 * time.Second},
		{&t.Probe, 5 * time.Second},
		{&t.Marker, 5 * time.Second},
		{&t.Budget, 6 * time.Second},
	} {
		if *d.v == 0 {
			*d.v = d.def
		}
	}
	return t
}

// maxClientHung is the number of stuck calls at which a guard for calls that
// clients name refuses new ones: a client can name ever more paths under one
// dead mount.
const maxClientHung = 64

// FS answers questions about the filesystem within the browse roots.
type FS struct {
	roots     []string
	libraries func(ctx context.Context) ([]string, error)
	storage   func(ctx context.Context) ([]StoragePath, error)
	timeouts  Timeouts
	beforeIO  func(path string)

	// Keys that clients choose: the work of requests, and of listing entries.
	requests, entries *Guard
	// Keys from configuration and rows.
	system *Guard

	// The bounds of a listing, fields so that tests can reach them.
	maxEntries, maxCounted, maxExamined int

	mu sync.Mutex
	// lastReal is where each root last resolved to, for when it stops
	// answering.
	lastReal map[string]string
}

// New returns an FS.
func New(opts Options) *FS {
	return &FS{
		roots:     slices.Clone(opts.Roots),
		libraries: opts.LibraryDirectories,
		storage:   opts.StorageLocations,
		timeouts:  opts.Timeouts.withDefaults(),
		beforeIO:  opts.BeforeIO,
		requests:  NewGuard(maxClientHung, opts.BeforeIO),
		entries:   NewGuard(maxClientHung, opts.BeforeIO),
		system:    NewGuard(0, opts.BeforeIO),
		lastReal:  map[string]string{},

		maxEntries:  maxEntries,
		maxCounted:  maxCounted,
		maxExamined: maxExamined,
	}
}

// Timeouts returns the timeouts in force.
func (f *FS) Timeouts() Timeouts { return f.timeouts }

// Background is the guard for calls whose keys come from configuration and
// rows, such as health probes: it has no limit of stuck calls.
func (f *FS) Background() *Guard { return f.system }

// Unavailable is the error for a filesystem that does not answer.
func Unavailable() *apierr.Error {
	return apierr.New(code.Code_UNAVAILABLE, "the filesystem did not answer in time")
}

func isUnavailable(err error) bool {
	var e *apierr.Error
	return errors.As(err, &e) && e.Code == code.Code_UNAVAILABLE
}

// Request runs fn, the disk work of one client request, within the request
// timeout. A filesystem that does not answer is UNAVAILABLE. The key names the
// method and all its arguments, and the result is shared and read-only.
func Request[T any](ctx context.Context, f *FS, key string, fn func(ctx context.Context) (T, error)) (T, error) {
	v, err := Do(ctx, f.requests, key, "", f.timeouts.Request, fn)
	// fn's own deadline can pass a moment before the guard's timer.
	if errors.Is(err, ErrHung) || (errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil) {
		return v, Unavailable()
	}
	var e *apierr.Error
	if err != nil && !errors.As(err, &e) && ctx.Err() == nil {
		return v, apierr.Internal(err)
	}
	return v, err
}
