// Package catalog is what the server knows of the media in its libraries: the
// scanner that finds it, and the movies, shows, episodes and people it
// becomes. Spec sections 4 and 7.7.
//
// A movie or an episode is an item: one source file, identified by an ID that
// lasts. A file that disappears hides its item and keeps the row, so that the
// ID, and all that hangs on it, comes back with the file.
package catalog

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/catalog/tmdb"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

// ProbeFunc reads a media file.
type ProbeFunc func(ctx context.Context, path string) (*media.Result, error)

// Options configures a Service.
type Options struct {
	FS         *fsaccess.FS      // required
	Settings   *settings.Service // required
	Operations *operation.Runner // required
	Events     *events.Hub       // nil tells nobody
	FFprobe    string            // the ffprobe program; "" = "ffprobe"
	Probe      ProbeFunc         // nil probes with FFprobe; tests replace it
	Images     *images.Store     // nil records no pictures
	// TMDB looks metadata up; its Key is set from Settings. nil = themoviedb.org.
	TMDB *tmdb.Client
	Log  *slog.Logger     // nil discards
	Now  func() time.Time // nil = time.Now
	// BulkLimit is the most items a bulk mark does while its caller waits; 0 =
	// 5000. Tests lower it.
	BulkLimit int
}

// Service is the catalog.
type Service struct {
	db       *store.DB
	fs       *fsaccess.FS
	settings *settings.Service
	ops      *operation.Runner
	events   *events.Hub
	probe    ProbeFunc
	log      *slog.Logger
	nowFn    func() time.Time
	// bulkLimit is Options.BulkLimit.
	bulkLimit int

	mu    sync.Mutex
	scans map[string]string // library ID to the operation that scans it

	images   *images.Store
	tmdb     *tmdb.Client
	metadata sync.Mutex // one lookup of pending titles at a time
	kick     chan struct{}
	requeue  atomic.Bool

	deleting []ItemsFunc
	missing  []ItemsFunc
	changed  []ItemsFunc
	scanned  []ScannedFunc

	running map[string]*runningScan // by library, under mu

	// Changed paths that a scan is yet to take up, by library (under mu).
	pending  map[string]map[string]*pendingFile
	automate chan struct{}
}

// New returns a Service on db. Call Open once the database is migrated.
func New(db *store.DB, opts Options) *Service {
	s := &Service{
		db: db, fs: opts.FS, settings: opts.Settings, ops: opts.Operations, events: opts.Events,
		probe: opts.Probe, log: opts.Log, nowFn: opts.Now, scans: map[string]string{},
		images: opts.Images, tmdb: opts.TMDB, kick: make(chan struct{}, 1), bulkLimit: opts.BulkLimit,
		running: map[string]*runningScan{}, pending: map[string]map[string]*pendingFile{}, automate: make(chan struct{}, 1),
	}
	if s.tmdb == nil {
		s.tmdb = &tmdb.Client{}
	}
	s.tmdb.Key = func() string { return s.settings.Current().GetTmdbApiKey() }
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.nowFn == nil {
		s.nowFn = time.Now
	}
	if s.probe == nil {
		program := opts.FFprobe
		if program == "" {
			program = "ffprobe"
		}
		s.probe = func(ctx context.Context, path string) (*media.Result, error) {
			return media.Probe(ctx, program, path)
		}
	}
	return s
}

func (s *Service) now() time.Time { return s.nowFn().Truncate(time.Microsecond).UTC() }

// Open marks the scans that the last stop cut short.
func (s *Service) Open(ctx context.Context) error {
	blob, err := proto.Marshal(&statuspb.Status{Code: int32(code.Code_ABORTED), Message: operation.InterruptedMessage})
	if err != nil {
		return err
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE libraries SET scan_state = ?, last_scan_error = ? WHERE scan_state = ?",
			int32(fractalv1.Library_FAILED), blob, int32(fractalv1.Library_SCANNING))
		return err
	})
}

// Viewer is who a read is for: what it may see.
type Viewer struct {
	UserID     string
	LibraryIDs []string // empty = every library
	// NoUserState leaves what UserID has watched out of what is read.
	NoUserState bool
}

// Everything sees all libraries, for the server's own reads.
var Everything = Viewer{}

// ViewerOf is the viewer a caller is.
func ViewerOf(p *auth.Principal) Viewer { return Viewer{UserID: p.UserID, LibraryIDs: p.LibraryIDs} }

// Sees reports whether the viewer may see the library.
func (v Viewer) Sees(libraryID string) bool {
	return len(v.LibraryIDs) == 0 || slices.Contains(v.LibraryIDs, libraryID)
}

// Libraries is the condition that column is a library the viewer may see; empty
// if it may see them all.
func (v Viewer) Libraries(column string) filter.SQL {
	if len(v.LibraryIDs) == 0 {
		return filter.SQL{}
	}
	args := make([]any, len(v.LibraryIDs))
	for i, id := range v.LibraryIDs {
		args[i] = id
	}
	return filter.SQL{Text: column + " IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(args)), ", ") + ")", Args: args}
}

func internal(err error) error {
	var e *apierr.Error
	if errors.As(err, &e) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apierr.Internal(err)
}
