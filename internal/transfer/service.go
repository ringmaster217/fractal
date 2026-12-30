package transfer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/storage"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/subtitles"
	"github.com/ringmaster217/fractal/internal/transcode"
)

// lifetime is how long an export is kept.
const lifetime = 7 * 24 * time.Hour

// Options are a Service's dependencies, all required but Log, Now and Limits.
type Options struct {
	DataDir    string
	FS         *fsaccess.FS
	Operations *operation.Runner
	Settings   *settings.Service
	Auth       *auth.Service
	Library    *catalog.Service
	Locations  *storage.Service
	Profiles   *transcode.Profiles
	Workers    *transcode.Workers
	Subtitles  *subtitles.Service
	Log        *slog.Logger
	Now        func() time.Time
	Limits     Limits
}

// Service is exports and imports.
type Service struct {
	db *store.DB
	o  Options

	importing sync.Mutex // one import runs at a time
}

// New returns a Service on db. Call Open once the database is migrated.
func New(db *store.DB, o Options) *Service {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	o.Limits = o.Limits.withDefaults()
	return &Service{db: db, o: o}
}

func (s *Service) now() time.Time { return s.o.Now().Truncate(time.Microsecond).UTC() }

func (s *Service) dir() string { return filepath.Join(s.o.DataDir, "exports") }

func (s *Service) archive(id string) string { return filepath.Join(s.dir(), id+".tar.zst") }

// scratch is where imports are unpacked.
func (s *Service) scratch() string { return filepath.Join(s.o.DataDir, "imports") }

// Open marks what the last stop cut short, and clears up after it.
func (s *Service) Open(ctx context.Context) error {
	if err := os.RemoveAll(s.scratch()); err != nil {
		return err
	}
	failure := &statuspb.Status{Code: int32(code.Code_ABORTED), Message: operation.InterruptedMessage}
	exports, err := s.ids(ctx, "SELECT id FROM exports WHERE state = ?", int32(fractalv1.Export_RUNNING))
	if err != nil {
		return err
	}
	for _, id := range exports {
		if err := s.changeExport(ctx, id, func(e *fractalv1.Export) { e.State, e.Error = fractalv1.Export_FAILED, failure }); err != nil {
			return err
		}
		if err := removeFiles(s.archive(id), s.archive(id)+".part"); err != nil {
			return err
		}
	}
	imports, err := s.ids(ctx, "SELECT id FROM imports WHERE state = ?", int32(fractalv1.Import_RUNNING))
	if err != nil {
		return err
	}
	for _, id := range imports {
		if err := s.changeImport(ctx, id, func(i *fractalv1.Import) { i.State, i.Error = fractalv1.Import_FAILED, failure }); err != nil {
			return err
		}
	}
	return s.expire(ctx)
}

// Run removes exports as they expire, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := s.expire(ctx); err != nil && ctx.Err() == nil {
				s.o.Log.Warn("removing expired exports", "error", err)
			}
		}
	}
}

func removeFiles(paths ...string) error {
	var errs []error
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) expire(ctx context.Context) error {
	ids, err := s.ids(ctx, "SELECT id FROM exports WHERE state = ? AND expire_time <= ?",
		int32(fractalv1.Export_SUCCEEDED), s.now().UnixMicro())
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err := removeFiles(s.archive(id)); err != nil {
			return err
		}
		if err := s.changeExport(ctx, id, func(e *fractalv1.Export) { e.State = fractalv1.Export_EXPIRED }); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ids(ctx context.Context, query string, args ...any) ([]string, error) {
	found, err := rows(ctx, s.db.Reader(), query, args...)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range found {
		out = append(out, fmt.Sprint(r["id"]))
	}
	return out, nil
}

func internal(err error) error {
	var e *apierr.Error
	if err == nil || errors.As(err, &e) {
		return err
	}
	return apierr.Internal(err)
}

// ---- exports

var userScopes = []fractalv1.Export_Scope{fractalv1.Export_USERS, fractalv1.Export_WATCH_STATES}

// ExportListSchema is what ListExports filters and sorts by.
var ExportListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":              {Column: "id", Type: filter.String, Sortable: true, NotNull: true},
		"state":           {Column: "state", Type: filter.Enum, Enum: fractalv1.Export_State(0).Descriptor()},
		"createdByUserId": {Column: "created_by", Type: filter.String, NotNull: true},
		"createTime":      {Column: "create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"expireTime":      {Column: "expire_time", Type: filter.Timestamp, Sortable: true},
	},
	Key:          []string{"id"},
	DefaultOrder: "createTime desc",
}

// ImportListSchema is what ListImports filters and sorts by.
var ImportListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":              {Column: "id", Type: filter.String, Sortable: true, NotNull: true},
		"state":           {Column: "state", Type: filter.Enum, Enum: fractalv1.Import_State(0).Descriptor()},
		"createdByUserId": {Column: "created_by", Type: filter.String, NotNull: true},
		"createTime":      {Column: "create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"id"},
	DefaultOrder: "createTime desc",
}

func (s *Service) checkScopes(field string, scopes []fractalv1.Export_Scope) ([]fractalv1.Export_Scope, error) {
	out := slices.Clone(scopes)
	slices.Sort(out)
	out = slices.Compact(out)
	for _, scope := range out {
		if _, ok := fractalv1.Export_Scope_name[int32(scope)]; !ok || scope == fractalv1.Export_SCOPE_UNSPECIFIED {
			return nil, apierr.InvalidField(field, "has an unknown scope")
		}
	}
	return out, nil
}

// CreateExport starts an export and returns its operation, whose response is
// the Export. With validateOnly the operation is done and nothing is made.
func (s *Service) CreateExport(ctx context.Context, caller string, in *fractalv1.Export, validateOnly bool) (*fractalv1.Operation, error) {
	scopes, err := s.checkScopes("export.scopes", in.GetScopes())
	if err != nil {
		return nil, err
	}
	if len(scopes) == 0 {
		return nil, apierr.InvalidField("export.scopes", "is required")
	}
	users := slices.Compact(slices.Sorted(slices.Values(in.GetUserIds())))
	for _, id := range users {
		if _, err := s.o.Auth.GetUser(ctx, s.db.Reader(), id); err != nil {
			return nil, apierr.InvalidField("export.userIds", "there is no user %q", id)
		}
	}
	return s.start(ctx, caller, "", &fractalv1.Export{
		Scopes: scopes, UserIds: users, IncludeCredentials: in.GetIncludeCredentials(),
	}, validateOnly)
}

// ExportUserData starts an export of one user's record and watch states, which
// that user can then read.
func (s *Service) ExportUserData(ctx context.Context, caller, userID string) (*fractalv1.Operation, error) {
	if _, err := s.o.Auth.GetUser(ctx, s.db.Reader(), userID); err != nil {
		return nil, internal(err)
	}
	return s.start(ctx, caller, userID, &fractalv1.Export{Scopes: userScopes, UserIds: []string{userID}}, false)
}

func (s *Service) start(ctx context.Context, caller, subject string, e *fractalv1.Export, validateOnly bool) (*fractalv1.Operation, error) {
	now := s.now()
	e.State, e.FormatVersion = fractalv1.Export_RUNNING, FormatVersion
	e.CreatedByUserId, e.CreateTime = caller, timestamppb.New(now)
	if validateOnly {
		e.State = fractalv1.Export_STATE_UNSPECIFIED
		packed, err := anypb.New(e)
		if err != nil {
			return nil, internal(err)
		}
		return &fractalv1.Operation{Done: true, Result: &fractalv1.Operation_Response{Response: packed}}, nil
	}
	e.Id = store.NewID(store.PrefixExport)
	e.ContentPath = "/v1/exports/" + e.Id + "/content"
	value, err := protojson.Marshal(e)
	if err != nil {
		return nil, internal(err)
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO exports (id, value, state, created_by, subject, create_time) VALUES (?, ?, ?, ?, ?, ?)",
			e.Id, string(value), int32(e.State), caller, subject, now.UnixMicro())
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	id := e.Id
	op, err := operation.Start(ctx, s.o.Operations, caller, &fractalv1.ExportMetadata{ExportId: id},
		func(ctx context.Context, _ *operation.Op[*fractalv1.ExportMetadata]) (*fractalv1.Export, error) {
			return s.runExport(ctx, id, subject)
		})
	if err != nil {
		return nil, err
	}
	return op, nil
}

func (s *Service) changeExport(ctx context.Context, id string, change func(*fractalv1.Export)) error {
	return s.db.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		e, err := readExport(ctx, tx, id)
		if err != nil {
			return err
		}
		change(e)
		value, err := protojson.Marshal(e)
		if err != nil {
			return err
		}
		var expires any
		if e.ExpireTime != nil {
			expires = e.ExpireTime.AsTime().UnixMicro()
		}
		_, err = tx.ExecContext(ctx, "UPDATE exports SET value = ?, state = ?, expire_time = ? WHERE id = ?",
			string(value), int32(e.State), expires, id)
		return err
	})
}

func readExport(ctx context.Context, q store.Querier, id string) (*fractalv1.Export, error) {
	var value string
	err := q.QueryRowContext(context.WithoutCancel(ctx), "SELECT value FROM exports WHERE id = ?", id).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("export %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	e := &fractalv1.Export{}
	return e, protojson.Unmarshal([]byte(value), e)
}

// present shows an export whose time has come as expired, whether or not its
// file has been removed yet.
func (s *Service) present(e *fractalv1.Export) *fractalv1.Export {
	if e.State == fractalv1.Export_SUCCEEDED && !s.now().Before(e.ExpireTime.AsTime()) {
		e.State = fractalv1.Export_EXPIRED
	}
	return e
}

// GetExport returns an export. Without all, only the caller's own data: any
// other, and one that is not there, is PERMISSION_DENIED.
func (s *Service) GetExport(ctx context.Context, caller, id string, all bool) (*fractalv1.Export, error) {
	if !all {
		var subject string
		err := s.db.Reader().QueryRowContext(ctx, "SELECT subject FROM exports WHERE id = ?", id).Scan(&subject)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, internal(err)
		}
		if subject != caller {
			return nil, apierr.PermissionDenied("this needs SERVER_MANAGE")
		}
	}
	e, err := readExport(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, internal(err)
	}
	return s.present(e), nil
}

// ExportContent returns where the archive of an export that has one is kept.
func (s *Service) ExportContent(ctx context.Context, caller, id string, all bool) (string, error) {
	e, err := s.GetExport(ctx, caller, id, all)
	if err != nil {
		return "", err
	}
	switch e.State {
	case fractalv1.Export_SUCCEEDED:
		return s.archive(e.Id), nil
	case fractalv1.Export_RUNNING:
		return "", apierr.FailedPrecondition("the export is still being made")
	default:
		return "", apierr.NotFound("export %q has no content", id)
	}
}

func list[T proto.Message](ctx context.Context, db *store.DB, table string, cond filter.SQL, order filter.Order, after filter.Cursor,
	size int, blank func() T,
) (out []T, next *filter.Cursor, total int, err error) {
	q := store.Query{
		Select: filter.SQL{Text: "value"}, From: filter.SQL{Text: table}, Where: []filter.SQL{cond}, Order: order,
	}
	err = db.Read(ctx, func(tx *sql.Tx) error {
		out, next, err = store.Page(ctx, tx, q, after, size, func(sc store.Scanner) (T, error) {
			var value string
			m := blank()
			if err := sc.Scan(&value); err != nil {
				return m, err
			}
			return m, protojson.Unmarshal([]byte(value), m)
		})
		if err != nil {
			return err
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	return out, next, total, internal(err)
}

// ListExports returns a page of exports.
func (s *Service) ListExports(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	[]*fractalv1.Export, *filter.Cursor, int, error,
) {
	out, next, total, err := list(ctx, s.db, "exports", cond, order, after, size,
		func() *fractalv1.Export { return &fractalv1.Export{} })
	for _, e := range out {
		s.present(e)
	}
	return out, next, total, err
}

// DeleteExport removes an export, stopping it if it is being made.
func (s *Service) DeleteExport(ctx context.Context, id string) error {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, "DELETE FROM exports WHERE id = ?", id)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			if err == nil {
				err = apierr.NotFound("export %q not found", id)
			}
			return err
		}
		return nil
	})
	if err != nil {
		return internal(err)
	}
	return internal(removeFiles(s.archive(id), s.archive(id)+".part"))
}
