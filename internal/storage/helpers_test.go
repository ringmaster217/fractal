package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
	"github.com/ringmaster217/fractal/internal/transcode"
)

const (
	stateOK          = fractalv1.StorageLocation_OK
	stateDegraded    = fractalv1.StorageLocation_DEGRADED
	stateUnreachable = fractalv1.StorageLocation_UNREACHABLE
)

// env is a storage service whose browse root is a temporary directory.
type env struct {
	t         *testing.T
	db        *store.DB
	cfg       *settings.Service
	s         *Service
	root      string
	libraries []string
	hang      *hanger

	mu    sync.Mutex
	usage map[string]Usage
	// onUsage, if set, runs inside Usage.
	onUsage func()
	probe   ProbeFunc
}

func (e *env) setUsage(id string, u Usage) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.usage[id] = u
}

func (e *env) setProbe(p ProbeFunc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.probe = p
}

// hanger makes disk calls about chosen directories block until the test ends.
type hanger struct {
	mu      sync.Mutex
	blocked []string
	calls   int
	release chan struct{}
}

func (h *hanger) block(path string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.blocked = append(h.blocked, path)
}

func (h *hanger) entered() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func (h *hanger) beforeIO(path string) {
	h.mu.Lock()
	hit := slices.ContainsFunc(h.blocked, func(b string) bool { return fsaccess.Within(b, path) })
	if hit {
		h.calls++
	}
	h.mu.Unlock()
	if hit {
		<-h.release
	}
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, db: storetest.Open(t), root: root, usage: map[string]Usage{}, probe: Probe}
	e.hang = &hanger{release: make(chan struct{})}
	t.Cleanup(func() { close(e.hang.release) })
	e.cfg = settings.New(e.db, settings.Options{
		Seed: transcode.SeedProfiles,
		Check: func(ctx context.Context, q store.Querier, s *fractalv1.Settings) error {
			return CheckDefaultLocation(ctx, q, s)
		},
	})
	if err := e.cfg.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	const short = time.Second // long enough for a healthy disk on a slow machine
	fsys := fsaccess.New(fsaccess.Options{
		Roots:              []string{root},
		LibraryDirectories: func(context.Context) ([]string, error) { return e.libraries, nil },
		StorageLocations:   func(ctx context.Context) ([]fsaccess.StoragePath, error) { return e.s.Paths(ctx) },
		Timeouts:           fsaccess.Timeouts{Request: 3 * short, Root: short, Entry: short, Other: short, Probe: short, Marker: short},
		BeforeIO:           e.hang.beforeIO,
	})
	e.s = New(e.db, Options{
		Settings: e.cfg, FS: fsys, Interval: time.Hour,
		Usage: func(context.Context, store.Querier) (map[string]Usage, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.onUsage != nil {
				e.onUsage()
			}
			out := map[string]Usage{}
			for k, v := range e.usage {
				out[k] = v
			}
			return out, nil
		},
		Probe: func(ctx context.Context, id, path string) Health {
			e.mu.Lock()
			probe := e.probe
			e.mu.Unlock()
			return probe(ctx, id, path)
		},
	})
	if err := e.s.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.s.Close)
	return e
}

// dir makes a directory under the root.
func (e *env) dir(name string) string {
	e.t.Helper()
	p := filepath.Join(e.root, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *env) create(id, path string) *fractalv1.StorageLocation {
	e.t.Helper()
	l, err := e.s.Create(e.t.Context(), id, &fractalv1.StorageLocation{Path: path, Enabled: true}, false)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

func (e *env) get(id string) *fractalv1.StorageLocation {
	e.t.Helper()
	l, err := e.s.Get(e.t.Context(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return l
}

func (e *env) update(id, mask string, in *fractalv1.StorageLocation) (*fractalv1.StorageLocation, error) {
	return e.s.Update(e.t.Context(), id, in, fieldMask(mask), false)
}

func (e *env) list(where, orderBy string) string {
	e.t.Helper()
	cond, err := ListSchema.Filter(where)
	if err != nil {
		e.t.Fatal(err)
	}
	order, err := ListSchema.Order(orderBy)
	if err != nil {
		e.t.Fatal(err)
	}
	rows, _, total, err := e.s.List(e.t.Context(), cond, order, filter.Cursor{}, 100)
	if err != nil || total != len(rows) {
		e.t.Fatal(total, err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.Id)
	}
	return strings.Join(ids, " ")
}

func (e *env) exec(query string) {
	e.t.Helper()
	if err := e.db.Write(e.t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(e.t.Context(), query)
		return err
	}); err != nil {
		e.t.Fatal(err)
	}
}

// files is the names in a directory.
func files(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return strings.Join(out, " ")
}

func marker(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, markerName))
	if err != nil {
		return ""
	}
	return string(b)
}

func wantCode(t *testing.T, err error, want code.Code) {
	t.Helper()
	if err == nil {
		t.Errorf("no error, want %s", want)
		return
	}
	if got := apierr.From(err).Code; got != want {
		t.Errorf("%s: %v, want %s", got, err, want)
	}
}

func wantViolation(t *testing.T, err error, kind string) {
	t.Helper()
	var e *apierr.Error
	if errors.As(err, &e) && e.Code == code.Code_FAILED_PRECONDITION && len(e.Details) == 1 {
		if f, ok := e.Details[0].(*errdetails.PreconditionFailure); ok && f.Violations[0].Type == kind {
			return
		}
	}
	t.Errorf("%v, want a %s violation", err, kind)
}

func fieldMask(mask string) *fieldmaskpb.FieldMask {
	return &fieldmaskpb.FieldMask{Paths: strings.Split(mask, ",")}
}

var settingsUpdate settings.UpdateOptions

// setStorage is a settings update of the placement fields.
func setStorage(policy fractalv1.TranscodingSettings_StoragePlacementPolicy, id string) func(*sql.Tx, *fractalv1.Settings) error {
	return func(_ *sql.Tx, s *fractalv1.Settings) error {
		s.Transcoding.StoragePlacementPolicy, s.Transcoding.DefaultStorageLocationId = policy, id
		return nil
	}
}
