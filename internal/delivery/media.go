package delivery

// Who a media request is from and which session it belongs to (spec section
// 10.2).

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// SessionHeader names the session a request with a bearer token belongs to.
const SessionHeader = "X-Playback-Session"

func errGone() error { return apierr.Unauthenticated("the playback session is over") }

// tokenSession is the unfinished session a delivery token stands for.
type tokenSession struct {
	id, user, item, library string
	state                   fractalv1.PlaybackSession_State
}

func (s *Service) byToken(ctx context.Context, token string) (tokenSession, error) {
	var (
		t       tokenSession
		state   int32
		expire  int64
		enabled bool
	)
	if !strings.HasPrefix(token, TokenPrefix) {
		return t, apierr.Unauthenticated("the token is not recognised")
	}
	sum := sha256.Sum256([]byte(token))
	err := s.db.Reader().QueryRowContext(ctx, `SELECT p.id, p.user_id, p.item_id, p.library_id, p.state, p.expire_time, u.enabled
		FROM playback_sessions p JOIN users u ON u.id = p.user_id WHERE p.token_hash = ?`, sum[:]).
		Scan(&t.id, &t.user, &t.item, &t.library, &state, &expire, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return t, apierr.Unauthenticated("the token is not recognised")
	}
	if err != nil {
		return t, apierr.Internal(err)
	}
	t.state = fractalv1.PlaybackSession_State(state)
	if terminal(t.state) || expire <= s.now().UnixMicro() || !enabled {
		return t, errGone()
	}
	return t, nil
}

// Authenticate is the auth.Verifier of delivery tokens: as a bearer one is
// refused wherever a user's is needed, and accepted where media is.
func (s *Service) Authenticate(ctx context.Context, token string) (*auth.Principal, error) {
	t, err := s.byToken(ctx, token)
	if err != nil {
		return nil, err
	}
	return &auth.Principal{Plane: auth.PlaneDelivery, UserID: t.user, ItemID: t.item}, nil
}

// Grant is a media request that has been let in.
type Grant struct {
	s       *Service
	session string // "" for a request no session is made for
	item    string
}

// SessionID is the session the request counts towards, if any.
func (g *Grant) SessionID() string { return g.session }

// Authorize lets in a request for the media of an item, or says why not:
// UNAUTHENTICATED for a bad credential or a finished session,
// PERMISSION_DENIED for one that is not for this, NOT_FOUND for an item the
// caller may not see. segment says that media is asked for, not a list of it:
// a bearer request without a session then gets one.
func (s *Service) Authorize(ctx context.Context, r *http.Request, client Client, itemID string, segment bool) (*Grant, error) {
	var (
		token  = r.URL.Query().Get("token")
		header = r.Header.Get("Authorization")
		caller *auth.Principal
	)
	if token == "" {
		if scheme, bearer, ok := strings.Cut(header, " "); ok && strings.EqualFold(scheme, "Bearer") &&
			strings.HasPrefix(strings.TrimSpace(bearer), TokenPrefix) {
			token = strings.TrimSpace(bearer)
		}
	}
	var session tokenSession
	switch {
	case token != "":
		var err error
		if session, err = s.byToken(ctx, token); err != nil {
			return nil, err
		}
		if session.item != itemID {
			return nil, apierr.PermissionDenied("the token is for another item")
		}
	default:
		var err error
		if caller, err = s.auth.Authenticate(ctx, header); err != nil {
			return nil, err
		}
		if caller.Plane != auth.PlaneUser || !caller.Has(fractalv1.Permission_LIBRARY_READ) {
			return nil, apierr.PermissionDenied("this credential cannot be used here")
		}
		if _, err := catalog.LoadItem(ctx, s.db.Reader(), catalog.ViewerOf(caller), itemID); err != nil {
			return nil, internal(err)
		}
		if named := r.Header.Get(SessionHeader); named != "" {
			if session, err = s.byID(ctx, caller, named, itemID); err != nil {
				return nil, err
			}
		} else {
			if session, err = s.implicit(ctx, caller, client, itemID, segment); err != nil {
				return nil, err
			}
		}
	}
	if token != "" {
		// The item may have gone from view since the session was made.
		var visible bool
		if err := s.db.Reader().QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM items WHERE id = ? AND missing_since IS NULL)",
			itemID).Scan(&visible); err != nil {
			return nil, apierr.Internal(err)
		}
		if !visible {
			return nil, apierr.NotFound("item %q not found", itemID)
		}
	}
	// The first segment, or the first after a gap, makes it playing.
	if segment && (session.state == fractalv1.PlaybackSession_STARTING || session.state == fractalv1.PlaybackSession_IDLE) {
		err := s.write(ctx, func(tx *sql.Tx, c *changes) error {
			res, err := tx.ExecContext(ctx, `UPDATE playback_sessions SET state = 2, last_activity_time = ?, update_time = ?
				WHERE id = ? AND state IN (1, 4)`, s.now().UnixMicro(), s.now().UnixMicro(), session.id)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err != nil || n == 0 {
				return err
			}
			c.updated = append(c.updated, session.id)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return &Grant{s: s, session: session.id, item: itemID}, nil
}

// byID is the session a caller names, which must be theirs, of the item and
// unfinished.
func (s *Service) byID(ctx context.Context, caller *auth.Principal, id, itemID string) (tokenSession, error) {
	t := tokenSession{id: id, item: itemID}
	var (
		state  int32
		expire int64
	)
	err := s.db.Reader().QueryRowContext(ctx,
		"SELECT state, expire_time FROM playback_sessions WHERE id = ? AND user_id = ? AND item_id = ?", id, caller.UserID, itemID).
		Scan(&state, &expire)
	if errors.Is(err, sql.ErrNoRows) {
		return t, apierr.PermissionDenied("the session is not one of yours for this item")
	}
	if err != nil {
		return t, apierr.Internal(err)
	}
	t.state = fractalv1.PlaybackSession_State(state)
	if terminal(t.state) || expire <= s.now().UnixMicro() {
		return t, errGone()
	}
	return t, nil
}

// implicit finds the session synthesised for this credential, device and item,
// making one for the first segment. One that was terminated stays so while it
// is remembered.
func (s *Service) implicit(ctx context.Context, caller *auth.Principal, client Client, itemID string, create bool,
) (tokenSession, error) {
	find := func(q store.Querier) (tokenSession, bool, error) {
		t := tokenSession{item: itemID}
		var (
			state  int32
			expire int64
		)
		err := q.QueryRowContext(ctx, `SELECT id, state, expire_time FROM playback_sessions WHERE origin = 2 AND user_id = ?
			AND item_id = ? AND auth_session_id = ? AND api_key_id = ? AND user_agent = ? ORDER BY start_time DESC, id DESC LIMIT 1`,
			caller.UserID, itemID, caller.SessionID, caller.APIKeyID, clip(client.UserAgent, 500)).Scan(&t.id, &state, &expire)
		if errors.Is(err, sql.ErrNoRows) {
			return t, false, nil
		}
		if err != nil {
			return t, false, apierr.Internal(err)
		}
		t.state = fractalv1.PlaybackSession_State(state)
		switch {
		case t.state == fractalv1.PlaybackSession_TERMINATED:
			return t, false, errGone()
		case terminal(t.state) || expire <= s.now().UnixMicro():
			return tokenSession{item: itemID}, false, nil
		}
		return t, true, nil
	}
	t, found, err := find(s.db.Reader())
	if err != nil || found || !create {
		return t, err
	}
	err = s.write(ctx, func(tx *sql.Tx, c *changes) error {
		var err error
		if t, found, err = find(tx); err != nil || found {
			return err
		}
		t.state = fractalv1.PlaybackSession_STARTING
		t.id, err = s.open(ctx, tx, c, opening{
			caller: caller, itemID: itemID, client: client, origin: fractalv1.PlaybackSession_IMPLICIT,
			request: &fractalv1.CreatePlaybackSessionRequest{},
		})
		return err
	})
	return t, err
}

// delivered is what a session has been sent since it was last written.
type delivered struct {
	bytes, segments int64
	profile         string
	at              time.Time
}

// Delivered counts a response. videoProfileID is the rung a video segment came
// from, "" otherwise.
func (g *Grant) Delivered(bytes int64, segment bool, videoProfileID string) {
	if g.session == "" {
		return
	}
	g.s.mu.Lock()
	defer g.s.mu.Unlock()
	d := g.s.pending[g.session]
	if d == nil {
		d = &delivered{}
		g.s.pending[g.session] = d
	}
	d.bytes += bytes
	if segment {
		d.segments++
	}
	if videoProfileID != "" {
		d.profile = videoProfileID
	}
	d.at = g.s.now()
}

// Flush writes the counters gathered since the last time.
func (s *Service) Flush(ctx context.Context) error {
	s.mu.Lock()
	pending := s.pending
	s.pending = map[string]*delivered{}
	s.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		for id, d := range pending {
			if _, err := tx.ExecContext(ctx, `UPDATE playback_sessions SET bytes_delivered = bytes_delivered + ?,
				segment_count = segment_count + ?, last_activity_time = max(last_activity_time, ?),
				video_profile_id = CASE WHEN ? = '' THEN video_profile_id ELSE ? END,
				bitrate_bps = coalesce((SELECT json_extract(r.info, '$.bitrateBps') FROM renditions r
					WHERE r.item_id = playback_sessions.item_id AND r.profile_id = ? AND r.stream_index = 0), bitrate_bps),
				update_time = ? WHERE id = ?`,
				d.bytes, d.segments, d.at.UnixMicro(), d.profile, d.profile, d.profile, d.at.UnixMicro(), id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if s.events == nil {
		return nil
	}
	for id := range pending {
		session, libraryID, err := s.session(ctx, s.db.Reader(), id)
		if err != nil {
			continue
		}
		s.events.Publish(events.Event{
			Topics: []string{events.PlaybackSessionsTopic(session.UserId), events.TopicPlaybackSessions},
			Type:   fractalv1.Event_PLAYBACK_PROGRESS, ResourceType: "PlaybackSession", ResourceID: id, Payload: session,
			LibraryID: libraryID,
		})
	}
	return nil
}
