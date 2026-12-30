package delivery

// The PlaybackSession methods (spec section 5.6.1).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	maxName    = 200
	maxMessage = 500
)

// Client is where a request came from.
type Client struct{ IPAddress, UserAgent string }

func newToken() (token string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	token = TokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(token))
	return token, sum[:]
}

// clip keeps a header or a name to a sensible length, and valid.
func clip(s string, n int) string {
	for len(s) > n || !utf8.ValidString(s) {
		s = s[:min(len(s), n)]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// opening is what a new session is made of.
type opening struct {
	caller  *auth.Principal
	itemID  string
	client  Client
	request *fractalv1.CreatePlaybackSessionRequest
	origin  fractalv1.PlaybackSession_Origin
	hash    []byte
	prefix  string
}

// open makes a session, within the limits on streams.
func (s *Service) open(ctx context.Context, tx *sql.Tx, c *changes, o opening) (string, error) {
	item, err := catalog.LoadItem(ctx, tx, catalog.ViewerOf(o.caller), o.itemID)
	if err != nil {
		return "", err
	}
	if err := s.timers(ctx, tx, c); err != nil {
		return "", err
	}
	if err := s.makeRoom(ctx, tx, c, o.caller.UserID); err != nil {
		return "", err
	}
	summaries, err := catalog.Summaries(ctx, tx, []string{o.itemID})
	if err != nil {
		return "", err
	}
	summary, err := protojson.Marshal(summaries[o.itemID])
	if err != nil {
		return "", err
	}
	kind := 2
	if item.Movie {
		kind = 1
	}
	id, now := store.NewID(store.PrefixPlaybackSession), s.now()
	req := o.request
	if _, err := tx.ExecContext(ctx, `INSERT INTO playback_sessions (id, user_id, auth_session_id, api_key_id, item_id, item_kind,
		library_id, summary, state, origin, device_name, device_id, client_name, client_version, ip_address, user_agent, duration,
		token_hash, token_prefix, start_time, last_activity_time, expire_time, update_time)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, o.caller.UserID, o.caller.SessionID, o.caller.APIKeyID, o.itemID, kind, item.LibraryID, string(summary), int32(o.origin),
		req.GetDeviceName(), req.GetDeviceId(), req.GetClientName(), req.GetClientVersion(), o.client.IPAddress,
		clip(o.client.UserAgent, 500), item.Source.GetDuration().AsDuration().Microseconds(), o.hash, o.prefix,
		now.UnixMicro(), now.UnixMicro(), now.Add(tokenLifetime).UnixMicro(), now.UnixMicro()); err != nil {
		return "", err
	}
	c.created = append(c.created, id)
	return id, nil
}

// makeRoom refuses one stream too many, or ends the least recently active.
func (s *Service) makeRoom(ctx context.Context, tx *sql.Tx, c *changes, userID string) error {
	playback := s.settings.Current().GetPlayback()
	var own int32
	if err := tx.QueryRowContext(ctx, "SELECT max_concurrent_streams FROM users WHERE id = ?", userID).Scan(&own); err != nil {
		return err
	}
	perUser := playback.GetMaxConcurrentStreamsPerUser()
	switch {
	case own > 0:
		perUser = own
	case own < 0:
		perUser = 0
	}
	for _, limit := range []struct {
		max   int32
		where string
		args  []any
		own   bool
	}{
		{perUser, "user_id = ?", []any{userID}, true},
		{playback.GetMaxConcurrentStreamsTotal(), "1", nil, false},
	} {
		if limit.max <= 0 {
			continue
		}
		rows, err := tx.QueryContext(ctx, `SELECT id, device_name, client_name, start_time FROM playback_sessions
			WHERE state IN `+activeStates+` AND (`+limit.where+`) ORDER BY last_activity_time, start_time, id`, limit.args...)
		if err != nil {
			return err
		}
		var ids, descriptions []string
		for rows.Next() {
			var (
				id, device, client string
				start              int64
			)
			if err := rows.Scan(&id, &device, &client, &start); err != nil {
				_ = rows.Close()
				return err
			}
			if device == "" {
				device = client
			}
			if device == "" {
				device = "an unnamed device"
			}
			ids = append(ids, id)
			descriptions = append(descriptions, fmt.Sprintf("Playing on %s since %s UTC", device, stamp(start).AsTime().Format("15:04")))
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		over := len(ids) - int(limit.max) + 1
		if over <= 0 {
			continue
		}
		if !playback.GetTerminateOldestOnLimit() {
			return errLimit(userID, len(ids), limit.max, limit.own, descriptions)
		}
		for _, id := range ids[:over] {
			if err := s.end(ctx, tx, c, terminated(fractalv1.PlaybackSession_CONCURRENT_STREAM_LIMIT), "id = ?", id); err != nil {
				return err
			}
		}
	}
	return nil
}

// errLimit names the devices of the caller's own streams, not those of others.
func errLimit(userID string, have int, limit int32, own bool, descriptions []string) error {
	var violations []*errdetails.QuotaFailure_Violation
	message := fmt.Sprintf("Stream limit reached (%d of %d).", have, limit)
	if own {
		for _, d := range descriptions {
			violations = append(violations, &errdetails.QuotaFailure_Violation{Subject: userID, Description: d})
		}
	} else {
		message = fmt.Sprintf("Server stream limit reached (%d of %d).", have, limit)
		violations = []*errdetails.QuotaFailure_Violation{{Subject: "server", Description: message}}
	}
	return apierr.ResourceExhausted(message, violations...)
}

// Create starts a session for an item and issues its delivery token. check, run
// in the transaction, is NOT_FOUND unless the path to the item holds. base is
// the path of the item.
func (s *Service) Create(ctx context.Context, caller *auth.Principal, client Client, base string, check func(*sql.Tx) error,
	req *fractalv1.CreatePlaybackSessionRequest,
) (*fractalv1.CreatePlaybackSessionResponse, error) {
	for _, f := range []struct{ name, value string }{
		{"deviceName", req.DeviceName}, {"deviceId", req.DeviceId}, {"clientName", req.ClientName}, {"clientVersion", req.ClientVersion},
	} {
		if len(f.value) > maxName {
			return nil, apierr.InvalidField(f.name, "is longer than %d bytes", maxName)
		}
	}
	// So that no stream looks quieter than it is.
	if err := s.Flush(ctx); err != nil {
		return nil, apierr.Internal(err)
	}
	token, hash := newToken()
	var id string
	err := s.write(ctx, func(tx *sql.Tx, c *changes) error {
		if err := check(tx); err != nil {
			return err
		}
		var err error
		id, err = s.open(ctx, tx, c, opening{
			caller: caller, itemID: req.ItemId, client: client, request: req, origin: fractalv1.PlaybackSession_EXPLICIT,
			hash: hash, prefix: token[:len(TokenPrefix)+6],
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	session, _, err := s.session(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	return &fractalv1.CreatePlaybackSessionResponse{
		Session: session, Token: token, ExpireTime: session.ExpireTime,
		ManifestUrl: base + "/dash/manifest.mpd?token=" + token,
	}, nil
}

// Get returns a session of the caller's, or with SERVER_MANAGE anyone's.
func (s *Service) Get(ctx context.Context, caller *auth.Principal, id string) (*fractalv1.PlaybackSession, error) {
	if err := s.Flush(ctx); err != nil {
		return nil, apierr.Internal(err)
	}
	session, libraryID, err := s.session(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, internal(err)
	}
	if !sees(caller, session.UserId, libraryID) {
		return nil, errNotFound(id)
	}
	return session, nil
}

func sees(caller *auth.Principal, owner, libraryID string) bool {
	return owner == caller.UserID ||
		caller.Has(fractalv1.Permission_SERVER_MANAGE) && catalog.ViewerOf(caller).Sees(libraryID)
}

func internal(err error) error {
	var e *apierr.Error
	if err == nil || errors.As(err, &e) {
		return err
	}
	return apierr.Internal(err)
}

// ListSchema is what ListPlaybackSessions filters and sorts by.
var ListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":               {Column: "p.id", Type: filter.String, Sortable: true, NotNull: true},
		"userId":           {Column: "p.user_id", Type: filter.String},
		"movieId":          {Column: "(CASE WHEN p.item_kind = 1 THEN p.item_id ELSE '' END)", Type: filter.String},
		"episodeId":        {Column: "(CASE WHEN p.item_kind = 2 THEN p.item_id ELSE '' END)", Type: filter.String},
		"deviceId":         {Column: "p.device_id", Type: filter.String},
		"state":            {Column: "p.state", Type: filter.Enum, Enum: fractalv1.PlaybackSession_State(0).Descriptor(), Sortable: true, NotNull: true},
		"origin":           {Column: "p.origin", Type: filter.Enum, Enum: fractalv1.PlaybackSession_Origin(0).Descriptor()},
		"startTime":        {Column: "p.start_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"lastActivityTime": {Column: "p.last_activity_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"p.id"},
	DefaultOrder: "startTime desc",
}

// DefaultFilter is what is listed when no filter is given: who is watching now.
const DefaultFilter = "state = PLAYING OR state = PAUSED OR state = STARTING"

// List returns a page of sessions. A caller without SERVER_MANAGE sees their
// own, whatever the filter says.
func (s *Service) List(ctx context.Context, caller *auth.Principal, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	[]*fractalv1.PlaybackSession, *filter.Cursor, int, error,
) {
	if err := s.Flush(ctx); err != nil {
		return nil, nil, 0, apierr.Internal(err)
	}
	mine := filter.SQL{Text: "p.user_id = ?", Args: []any{caller.UserID}}
	if caller.Has(fractalv1.Permission_SERVER_MANAGE) {
		mine = filter.SQL{}
		if libraries := catalog.ViewerOf(caller).Libraries("p.library_id"); libraries.Text != "" {
			mine = filter.SQL{
				Text: "(p.user_id = ? OR " + libraries.Text + ")", Args: append([]any{caller.UserID}, libraries.Args...),
			}
		}
	}
	q := store.Query{
		Select: filter.SQL{Text: sessionColumns}, From: filter.SQL{Text: "playback_sessions p"},
		Where: []filter.SQL{mine, cond}, Order: order,
	}
	reader := s.db.Reader()
	total, err := store.Count(ctx, reader, q)
	if err != nil {
		return nil, nil, 0, apierr.Internal(err)
	}
	rows, next, err := store.Page(ctx, reader, q, after, size, scanSession)
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	out, err := summarise(ctx, reader, rows)
	if err != nil {
		return nil, nil, 0, apierr.Internal(err)
	}
	return out, next, total, nil
}

// patchable are the fields a client reports.
var patchable = []string{"state", "position", "audio_language_code", "subtitle_track_id", "subtitles_enabled"}

// Update takes what the owner's player reports of a session.
func (s *Service) Update(ctx context.Context, caller *auth.Principal, id string, in *fractalv1.PlaybackSession,
	mask *fieldmaskpb.FieldMask,
) (*fractalv1.PlaybackSession, error) {
	if err := s.Flush(ctx); err != nil {
		return nil, apierr.Internal(err)
	}
	err := s.write(ctx, func(tx *sql.Tx, c *changes) error {
		if err := s.timers(ctx, tx, c); err != nil {
			return err
		}
		cur, libraryID, err := s.session(ctx, tx, id)
		if err != nil {
			return err
		}
		switch {
		case !sees(caller, cur.UserId, libraryID):
			return errNotFound(id)
		case cur.UserId != caller.UserID:
			return apierr.PermissionDenied("only the owner of a session reports on it")
		}
		next := proto.CloneOf(cur)
		applied, err := codec.ApplyUpdate(next, in, mask)
		if err != nil {
			return err
		}
		for _, path := range applied {
			if !slices.Contains(patchable, path) {
				return apierr.InvalidField("updateMask", "%s cannot be changed", path)
			}
		}
		if slices.Contains(applied, "state") {
			switch next.State {
			case fractalv1.PlaybackSession_PLAYING, fractalv1.PlaybackSession_PAUSED, fractalv1.PlaybackSession_ENDED:
			default:
				return apierr.InvalidField("state", "must be PLAYING, PAUSED or ENDED")
			}
		}
		position := next.Position.AsDuration()
		switch {
		case position < 0 || cur.Duration.AsDuration() > 0 && position > cur.Duration.AsDuration():
			return apierr.InvalidField("position", "must be within the item")
		case len(next.AudioLanguageCode) > maxName:
			return apierr.InvalidField("audioLanguageCode", "is too long")
		case len(next.SubtitleTrackId) > maxName:
			return apierr.InvalidField("subtitleTrackId", "is too long")
		case terminal(cur.State):
			return apierr.FailedPrecondition("the session is over")
		}
		return s.report(ctx, tx, c, id, next, slices.Contains(applied, "state"))
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, caller, id)
}

// report writes what a player says of an unfinished session, and that it was
// heard from.
func (s *Service) report(ctx context.Context, tx *sql.Tx, c *changes, id string, next *fractalv1.PlaybackSession, state bool) error {
	now := s.now().UnixMicro()
	if _, err := tx.ExecContext(ctx, `UPDATE playback_sessions SET position = ?, audio_language_code = ?, subtitle_track_id = ?,
		subtitles_enabled = ?, state = ?, last_activity_time = ?, update_time = ? WHERE id = ?`,
		next.Position.AsDuration().Microseconds(), next.AudioLanguageCode, next.SubtitleTrackId, next.SubtitlesEnabled,
		int32(next.State), now, now, id); err != nil {
		return err
	}
	if state && next.State == fractalv1.PlaybackSession_ENDED {
		if _, err := tx.ExecContext(ctx, "UPDATE playback_sessions SET termination_reason = ?, end_time = ? WHERE id = ?",
			int32(fractalv1.PlaybackSession_CLIENT_STOPPED), now, id); err != nil {
			return err
		}
	}
	c.updated = append(c.updated, id)
	return nil
}

// Terminate stops a session: its token is good for nothing from here on. One
// that is over is returned as it is.
func (s *Service) Terminate(ctx context.Context, caller *auth.Principal, id string, req *fractalv1.TerminatePlaybackSessionRequest,
) (*fractalv1.PlaybackSession, error) {
	if len(req.Message) > maxMessage {
		return nil, apierr.InvalidField("message", "is longer than %d bytes", maxMessage)
	}
	switch req.Reason {
	case fractalv1.PlaybackSession_TERMINATION_REASON_UNSPECIFIED, fractalv1.PlaybackSession_CLIENT_STOPPED,
		fractalv1.PlaybackSession_ADMIN_TERMINATED, fractalv1.PlaybackSession_USER_TERMINATED:
	default:
		return nil, apierr.InvalidField("reason", "is one the server gives itself")
	}
	if err := s.Flush(ctx); err != nil {
		return nil, apierr.Internal(err)
	}
	err := s.write(ctx, func(tx *sql.Tx, c *changes) error {
		cur, libraryID, err := s.session(ctx, tx, id)
		if err != nil {
			return err
		}
		if !sees(caller, cur.UserId, libraryID) {
			return errNotFound(id)
		}
		e := ending{state: fractalv1.PlaybackSession_TERMINATED, reason: req.Reason, by: caller.UserID, message: req.Message}
		if e.reason == fractalv1.PlaybackSession_TERMINATION_REASON_UNSPECIFIED {
			e.reason = fractalv1.PlaybackSession_USER_TERMINATED
			if cur.UserId != caller.UserID {
				e.reason = fractalv1.PlaybackSession_ADMIN_TERMINATED
			}
		}
		return s.end(ctx, tx, c, e, "id = ?", id)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, caller, id)
}

// Watched is what a playback session adds to a progress report.
type Watched struct {
	DeviceID, DeviceName, ProfileID string
	// Over says that the session has finished and hears no more.
	Over bool
}

// Watching is the session of userID for an item that a progress report names,
// or nil if it is no such session.
func (s *Service) Watching(ctx context.Context, userID, id, itemID string) (*Watched, error) {
	var (
		out   Watched
		state int32
	)
	err := s.db.Reader().QueryRowContext(ctx, `SELECT device_id, device_name, video_profile_id, state FROM playback_sessions
		WHERE id = ? AND user_id = ? AND item_id = ?`, id, userID, itemID).Scan(&out.DeviceID, &out.DeviceName, &out.ProfileID, &state)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil //nolint:nilnil // There is none.
	}
	if err != nil {
		return nil, apierr.Internal(err)
	}
	out.Over = terminal(fractalv1.PlaybackSession_State(state))
	return &out, nil
}

// Report records on an unfinished session the position and track selections a
// progress report names in paths.
func (s *Service) Report(ctx context.Context, id string, in *fractalv1.WatchState, paths []string) error {
	return s.write(ctx, func(tx *sql.Tx, c *changes) error {
		cur, _, err := s.session(ctx, tx, id)
		if err != nil || terminal(cur.State) {
			return err
		}
		next := proto.CloneOf(cur)
		_, err = codec.ApplyUpdate(next, &fractalv1.PlaybackSession{
			Position: in.Position, AudioLanguageCode: in.AudioLanguageCode, SubtitleTrackId: in.SubtitleTrackId,
			SubtitlesEnabled: in.SubtitlesEnabled,
		}, &fieldmaskpb.FieldMask{Paths: paths})
		if err != nil {
			return err
		}
		if d := cur.Duration.AsDuration(); d > 0 && next.Position.AsDuration() > d {
			next.Position = cur.Duration
		}
		return s.report(ctx, tx, c, id, next, false)
	})
}

// ActiveCount is how many playback sessions have not ended.
func (s *Service) ActiveCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.Reader().QueryRowContext(ctx, "SELECT count(*) FROM playback_sessions WHERE state IN "+activeStates).Scan(&n)
	return n, err
}
