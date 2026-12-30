package storage

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"math"
	"strconv"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

// Options configures a Service.
type Options struct {
	Settings *settings.Service // required: Delete clears the default through it
	FS       *fsaccess.FS      // required
	// Usage is what is stored or about to be, by location ID. Nil means nothing
	// is.
	Usage    func(ctx context.Context, q store.Querier) (map[string]Usage, error)
	Log      *slog.Logger     // nil discards
	Now      func() time.Time // nil = time.Now
	Interval time.Duration    // between health probes; 0 = 30s
	Probe    ProbeFunc        // nil = Probe; tests replace it
	Events   *events.Hub      // told of changes; nil tells nobody
}

// Usage is what one location holds.
type Usage struct {
	Renditions int32
	UsedBytes  int64 // of those renditions, the trickplay sets and the transcripts
	// PendingBytes is the estimated output of the jobs placed there that have
	// not finished, and PendingJobs how many there are.
	PendingBytes int64
	PendingJobs  int32
}

// Service stores storage locations and watches their health.
type Service struct {
	db       *store.DB
	settings *settings.Service
	fs       *fsaccess.FS
	usageFn  func(ctx context.Context, q store.Querier) (map[string]Usage, error)
	log      *slog.Logger
	nowFn    func() time.Time
	interval time.Duration
	probe    ProbeFunc
	events   *events.Hub

	mu sync.Mutex // serialises Create, Update and Delete

	healthMu sync.Mutex // never held across a disk or database call
	health   map[string]*cached
	nextGen  uint64

	stop context.CancelFunc
	done chan struct{}
}

// cached is what the last probe of a location found.
type cached struct {
	// gen changes when the location is created or its marker written, so that
	// the result of an older probe is not kept. It is never reused.
	gen    uint64
	probed bool
	Health
}

// New returns a Service on db. Call Open once the database is migrated.
func New(db *store.DB, opts Options) *Service {
	s := &Service{
		db: db, settings: opts.Settings, fs: opts.FS, usageFn: opts.Usage,
		log: opts.Log, nowFn: opts.Now, interval: opts.Interval, probe: opts.Probe, events: opts.Events,
		health: map[string]*cached{},
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.nowFn == nil {
		s.nowFn = time.Now
	}
	if s.interval == 0 {
		s.interval = 30 * time.Second
	}
	if s.probe == nil {
		s.probe = Probe
	}
	return s
}

func (s *Service) now() time.Time { return s.nowFn().Truncate(time.Microsecond) }

// ListSchema is what ListStorageLocations filters and sorts by.
var ListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":            {Column: "l.id", Type: filter.String, Sortable: true, NotNull: true},
		"displayName":   {Column: "l.display_name", Type: filter.String, Sortable: true, NotNull: true},
		"path":          {Column: "l.path", Type: filter.String, Sortable: true, NotNull: true},
		"enabled":       {Column: "l.enabled", Type: filter.Bool, Sortable: true, NotNull: true},
		"isDefault":     {Column: "l.is_default", Type: filter.Bool, Sortable: true, NotNull: true},
		"reservedBytes": {Column: "l.reserved_bytes", Type: filter.Int, Sortable: true, NotNull: true},
		"createTime":    {Column: "l.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"updateTime":    {Column: "l.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"l.id"},
	DefaultOrder: "id",
}

const columns = "l.id, l.display_name, l.path, l.enabled, l.is_default, l.reserved_bytes, l.revision, l.create_time, l.update_time"

// row is a stored location.
type row struct {
	id, displayName, path      string
	enabled, isDefault         bool
	reserved                   int64
	revision, created, updated int64
}

func scanRow(sc store.Scanner) (row, error) {
	var r row
	err := sc.Scan(&r.id, &r.displayName, &r.path, &r.enabled, &r.isDefault, &r.reserved, &r.revision, &r.created, &r.updated)
	return r, err
}

// etag is made of stored state. create_time is in it because the revision
// starts again at 1 when a location is deleted and created anew.
func (r row) etag() string {
	return codec.ETag(r.id, strconv.FormatInt(r.created, 10), strconv.FormatInt(r.revision, 10))
}

// stored is the resource as far as the row has it.
func (r row) stored() *fractalv1.StorageLocation {
	return &fractalv1.StorageLocation{
		Id:            r.id,
		DisplayName:   r.displayName,
		Path:          r.path,
		Enabled:       r.enabled,
		IsDefault:     r.isDefault,
		ReservedBytes: r.reserved,
		CreateTime:    timestamppb.New(time.UnixMicro(r.created).UTC()),
		UpdateTime:    timestamppb.New(time.UnixMicro(r.updated).UTC()),
		Etag:          r.etag(),
	}
}

// resource is the row with its health and usage.
func (s *Service) resource(r row, u Usage) *fractalv1.StorageLocation {
	out := withUsage(r.stored(), u)
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	if h := s.health[r.id]; h != nil && h.probed {
		out.State, out.CapacityBytes, out.AvailableBytes = h.State, h.CapacityBytes, h.AvailableBytes
		out.EffectiveAvailableBytes = effective(h.AvailableBytes, r.reserved, u.PendingBytes)
	}
	return out
}

func withUsage(out *fractalv1.StorageLocation, u Usage) *fractalv1.StorageLocation {
	out.UsedBytes, out.RenditionCount, out.PendingBytes = u.UsedBytes, u.Renditions, u.PendingBytes
	out.EffectiveAvailableBytes = effective(0, out.ReservedBytes, u.PendingBytes)
	return out
}

// effective is available less reserved and pending, none of them negative,
// kept within int64.
func effective(available, reserved, pending int64) int64 {
	n := available - reserved
	if n < math.MinInt64+pending {
		return math.MinInt64
	}
	return n - pending
}

// announce publishes a change to a location. It reads it again, so call it
// after the commit and without the locks.
func (s *Service) announce(ctx context.Context, typ fractalv1.Event_Type, id string) {
	if s.events == nil {
		return
	}
	var payload proto.Message = &fractalv1.ResourceDeletedPayload{Id: id}
	if typ != fractalv1.Event_RESOURCE_DELETED {
		location, err := s.Get(context.WithoutCancel(ctx), id)
		if err != nil {
			return // deleted meanwhile, which is announced too
		}
		payload = location
	}
	s.events.Publish(events.Event{
		Topics: []string{events.TopicStorageLocations}, Type: typ,
		ResourceType: "StorageLocation", ResourceID: id, Payload: payload,
	})
}

func errNotFound(id string) error { return apierr.NotFound("storage location %q not found", id) }

func internal(err error) error {
	var e *apierr.Error
	if errors.As(err, &e) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apierr.Internal(err)
}

func readRow(ctx context.Context, q store.Querier, id string) (row, error) {
	r, err := scanRow(q.QueryRowContext(ctx, "SELECT "+columns+" FROM storage_locations l WHERE l.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return row{}, errNotFound(id)
	}
	return r, err
}

// allRows returns every location, ordered by ID.
func allRows(ctx context.Context, q store.Querier) ([]row, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+columns+" FROM storage_locations l ORDER BY l.id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []row
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) usage(ctx context.Context, q store.Querier) (map[string]Usage, error) {
	if s.usageFn == nil {
		return nil, nil
	}
	return s.usageFn(ctx, q)
}

// Get returns one location, or NOT_FOUND.
func (s *Service) Get(ctx context.Context, id string) (*fractalv1.StorageLocation, error) {
	var (
		r     row
		usage map[string]Usage
	)
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if r, err = readRow(ctx, tx, id); err != nil {
			return err
		}
		usage, err = s.usage(ctx, tx)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.resource(r, usage[id]), nil
}

// List returns a page of locations, the cursor of the next page (nil on the
// last one) and how many match cond in all. cond and order come from
// ListSchema.
func (s *Service) List(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	out []*fractalv1.StorageLocation, next *filter.Cursor, total int, err error,
) {
	q := store.Query{
		Select: filter.SQL{Text: columns},
		From:   filter.SQL{Text: "storage_locations l"},
		Where:  []filter.SQL{cond},
		Order:  order,
	}
	var (
		rows  []row
		usage map[string]Usage
	)
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if rows, next, err = store.Page(ctx, tx, q, after, size, scanRow); err != nil {
			return err
		}
		if total, err = store.Count(ctx, tx, q); err != nil {
			return err
		}
		usage, err = s.usage(ctx, tx)
		return err
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	for _, r := range rows {
		out = append(out, s.resource(r, usage[r.id]))
	}
	return out, next, total, nil
}

// Paths returns where every location is. It is fsaccess.Options.StorageLocations.
func (s *Service) Paths(ctx context.Context) ([]fsaccess.StoragePath, error) {
	rows, err := allRows(ctx, s.db.Reader())
	if err != nil {
		return nil, err
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	var out []fsaccess.StoragePath
	for _, r := range rows {
		h := s.health[r.id]
		out = append(out, fsaccess.StoragePath{
			ID: r.id, Path: r.path,
			Unreachable: h != nil && h.probed && h.State == fractalv1.StorageLocation_UNREACHABLE,
		})
	}
	return out, nil
}

// CheckDefaultLocation is part of settings.Options.Check: the default storage
// location, if there is one, exists.
func CheckDefaultLocation(ctx context.Context, q store.Querier, st *fractalv1.Settings) error {
	id := st.GetTranscoding().GetDefaultStorageLocationId()
	if id == "" {
		return nil
	}
	_, err := readRow(ctx, q, id)
	var e *apierr.Error
	if errors.As(err, &e) {
		return apierr.InvalidField("settings.transcoding.defaultStorageLocationId", "%q is not a storage location", id)
	}
	return err
}

// Candidate is what placing a job needs to know of a location.
type Candidate struct {
	ID        string
	IsDefault bool
	// Usable: enabled, and OK at the last probe.
	Usable bool
	// Writable: usable, and not full. Jobs already placed here wait without it.
	Writable bool
	// EffectiveAvailable is the free space less what is reserved and pending.
	EffectiveAvailable int64
}

// Candidates returns every location, by ID, as placement sees it now.
func (s *Service) Candidates(ctx context.Context, q store.Querier) ([]Candidate, error) {
	rows, err := allRows(ctx, q)
	if err != nil {
		return nil, err
	}
	usage, err := s.usage(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]Candidate, len(rows))
	for i, r := range rows {
		res := s.resource(r, usage[r.id])
		out[i] = Candidate{
			ID: r.id, IsDefault: r.isDefault, EffectiveAvailable: res.EffectiveAvailableBytes,
			Usable:   r.enabled && res.State == fractalv1.StorageLocation_OK,
			Writable: r.enabled && res.State == fractalv1.StorageLocation_OK && res.AvailableBytes > res.ReservedBytes,
		}
	}
	return out, nil
}

// Dir returns the directory of a location, after checking that it is the one:
// an unmounted drive leaves an empty directory that must not be written to.
func (s *Service) Dir(ctx context.Context, id string) (string, error) {
	r, err := readRow(ctx, s.db.Reader(), id)
	if err != nil {
		return "", internal(err)
	}
	err = s.bounded(ctx, "markerCheck", id, r.path, func() error { return checkMarker(r.path, id) })
	var e *apierr.Error
	switch {
	case errors.As(err, &e):
		return "", e
	case err != nil:
		return "", apierr.New(code.Code_UNAVAILABLE, "the storage location %q is not available", id)
	}
	return r.path, nil
}
