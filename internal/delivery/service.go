package delivery

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// TokenPrefix is what delivery tokens start with.
	TokenPrefix = "dt_"
	// tokenLifetime is how long a delivery token, and so a session, lasts.
	tokenLifetime = 8 * time.Hour

	flushInterval = time.Second
	sweepInterval = 5 * time.Second
)

// Options configures a Service.
type Options struct {
	Settings *settings.Service // required
	Auth     *auth.Service     // required
	Events   *events.Hub       // nil tells nobody
	// Locations and FS are where the renditions are and how the disk is read.
	Locations Locations        // required to serve media
	FS        *fsaccess.FS     // required to serve media
	Log       *slog.Logger     // nil discards
	Now       func() time.Time // nil = time.Now
}

// Service tracks playback sessions.
type Service struct {
	db       *store.DB
	settings *settings.Service
	auth     *auth.Service
	events   *events.Hub
	log      *slog.Logger
	nowFn    func() time.Time

	locations Locations
	fs        *fsaccess.FS
	sets      []SetsFunc

	mu      sync.Mutex
	pending map[string]*delivered // by session ID, not yet written
	cache   map[string]*media     // by rendition and revision
}

// New returns a Service on db. Register Authenticate for TokenPrefix,
// AccessChanged with auth and ItemsDeleting with the catalog.
func New(db *store.DB, opts Options) *Service {
	s := &Service{
		db: db, settings: opts.Settings, auth: opts.Auth, events: opts.Events, log: opts.Log, nowFn: opts.Now,
		locations: opts.Locations, fs: opts.FS, pending: map[string]*delivered{}, cache: map[string]*media{},
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.nowFn == nil {
		s.nowFn = time.Now
	}
	return s
}

func (s *Service) now() time.Time { return s.nowFn().Truncate(time.Microsecond) }

// Run writes counters, moves sessions on by the clock and clears old ones,
// until ctx ends. Call it once the database is migrated.
func (s *Service) Run(ctx context.Context) {
	flush, sweep := time.NewTicker(flushInterval), time.NewTicker(sweepInterval)
	defer flush.Stop()
	defer sweep.Stop()
	for {
		var err error
		select {
		case <-ctx.Done():
			if err = s.Flush(context.WithoutCancel(ctx)); err != nil {
				s.log.Warn("writing playback counters", "error", err)
			}
			return
		case <-flush.C:
			err = s.Flush(ctx)
		case <-sweep.C:
			err = s.Sweep(ctx)
		}
		if err != nil && ctx.Err() == nil {
			s.log.Warn("tracking playback sessions", "error", err)
		}
	}
}

// The states a session holds a stream in, and those it has finished in.
const (
	activeStates   = "(1, 2, 3, 4)"
	terminalStates = "(5, 6, 7)"
)

func terminal(state fractalv1.PlaybackSession_State) bool {
	return state == fractalv1.PlaybackSession_ENDED || state == fractalv1.PlaybackSession_TERMINATED ||
		state == fractalv1.PlaybackSession_EXPIRED
}

const sessionColumns = `p.id, p.user_id, p.auth_session_id, p.item_id, p.item_kind, p.library_id, p.summary, p.state, p.origin,
	p.device_name, p.device_id, p.client_name, p.client_version, p.ip_address, p.user_agent, p.position, p.duration,
	p.audio_language_code, p.subtitle_track_id, p.subtitles_enabled, p.video_profile_id, p.bitrate_bps, p.bytes_delivered,
	p.segment_count, p.token_prefix, p.termination_reason, p.terminated_by, p.termination_message, p.start_time,
	p.last_activity_time, p.expire_time, p.end_time, p.update_time`

// row is a session and what its item was, until the summary of today is added.
type row struct {
	out                       *fractalv1.PlaybackSession
	itemID, libraryID, stored string
}

func stamp(us int64) *timestamppb.Timestamp { return timestamppb.New(time.UnixMicro(us).UTC()) }

func scanSession(sc store.Scanner) (row, error) {
	var (
		out                                  fractalv1.PlaybackSession
		r                                    = row{out: &out}
		kind                                 int
		state, origin, reason                int32
		position, duration                   int64
		start, activity, expire, update, end sql.NullInt64
	)
	if err := sc.Scan(&out.Id, &out.UserId, &out.AuthSessionId, &r.itemID, &kind, &r.libraryID, &r.stored, &state, &origin,
		&out.DeviceName, &out.DeviceId, &out.ClientName, &out.ClientVersion, &out.IpAddress, &out.UserAgent, &position, &duration,
		&out.AudioLanguageCode, &out.SubtitleTrackId, &out.SubtitlesEnabled, &out.CurrentVideoProfileId, &out.CurrentBitrateBps,
		&out.BytesDelivered, &out.SegmentCount, &out.DeliveryTokenPrefix, &reason, &out.TerminatedByUserId, &out.TerminationMessage,
		&start, &activity, &expire, &end, &update); err != nil {
		return r, err
	}
	if kind == 1 {
		out.Item = &fractalv1.PlaybackSession_MovieId{MovieId: r.itemID}
	} else {
		out.Item = &fractalv1.PlaybackSession_EpisodeId{EpisodeId: r.itemID}
	}
	out.State, out.Origin = fractalv1.PlaybackSession_State(state), fractalv1.PlaybackSession_Origin(origin)
	out.TerminationReason = fractalv1.PlaybackSession_TerminationReason(reason)
	out.Position = durationpb.New(time.Duration(position) * time.Microsecond)
	out.Duration = durationpb.New(time.Duration(duration) * time.Microsecond)
	out.StartTime, out.LastActivityTime = stamp(start.Int64), stamp(activity.Int64)
	out.ExpireTime, out.UpdateTime = stamp(expire.Int64), stamp(update.Int64)
	if end.Valid {
		out.EndTime = stamp(end.Int64)
	}
	elapsed := max(time.Duration(activity.Int64-start.Int64)*time.Microsecond, time.Second)
	out.AverageBitrateBps = int64(float64(out.BytesDelivered) * 8 / elapsed.Seconds())
	return r, nil
}

// summarise adds what each session is of: as it is now, or as it was if the
// item has gone.
func summarise(ctx context.Context, q store.Querier, rows []row) ([]*fractalv1.PlaybackSession, error) {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.itemID
	}
	summaries, err := catalog.Summaries(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*fractalv1.PlaybackSession, len(rows))
	for i, r := range rows {
		out[i] = r.out
		if out[i].ItemSummary = summaries[r.itemID]; out[i].ItemSummary == nil {
			summary := &fractalv1.ItemSummary{}
			if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(r.stored), summary); err != nil {
				return nil, err
			}
			out[i].ItemSummary = summary
		}
	}
	return out, nil
}

func errNotFound(id string) error { return apierr.NotFound("playback session %q not found", id) }

func readSession(ctx context.Context, q store.Querier, id string) (row, error) {
	r, err := scanSession(q.QueryRowContext(ctx, "SELECT "+sessionColumns+" FROM playback_sessions p WHERE p.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, errNotFound(id)
	}
	return r, err
}

func (s *Service) session(ctx context.Context, q store.Querier, id string) (*fractalv1.PlaybackSession, string, error) {
	r, err := readSession(ctx, q, id)
	if err != nil {
		return nil, "", err
	}
	out, err := summarise(ctx, q, []row{r})
	if err != nil {
		return nil, "", err
	}
	return out[0], r.libraryID, nil
}

// changes is what a transaction did to sessions, to be announced after it.
type changes struct {
	created, updated, terminated []string
}

// write runs fn in a write transaction and announces what it changed.
func (s *Service) write(ctx context.Context, fn func(*sql.Tx, *changes) error) error {
	var c changes
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		c = changes{}
		return fn(tx, &c)
	})
	if err != nil {
		var e *apierr.Error
		if errors.As(err, &e) || ctx.Err() != nil {
			return err
		}
		return apierr.Internal(err)
	}
	s.publish(ctx, &c)
	return nil
}

func (s *Service) publish(ctx context.Context, c *changes) {
	if s.events == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	one := func(id string, typ fractalv1.Event_Type) {
		session, libraryID, err := s.session(ctx, s.db.Reader(), id)
		if err != nil {
			var e *apierr.Error
			if !errors.As(err, &e) {
				s.log.Warn("announcing a playback session", "session", id, "error", err)
			}
			return
		}
		event := events.Event{
			Topics: []string{events.PlaybackSessionsTopic(session.UserId), events.TopicPlaybackSessions},
			Type:   typ, ResourceType: "PlaybackSession", ResourceID: id, Payload: session, LibraryID: libraryID,
		}
		if typ == fractalv1.Event_PLAYBACK_TERMINATED {
			// Also to an owner who may no longer see the library: it says why
			// the stream stopped and nothing of what it was.
			event.LibraryID = ""
			event.Payload = &fractalv1.PlaybackTerminatedPayload{
				TerminationReason: session.TerminationReason, TerminationMessage: session.TerminationMessage,
			}
		}
		s.events.Publish(event)
	}
	for _, id := range c.created {
		one(id, fractalv1.Event_RESOURCE_CREATED)
	}
	for _, id := range c.updated {
		one(id, fractalv1.Event_RESOURCE_UPDATED)
	}
	for _, id := range c.terminated {
		one(id, fractalv1.Event_RESOURCE_UPDATED)
		one(id, fractalv1.Event_PLAYBACK_TERMINATED)
	}
}

// ending is how a session finishes.
type ending struct {
	state       fractalv1.PlaybackSession_State
	reason      fractalv1.PlaybackSession_TerminationReason
	by, message string
}

func terminated(reason fractalv1.PlaybackSession_TerminationReason) ending {
	return ending{state: fractalv1.PlaybackSession_TERMINATED, reason: reason}
}

// end finishes the sessions among the unfinished that match where.
func (s *Service) end(ctx context.Context, tx *sql.Tx, c *changes, e ending, where string, args ...any) error {
	ids, err := column(ctx, tx, "SELECT id FROM playback_sessions WHERE state IN "+activeStates+" AND ("+where+")", args...)
	if err != nil {
		return err
	}
	now := s.now().UnixMicro()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE playback_sessions SET state = ?, termination_reason = ?, terminated_by = ?,
			termination_message = ?, end_time = ?, update_time = ? WHERE id = ?`,
			int32(e.state), int32(e.reason), e.by, e.message, now, now, id); err != nil {
			return err
		}
		if e.state == fractalv1.PlaybackSession_TERMINATED {
			c.terminated = append(c.terminated, id)
		} else {
			c.updated = append(c.updated, id)
		}
	}
	return nil
}

func column(ctx context.Context, q store.Querier, query string, args ...any) ([]string, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// timers moves sessions on by the clock: expired, abandoned, idle.
func (s *Service) timers(ctx context.Context, tx *sql.Tx, c *changes) error {
	now := s.now()
	playback := s.settings.Current().GetPlayback()
	if err := s.end(ctx, tx, c, ending{state: fractalv1.PlaybackSession_EXPIRED, reason: fractalv1.PlaybackSession_TOKEN_EXPIRED},
		"expire_time <= ?", now.UnixMicro()); err != nil {
		return err
	}
	if err := s.end(ctx, tx, c, ending{state: fractalv1.PlaybackSession_ENDED, reason: fractalv1.PlaybackSession_IDLE_TIMEOUT},
		"last_activity_time <= ?", now.Add(-playback.GetSessionEndTimeout().AsDuration()).UnixMicro()); err != nil {
		return err
	}
	// Only a playing session goes idle: one that is paused has said so.
	idle, err := column(ctx, tx, "SELECT id FROM playback_sessions WHERE state = 2 AND last_activity_time <= ?",
		now.Add(-playback.GetSessionIdleTimeout().AsDuration()).UnixMicro())
	if err != nil {
		return err
	}
	for _, id := range idle {
		if _, err := tx.ExecContext(ctx, "UPDATE playback_sessions SET state = 4, update_time = ? WHERE id = ?",
			now.UnixMicro(), id); err != nil {
			return err
		}
		c.updated = append(c.updated, id)
	}
	return nil
}

// revalidate terminates the sessions of a user, or of everyone with "", whose
// sign-in has gone or whose user may no longer play what they are playing.
func (s *Service) revalidate(ctx context.Context, tx *sql.Tx, c *changes, userID string) error {
	now := s.now().UnixMicro()
	keys := s.settings.Current().GetAuth().GetAllowApiKeys()
	rows, err := tx.QueryContext(ctx, `SELECT p.id, p.library_id, u.enabled, u.role, u.permission_overrides, u.library_ids,
		CASE WHEN p.auth_session_id != '' THEN EXISTS (SELECT 1 FROM sessions s WHERE s.id = p.auth_session_id AND s.expire_time > ?)
		     ELSE EXISTS (SELECT 1 FROM api_keys k WHERE k.id = p.api_key_id AND (k.expire_time IS NULL OR k.expire_time > ?)) END,
		p.api_key_id != '',
		coalesce((SELECT k.permissions FROM api_keys k WHERE k.id = p.api_key_id), 'null')
		FROM playback_sessions p JOIN users u ON u.id = p.user_id
		WHERE p.state IN `+activeStates+` AND (? = '' OR p.user_id = ?)`, now, now, userID, userID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var signedOut, revoked []string
	for rows.Next() {
		var (
			id, library, overrides, libraries, keyPermissions string
			enabled, signedIn, byKey                          bool
			role                                              int32
		)
		if err := rows.Scan(&id, &library, &enabled, &role, &overrides, &libraries, &signedIn, &byKey, &keyPermissions); err != nil {
			return err
		}
		var change, visible, allowed []string
		if err := errors.Join(json.Unmarshal([]byte(overrides), &change), json.Unmarshal([]byte(libraries), &visible),
			json.Unmarshal([]byte(keyPermissions), &allowed)); err != nil {
			return err
		}
		switch {
		case !signedIn || byKey && !keys:
			signedOut = append(signedOut, id)
		case !enabled || !slices.Contains(auth.Resolve(fractalv1.Role(role), change), fractalv1.Permission_LIBRARY_READ) ||
			len(visible) > 0 && !slices.Contains(visible, library) ||
			// An empty list on a key means all of its owner's permissions.
			len(allowed) > 0 && !slices.Contains(allowed, fractalv1.Permission_LIBRARY_READ.String()):
			revoked = append(revoked, id)
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range signedOut {
		if err := s.end(ctx, tx, c, terminated(fractalv1.PlaybackSession_SIGNED_OUT), "id = ?", id); err != nil {
			return err
		}
	}
	for _, id := range revoked {
		if err := s.end(ctx, tx, c, terminated(fractalv1.PlaybackSession_PERMISSION_REVOKED), "id = ?", id); err != nil {
			return err
		}
	}
	return nil
}

// AccessChanged is for auth.Service.OnChange: streams that are no longer
// allowed stop at their next request.
func (s *Service) AccessChanged(userID string) {
	err := s.write(context.Background(), func(tx *sql.Tx, c *changes) error {
		return s.revalidate(context.Background(), tx, c, userID)
	})
	if err != nil {
		s.log.Error("ending streams that are no longer allowed", "user", userID, "error", err)
	}
}

// ItemsDeleting is a catalog.ItemsFunc: streams of a deleted item end.
func (s *Service) ItemsDeleting(ctx context.Context, tx *sql.Tx, itemIDs []string) (func(context.Context), error) {
	ids, err := json.Marshal(itemIDs)
	if err != nil {
		return nil, err
	}
	c := &changes{}
	err = s.end(ctx, tx, c, terminated(fractalv1.PlaybackSession_ITEM_DELETED), "item_id IN (SELECT value FROM json_each(?))", string(ids))
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) { s.publish(ctx, c) }, nil
}

// Sweep does what time does to sessions, and clears away the old ones.
func (s *Service) Sweep(ctx context.Context) error {
	if err := s.Flush(ctx); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx, c *changes) error {
		if err := s.timers(ctx, tx, c); err != nil {
			return err
		}
		if err := s.revalidate(ctx, tx, c, ""); err != nil {
			return err
		}
		keep := s.settings.Current().GetPlayback().GetSessionRetention().AsDuration()
		_, err := tx.ExecContext(ctx, "DELETE FROM playback_sessions WHERE state IN "+terminalStates+" AND end_time <= ?",
			s.now().Add(-keep).UnixMicro())
		return err
	})
}

// Shutdown terminates every stream as the server stops.
func (s *Service) Shutdown(ctx context.Context) error {
	if err := s.Flush(ctx); err != nil {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx, c *changes) error {
		return s.end(ctx, tx, c, terminated(fractalv1.PlaybackSession_SERVER_SHUTDOWN), "1")
	})
}
