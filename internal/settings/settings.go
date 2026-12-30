package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Options configures a Service.
type Options struct {
	Log *slog.Logger     // nil discards
	Now func() time.Time // nil = time.Now
	// Seed runs once, in the transaction that creates the settings row on a new
	// database. It may write other tables and change s (the seeded transcode
	// profiles set the default profile lists).
	Seed func(ctx context.Context, tx *sql.Tx, s *fractalv1.Settings) error
	// Check validates what the settings refer to in other tables, inside the
	// writing transaction, after the settings' own validation.
	Check func(ctx context.Context, q store.Querier, s *fractalv1.Settings) error
	// Events is told of each change. Nil tells nobody.
	Events *events.Hub
}

// Service is the Settings singleton.
type Service struct {
	db    *store.DB
	log   *slog.Logger
	nowFn func() time.Time
	opts  Options

	// mu serialises Update, and is held while subscribers are told, so that they
	// hear of changes in commit order.
	mu   sync.Mutex
	snap atomic.Pointer[fractalv1.Settings]

	subMu  sync.Mutex
	subs   []subscriber
	nextID int
}

type subscriber struct {
	id int
	fn func(Change)
}

// New returns a Service on db. Call Open once the database is migrated.
func New(db *store.DB, opts Options) *Service {
	s := &Service{db: db, log: opts.Log, nowFn: opts.Now, opts: opts}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.nowFn == nil {
		s.nowFn = time.Now
	}
	d := Defaults()
	s.snap.Store(d)
	return s
}

// now is the time of the clock, in the microseconds the database keeps.
func (s *Service) now() time.Time { return s.nowFn().Truncate(time.Microsecond) }

// Change is one committed update. Old and New are internal views (see the
// package comment) and hold the TMDB key: never log them or send them to a
// client.
type Change struct {
	Old, New *fractalv1.Settings
	Paths    []string // proto-name paths that differ, e.g. "transcoding.hardware_acceleration.mode"
}

// Touches reports whether a path of the change equals prefix or is under it.
func (c Change) Touches(prefix string) bool {
	for _, p := range c.Paths {
		if p == prefix || strings.HasPrefix(p, prefix+".") {
			return true
		}
	}
	return false
}

// UpdateOptions are the options of Update.
type UpdateOptions struct {
	// ValidateOnly does everything but keep the result: whatever fn wrote is
	// rolled back too.
	ValidateOnly bool
}

// stored is a row of the settings table.
type stored struct {
	s        *fractalv1.Settings // internal view without server_name, etag and update_time
	revision int64
	updated  time.Time
}

func etag(revision int64) string { return codec.ETag("settings", strconv.FormatInt(revision, 10)) }

// read loads the row. A missing row is an error: Open creates it.
func (s *Service) read(ctx context.Context, q store.Querier) (stored, error) {
	var (
		value, key string
		rev, upd   int64
	)
	err := q.QueryRowContext(ctx, "SELECT value, tmdb_api_key, revision, update_time FROM settings WHERE id = 1").Scan(&value, &key, &rev, &upd)
	if errors.Is(err, sql.ErrNoRows) {
		return stored{}, errors.New("settings: not initialised")
	}
	if err != nil {
		return stored{}, err
	}
	m := &fractalv1.Settings{}
	// A field that a later version removed must not stop the server starting.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(value), m); err != nil {
		return stored{}, fmt.Errorf("settings: decoding the stored value: %w", err)
	}
	m.TmdbApiKey = key
	normalise(m)
	return stored{s: m, revision: rev, updated: time.UnixMicro(upd).UTC()}, nil
}

// serverName reads the server's name, which server_meta holds.
func serverName(ctx context.Context, q store.Querier) (string, error) {
	name, _, err := store.GetMeta(ctx, q, store.MetaServerName)
	return name, err
}

// internalView is the settings as other packages see them: the stored view
// with the server name and the TMDB key.
func internalView(ctx context.Context, q store.Querier, st stored) (*fractalv1.Settings, error) {
	cur := clone(st.s)
	name, err := serverName(ctx, q)
	if err != nil {
		return nil, err
	}
	cur.ServerName = name
	return cur, nil
}

// resource is the view for API clients: no key, the hint, the etag and time.
func resource(cur *fractalv1.Settings, revision int64, updated time.Time) *fractalv1.Settings {
	out := clone(cur)
	out.TmdbApiKey = ""
	out.TmdbApiKeySet = cur.TmdbApiKey != ""
	out.TmdbApiKeyHint = keyHint(cur.TmdbApiKey)
	out.Etag = etag(revision)
	out.UpdateTime = timestamppb.New(updated)
	return out
}

// persisted is the part of the settings that the value column holds.
func persisted(cur *fractalv1.Settings) ([]byte, error) {
	m := clone(cur)
	m.ServerName, m.TmdbApiKey, m.TmdbApiKeySet, m.TmdbApiKeyHint = "", "", false, ""
	m.Etag, m.UpdateTime = "", nil
	return protojson.Marshal(m)
}

// Open creates the settings of a new database from Defaults (and Options.Seed)
// and loads them. Call it after the database is migrated. Seeding is tied to
// the creation of the row, so a seeded profile that was deleted is not made
// again.
func (s *Service) Open(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM settings").Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		st := Defaults()
		if s.opts.Seed != nil {
			if err := s.opts.Seed(ctx, tx, st); err != nil {
				return fmt.Errorf("seeding: %w", err)
			}
		}
		normalise(st)
		// The seed is code, so a failure here is a bug, found at start-up.
		if err := validate(st, st); err != nil {
			return fmt.Errorf("the default settings are invalid: %w", err)
		}
		if s.opts.Check != nil {
			if err := s.opts.Check(ctx, tx, st); err != nil {
				return fmt.Errorf("the default settings are invalid: %w", err)
			}
		}
		value, err := persisted(st)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO settings (id, value, tmdb_api_key, revision, update_time) VALUES (1, ?, ?, 1, ?)",
			string(value), st.TmdbApiKey, s.now().UnixMicro())
		return err
	})
	if err != nil {
		return err
	}
	st, err := s.read(ctx, s.db.Reader())
	if err != nil {
		return err
	}
	s.snap.Store(st.s)
	return nil
}

// Current returns the settings as the last start or update left them, as an
// internal view (it holds the TMDB key) but without server_name, which setup
// writes behind this service's back: read ServerInfo or Get for the name. The
// copy may be modified. Before Open it is Defaults.
func (s *Service) Current() *fractalv1.Settings { return clone(s.snap.Load()) }

// AuthSettings returns the auth settings in force. It is auth.Options.Settings.
func (s *Service) AuthSettings(context.Context) (*fractalv1.AuthSettings, error) {
	return proto.CloneOf(s.snap.Load().Auth), nil
}

// TMDBAPIKey returns the TMDB API key, or "" if there is none. It is for the
// TMDB client: never log it or send it to a client.
func (s *Service) TMDBAPIKey() string { return s.snap.Load().TmdbApiKey }

func internal(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var e *apierr.Error
	if errors.As(err, &e) {
		return err
	}
	return apierr.Internal(err)
}

// Get returns the settings as API clients see them.
func (s *Service) Get(ctx context.Context) (*fractalv1.Settings, error) {
	var out *fractalv1.Settings
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		st, err := s.read(ctx, tx)
		if err != nil {
			return err
		}
		cur, err := internalView(ctx, tx, st)
		if err != nil {
			return err
		}
		out = resource(cur, st.revision, st.updated)
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// errRollback ends a ValidateOnly update's transaction.
var errRollback = errors.New("settings: roll back")

// Update changes the settings in one transaction and returns the new settings as
// API clients see them.
//
// fn gets the current settings as an internal view, with etag and update_time
// set so that it can check the etag, and changes them in place. It may also
// write other tables in tx, and a change that it makes is kept or rolled back
// with the settings. The result is normalised, validated, checked
// (Options.Check) and, if it differs from before, written with a new etag.
// If nothing differs, nothing is written and the etag stays, but what fn wrote
// is kept. Subscribers are told after the commit.
func (s *Service) Update(ctx context.Context, o UpdateOptions, fn func(tx *sql.Tx, cur *fractalv1.Settings) error) (*fractalv1.Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var (
		result *fractalv1.Settings
		change *Change
		final  *fractalv1.Settings
	)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		st, err := s.read(ctx, tx)
		if err != nil {
			return err
		}
		cur, err := internalView(ctx, tx, st)
		if err != nil {
			return err
		}
		old := clone(cur)
		cur.Etag, cur.UpdateTime = etag(st.revision), timestamppb.New(st.updated)
		if err := fn(tx, cur); err != nil {
			return err
		}
		cur.Etag, cur.UpdateTime = "", nil
		cur.TmdbApiKeySet, cur.TmdbApiKeyHint = false, ""
		normalise(cur)
		if err := validate(cur, old); err != nil {
			return err
		}
		if s.opts.Check != nil {
			if err := s.opts.Check(ctx, tx, cur); err != nil {
				return err
			}
		}
		paths := diff(old, cur)
		revision, updated := st.revision, st.updated
		if len(paths) > 0 {
			revision, updated = st.revision+1, s.now()
		}
		result = resource(cur, revision, updated)
		if o.ValidateOnly {
			return errRollback
		}
		if len(paths) == 0 {
			return nil
		}
		value, err := persisted(cur)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE settings SET value = ?, tmdb_api_key = ?, revision = ?, update_time = ? WHERE id = 1",
			string(value), cur.TmdbApiKey, revision, updated.UnixMicro()); err != nil {
			return err
		}
		if cur.ServerName != old.ServerName {
			if err := store.SetMeta(ctx, tx, store.MetaServerName, cur.ServerName); err != nil {
				return err
			}
		}
		final = cur
		change = &Change{Old: old, New: clone(cur), Paths: paths}
		return nil
	})
	if errors.Is(err, errRollback) {
		return result, nil
	}
	if err != nil {
		return nil, internal(err)
	}
	if change != nil {
		snap := clone(final)
		snap.ServerName = ""
		s.snap.Store(snap)
		// The paths only: never a value, which may be the TMDB key.
		s.log.Info("settings updated", "paths", change.Paths)
		s.notify(*change)
		s.opts.Events.Publish(events.Event{
			Topics: []string{events.TopicSettings}, Type: fractalv1.Event_RESOURCE_UPDATED,
			ResourceType: "Settings", ResourceID: events.TopicSettings, Payload: result,
		})
	}
	return result, nil
}

// OnChange registers fn to be called after each committed change, in the order
// of the commits. See the package comment for what fn may do. remove
// unregisters it.
func (s *Service) OnChange(fn func(Change)) (remove func()) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	s.nextID++
	id := s.nextID
	s.subs = append(s.subs, subscriber{id, fn})
	return func() {
		s.subMu.Lock()
		defer s.subMu.Unlock()
		s.subs = slices.DeleteFunc(s.subs, func(x subscriber) bool { return x.id == id })
	}
}

func (s *Service) notify(c Change) {
	s.subMu.Lock()
	subs := slices.Clone(s.subs)
	s.subMu.Unlock()
	for _, sub := range subs {
		func() {
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("a settings subscriber panicked", "panic", fmt.Sprint(r))
				}
			}()
			sub.fn(Change{Old: clone(c.Old), New: clone(c.New), Paths: slices.Clone(c.Paths)})
		}()
	}
}
