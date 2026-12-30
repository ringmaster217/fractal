// Package markers keeps the markers of items (spec section 6.7): those people
// make, those read from chapters, and those detection finds, among them the
// intros that the episodes of a season share.
package markers

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

// durationSlack is how far past the probed end of a file a marker may reach.
const durationSlack = time.Second

// Options are a Service's dependencies.
type Options struct {
	Settings *settings.Service // required
	// Changed announces items whose markers changed.
	Changed func(ctx context.Context, itemIDs []string)
	Log     *slog.Logger
	Now     func() time.Time
}

// Service is the markers.
type Service struct {
	db *store.DB
	o  Options
	// detecting is held while a detection is worked out and written, so that of
	// two episodes finishing together one sees the other.
	detecting sync.Mutex
}

// New returns a Service.
func New(db *store.DB, o Options) *Service {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Changed == nil {
		o.Changed = func(context.Context, []string) {}
	}
	return &Service{db: db, o: o}
}

// Item names the movie or episode that a method is under.
type Item struct {
	ID    string
	Movie bool
}

func check(ctx context.Context, q store.Querier, v catalog.Viewer, item Item) (*catalog.Item, error) {
	found, err := catalog.LoadItem(ctx, q, v, item.ID)
	if err == nil && found.Movie != item.Movie {
		kind := "episode"
		if item.Movie {
			kind = "movie"
		}
		err = apierr.NotFound("%s %q not found", kind, item.ID)
	}
	return found, err
}

// marker is a row of markers.
type marker struct {
	id, itemID                     string
	movie                          bool
	kind, source                   int32
	start, end                     int64 // microseconds
	skipTo                         sql.NullInt64
	confidence                     float64
	taskID                         string
	enabled                        bool
	revision, createTime, modified int64
}

const (
	columns = `m.id, m.item_id, i.kind = 1, m.type, m.source, m.start_us, m.end_us, m.skip_to_us, m.confidence, m.task_id,
	m.enabled, m.revision, m.create_time, m.update_time`
	tables = "markers m JOIN items i ON i.id = m.item_id"
)

func scanMarker(sc store.Scanner) (*marker, error) {
	var m marker
	return &m, sc.Scan(&m.id, &m.itemID, &m.movie, &m.kind, &m.source, &m.start, &m.end, &m.skipTo, &m.confidence, &m.taskID,
		&m.enabled, &m.revision, &m.createTime, &m.modified)
}

func (m *marker) etag() string {
	return codec.ETag(m.id, strconv.FormatInt(m.createTime, 10), strconv.FormatInt(m.revision, 10))
}

func micros(us int64) *durationpb.Duration {
	return durationpb.New(time.Duration(us) * time.Microsecond)
}

func (m *marker) message() *fractalv1.Marker {
	out := &fractalv1.Marker{
		Id: m.id, Type: fractalv1.Marker_Type(m.kind), StartTime: micros(m.start), EndTime: micros(m.end), SkipToTime: micros(m.end),
		Source: fractalv1.Marker_Source(m.source), Confidence: m.confidence, ProducedByTaskId: m.taskID, Enabled: m.enabled,
		CreateTime: timestamppb.New(time.UnixMicro(m.createTime)), UpdateTime: timestamppb.New(time.UnixMicro(m.modified)),
		Etag: m.etag(),
	}
	if m.skipTo.Valid {
		out.SkipToTime = micros(m.skipTo.Int64)
	}
	if m.movie {
		out.Item = &fractalv1.Marker_MovieId{MovieId: m.itemID}
	} else {
		out.Item = &fractalv1.Marker_EpisodeId{EpisodeId: m.itemID}
	}
	return out
}

func errNotFound(id string) error { return apierr.NotFound("marker %q not found", id) }

func load(ctx context.Context, q store.Querier, itemID, id string) (*marker, error) {
	m, err := scanMarker(q.QueryRowContext(ctx, "SELECT "+columns+" FROM "+tables+" WHERE m.id = ? AND m.item_id = ?", id, itemID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound(id)
	}
	return m, err
}

func internal(err error) error {
	if err == nil {
		return nil
	}
	return apierr.From(err)
}

// Get returns one marker of an item.
func (s *Service) Get(ctx context.Context, v catalog.Viewer, item Item, id string) (*fractalv1.Marker, error) {
	var out *fractalv1.Marker
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		m, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		out = m.message()
		return nil
	})
	return out, internal(err)
}

var listSchema = &filter.Schema{
	Fields:       map[string]filter.Field{"startTime": {Column: "m.start_us", Type: filter.Duration, Sortable: true, NotNull: true}},
	Key:          []string{"m.id"},
	DefaultOrder: "startTime",
}

// List returns a page of an item's markers, in the order they come in it.
func (s *Service) List(ctx context.Context, v catalog.Viewer, item Item, after filter.Cursor, size int) (
	[]*fractalv1.Marker, *filter.Cursor, int, error,
) {
	order, err := listSchema.Order("")
	if err != nil {
		return nil, nil, 0, apierr.Internal(err)
	}
	q := store.Query{
		Select: filter.SQL{Text: columns}, From: filter.SQL{Text: tables},
		Where: []filter.SQL{{Text: "m.item_id = ?", Args: []any{item.ID}}}, Order: order,
	}
	var (
		out   []*fractalv1.Marker
		next  *filter.Cursor
		total int
	)
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		var rows []*marker
		rows, next, err = store.Page(ctx, tx, q, after, size, scanMarker)
		if err != nil {
			return err
		}
		for _, m := range rows {
			out = append(out, m.message())
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return out, next, total, nil
}

// valid checks a marker's times against the file they are of. field is where
// the marker is in the request.
func valid(m *fractalv1.Marker, duration time.Duration, field string) error {
	if t := m.GetType(); t == fractalv1.Marker_TYPE_UNSPECIFIED || fractalv1.Marker_Type_name[int32(t)] == "" {
		return apierr.InvalidField(field+"type", "is required")
	}
	if m.StartTime == nil {
		return apierr.InvalidField(field+"startTime", "is required")
	}
	if m.EndTime == nil {
		return apierr.InvalidField(field+"endTime", "is required")
	}
	start, end := m.StartTime.AsDuration(), m.EndTime.AsDuration()
	switch {
	case start < 0:
		return apierr.InvalidField(field+"startTime", "must not be negative")
	case end <= start:
		return apierr.InvalidField(field+"endTime", "must be after startTime")
	case duration > 0 && end > duration+durationSlack:
		return apierr.InvalidField(field+"endTime", "is after the end of the file, at %v", duration)
	}
	if m.SkipToTime != nil {
		if to := m.SkipToTime.AsDuration(); to < start || duration > 0 && to > duration+durationSlack {
			return apierr.InvalidField(field+"skipToTime", "must be between startTime and the end of the file")
		}
	}
	return nil
}

func insert(ctx context.Context, tx *sql.Tx, m *marker, now int64) error {
	m.id = store.NewID(store.PrefixMarker)
	m.revision, m.createTime, m.modified = 1, now, now
	_, err := tx.ExecContext(ctx, `INSERT INTO markers (id, item_id, type, start_us, end_us, skip_to_us, source, confidence,
			task_id, enabled, create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.id, m.itemID, m.kind, m.start, m.end, m.skipTo, m.source, m.confidence, m.taskID, m.enabled, now, now)
	return err
}

func save(ctx context.Context, tx *sql.Tx, m *marker, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE markers SET type = ?, start_us = ?, end_us = ?, skip_to_us = ?, source = ?,
			confidence = ?, task_id = ?, enabled = ?, revision = revision + 1, update_time = ? WHERE id = ?`,
		m.kind, m.start, m.end, m.skipTo, m.source, m.confidence, m.taskID, m.enabled, now, m.id)
	return err
}

// Create adds a marker that a person made.
func (s *Service) Create(ctx context.Context, v catalog.Viewer, item Item, in *fractalv1.Marker) (*fractalv1.Marker, error) {
	var out *fractalv1.Marker
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		found, err := check(ctx, tx, v, item)
		if err != nil {
			return err
		}
		if in == nil {
			return apierr.InvalidField("marker", "is required")
		}
		if err := valid(in, found.Source.GetDuration().AsDuration(), "marker."); err != nil {
			return err
		}
		m := &marker{
			itemID: item.ID, kind: int32(in.Type), source: int32(fractalv1.Marker_MANUAL), enabled: true,
			start: in.StartTime.AsDuration().Microseconds(), end: in.EndTime.AsDuration().Microseconds(),
		}
		if in.SkipToTime != nil {
			m.skipTo = sql.NullInt64{Int64: in.SkipToTime.AsDuration().Microseconds(), Valid: true}
		}
		if err := insert(ctx, tx, m, s.o.Now().UnixMicro()); err != nil {
			return err
		}
		m.movie = item.Movie
		out = m.message()
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	return out, nil
}

var updatable = []string{"type", "start_time", "end_time", "skip_to_time", "enabled"}

// Update changes a marker. What a person has touched is theirs from then on:
// detection leaves it, and others of its type, alone.
func (s *Service) Update(ctx context.Context, v catalog.Viewer, item Item, id string, in *fractalv1.Marker,
	mask *fieldmaskpb.FieldMask,
) (*fractalv1.Marker, error) {
	var out *fractalv1.Marker
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		found, err := check(ctx, tx, v, item)
		if err != nil {
			return err
		}
		m, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(m.etag(), in.GetEtag()); err != nil {
			return err
		}
		next := m.message()
		// A skip time that was not set follows the end.
		if !m.skipTo.Valid {
			next.SkipToTime = nil
		}
		applied, err := codec.ApplyUpdate(next, in, mask)
		if err != nil {
			return err
		}
		for _, path := range applied {
			if !slices.Contains(updatable, path) {
				return apierr.InvalidField("updateMask", "%s cannot be changed", path)
			}
		}
		if err := valid(next, found.Source.GetDuration().AsDuration(), "marker."); err != nil {
			return err
		}
		m.kind, m.enabled = int32(next.Type), next.Enabled
		m.start, m.end = next.StartTime.AsDuration().Microseconds(), next.EndTime.AsDuration().Microseconds()
		m.skipTo = sql.NullInt64{Int64: next.SkipToTime.AsDuration().Microseconds(), Valid: next.SkipToTime != nil}
		m.source, m.confidence, m.taskID = int32(fractalv1.Marker_MANUAL), 0, ""
		now := s.o.Now().UnixMicro()
		if err := save(ctx, tx, m, now); err != nil {
			return err
		}
		updated, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		out = updated.message()
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	return out, nil
}

// Delete removes a marker. One that the server made is not made there again.
func (s *Service) Delete(ctx context.Context, v catalog.Viewer, item Item, id, etag string) error {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		m, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(m.etag(), etag); err != nil {
			return err
		}
		if m.source != int32(fractalv1.Marker_MANUAL) {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO dismissed_markers (item_id, type, start_us, end_us,
					source_size, source_mtime) SELECT id, ?, ?, ?, file_size, file_mtime FROM items WHERE id = ?`,
				m.kind, m.start, m.end, item.ID); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM markers WHERE id = ?", id)
		return err
	})
	if err != nil {
		return internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	return nil
}

// ItemsFileChanged is a catalog.ItemsFunc: what was found in a file that has
// been replaced says nothing of the new one. What people made stays.
func (s *Service) ItemsFileChanged(ctx context.Context, tx *sql.Tx, itemIDs []string) (func(context.Context), error) {
	for _, id := range itemIDs {
		for _, query := range []string{
			`DELETE FROM markers WHERE item_id = ? AND source != ` + strconv.Itoa(int(fractalv1.Marker_MANUAL)) + `
				AND EXISTS (SELECT 1 FROM marker_analyses a JOIN items i ON i.id = a.item_id WHERE a.item_id = markers.item_id
					AND (i.file_size != a.source_size OR i.file_mtime != a.source_mtime))`,
			`DELETE FROM dismissed_markers WHERE item_id = ? AND EXISTS (SELECT 1 FROM items i WHERE i.id = dismissed_markers.item_id
				AND (i.file_size != dismissed_markers.source_size OR i.file_mtime != dismissed_markers.source_mtime))`,
			`DELETE FROM marker_analyses WHERE item_id = ? AND EXISTS (SELECT 1 FROM items i WHERE i.id = marker_analyses.item_id
				AND (i.file_size != marker_analyses.source_size OR i.file_mtime != marker_analyses.source_mtime))`,
		} {
			if _, err := tx.ExecContext(ctx, query, id); err != nil {
				return nil, err
			}
		}
	}
	return func(context.Context) {}, nil
}
