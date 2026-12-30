package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Client describes where a sign-in came from. The fields are stored on the
// session.
type Client struct {
	DeviceName, DeviceID, UserAgent string
	IP                              netip.Addr
}

func (c Client) clean() Client {
	capRunes := func(s string, n int) string {
		s = strings.ToValidUTF8(strings.TrimSpace(s), "")
		if utf8.RuneCountInString(s) > n {
			s = string([]rune(s)[:n])
		}
		return s
	}
	c.DeviceName, c.DeviceID, c.UserAgent = capRunes(c.DeviceName, 128), capRunes(c.DeviceID, 128), capRunes(c.UserAgent, 512)
	return c
}

func (c Client) address() string {
	if !c.IP.IsValid() {
		return ""
	}
	return c.IP.Unmap().WithZone("").String()
}

// Tokens is the result of signing in or refreshing.
type Tokens struct {
	AccessToken      string
	ExpiresIn        time.Duration
	RefreshToken     string
	RefreshExpiresIn time.Duration
	SessionID        string
	User             *User
	ActiveSessions   int
}

type newSessionResult struct{ sessionID, refreshToken string }

func errBadCredentials() *apierr.Error {
	return apierr.Unauthenticated("The username or password is incorrect.")
}

func errInvalidRefresh() *apierr.Error {
	return apierr.Unauthenticated("the refresh token is invalid or has expired")
}

// newSession inserts a session of the user and its first refresh token.
func (s *Service) newSession(ctx context.Context, tx *sql.Tx, userID string, c Client, st settingsView, now time.Time) (*newSessionResult, error) {
	c = c.clean()
	token, hash, err := newRefreshToken()
	if err != nil {
		return nil, internal(err)
	}
	id := store.NewID(store.PrefixSession)
	expire := now.Add(st.refresh).UnixMicro()
	if _, err := tx.ExecContext(ctx, `INSERT INTO sessions (id, user_id, device_name, device_id, ip_address, user_agent,
		create_time, last_active_time, expire_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, userID, c.DeviceName, c.DeviceID, c.address(), c.UserAgent, now.UnixMicro(), now.UnixMicro(), expire); err != nil {
		return nil, internal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO refresh_tokens (token_hash, session_id, create_time, expire_time)
		VALUES (?, ?, ?, ?)`, hash, id, now.UnixMicro(), expire); err != nil {
		return nil, internal(err)
	}
	return &newSessionResult{sessionID: id, refreshToken: token}, nil
}

// tokens makes the response of a sign-in once its transaction has committed.
func (s *Service) tokens(key []byte, u *User, sess *newSessionResult, st settingsView, now time.Time, active int) (*Tokens, error) {
	access, err := s.mintAccess(key, u.ID, sess.sessionID, u.PasswordUpdateTime, now, st.access)
	if err != nil {
		return nil, internal(err)
	}
	return &Tokens{
		AccessToken: access, ExpiresIn: st.access,
		RefreshToken: sess.refreshToken, RefreshExpiresIn: st.refresh,
		SessionID: sess.sessionID, User: u, ActiveSessions: active,
	}, nil
}

// SignIn checks a password and starts a session. Every failure, including a
// refusal by the limiter, is the same UNAUTHENTICATED error, so nothing says
// whether a username exists or is locked.
func (s *Service) SignIn(ctx context.Context, username, password string, c Client) (*Tokens, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	sv := viewOf(st)
	finish, ok := s.limiter.begin(usernameKey(username), addressKey(c.IP), sv.maxFailures, sv.lockout)
	if !ok {
		return nil, errBadCredentials() // before any hashing
	}
	reported := false
	report := func(o outcome) {
		if !reported {
			reported = true
			finish(o)
		}
	}
	// A path that returns early, or panics, still releases its reservation.
	defer report(outcomeAborted)

	u, err := getUserByUsername(ctx, s.db.Reader(), username)
	if err != nil {
		return nil, internal(err)
	}
	encoded := ""
	if u != nil {
		encoded = u.PasswordHash
	} else if encoded, err = s.dummy(); err != nil {
		return nil, internal(err)
	}
	valid, rehash, err := s.verify(ctx, encoded, password)
	if err != nil {
		if errors.Is(err, errMalformedHash) {
			s.log.Error("a stored password hash is malformed", "user", u.ID)
		}
		return nil, internal(err)
	}
	if u == nil || !valid || !u.Enabled {
		report(outcomeFailed)
		return nil, errBadCredentials()
	}
	report(outcomeSucceeded)

	newHash := ""
	if rehash {
		if newHash, err = s.hash(ctx, password); err != nil {
			return nil, internal(err)
		}
	}
	key, err := s.signingKey(ctx)
	if err != nil {
		return nil, internal(err)
	}
	now := s.now()
	var sess *newSessionResult
	var active int
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		// The password or the account may have changed while it was hashed.
		var n int
		err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE id = ? AND enabled = 1 AND password_update_time = ?",
			u.ID, u.PasswordUpdateTime.UnixMicro()).Scan(&n)
		if err != nil {
			return internal(err)
		}
		if n == 0 {
			return errBadCredentials()
		}
		if _, err := tx.ExecContext(ctx, "UPDATE users SET last_sign_in_time = ? WHERE id = ?", now.UnixMicro(), u.ID); err != nil {
			return internal(err)
		}
		if newHash != "" {
			// password_update_time stays: this is the same password.
			if _, err := tx.ExecContext(ctx, "UPDATE users SET password_hash = ? WHERE id = ?", newHash, u.ID); err != nil {
				return internal(err)
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ? AND expire_time <= ?", u.ID, now.UnixMicro()); err != nil {
			return internal(err)
		}
		if sess, err = s.newSession(ctx, tx, u.ID, c, sv, now); err != nil {
			return err
		}
		active, err = s.ActiveSessionCount(ctx, tx, u.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	u.LastSignInTime = now
	return s.tokens(key, u, sess, sv, now, active)
}

// Refresh exchanges a refresh token for a new pair. The old refresh token stops
// working. Presenting one that has already been used revokes the whole session:
// it means two parties hold the token.
func (s *Service) Refresh(ctx context.Context, refreshToken string, c Client) (*Tokens, error) {
	if refreshToken == "" {
		return nil, apierr.InvalidField("refreshToken", "is required")
	}
	if !strings.HasPrefix(refreshToken, refreshPrefix) || len(refreshToken) > 256 {
		return nil, errInvalidRefresh()
	}
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	sv := viewOf(st)
	key, err := s.signingKey(ctx)
	if err != nil {
		return nil, internal(err)
	}
	c = c.clean()
	hash := hashToken(refreshToken)
	now := s.now()
	nowMicro := now.UnixMicro()

	var (
		keep   error // returned after the commit: a rollback would undo a revocation
		u      *User
		result *newSessionResult
		active int
	)
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		var sessionID string
		var expire int64
		var used sql.NullInt64
		err := tx.QueryRowContext(ctx, "SELECT session_id, expire_time, used_time FROM refresh_tokens WHERE token_hash = ?",
			hash).Scan(&sessionID, &expire, &used)
		if errors.Is(err, sql.ErrNoRows) {
			keep = errInvalidRefresh()
			return nil
		}
		if err != nil {
			return internal(err)
		}
		revoke := func() error {
			_, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", sessionID) // cascades
			if err != nil {
				return internal(err)
			}
			keep = errInvalidRefresh()
			return nil
		}
		if used.Valid {
			var userID string
			_ = tx.QueryRowContext(ctx, "SELECT user_id FROM sessions WHERE id = ?", sessionID).Scan(&userID)
			s.log.Warn("a used refresh token was presented: revoking the session", "user", userID, "session", sessionID)
			return revoke()
		}
		if expire <= nowMicro {
			return revoke()
		}
		var userID string
		if err := tx.QueryRowContext(ctx, "SELECT user_id FROM sessions WHERE id = ?", sessionID).Scan(&userID); err != nil {
			return internal(err)
		}
		if u, err = s.GetUser(ctx, tx, userID); err != nil {
			return err
		}
		if !u.Enabled {
			keep = errInvalidRefresh()
			return nil
		}

		token, newHash, err := newRefreshToken()
		if err != nil {
			return internal(err)
		}
		newExpire := now.Add(sv.refresh).UnixMicro()
		if _, err := tx.ExecContext(ctx, "UPDATE refresh_tokens SET used_time = ? WHERE token_hash = ?", nowMicro, hash); err != nil {
			return internal(err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO refresh_tokens (token_hash, session_id, create_time, expire_time)
			VALUES (?, ?, ?, ?)`, newHash, sessionID, nowMicro, newExpire); err != nil {
			return internal(err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sessions SET last_active_time = ?, expire_time = ?, ip_address = ?, user_agent = ?
			WHERE id = ?`, nowMicro, newExpire, c.address(), c.UserAgent, sessionID); err != nil {
			return internal(err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM refresh_tokens WHERE session_id = ? AND used_time < ?",
			sessionID, now.Add(-sv.refresh).UnixMicro()); err != nil {
			return internal(err)
		}
		result = &newSessionResult{sessionID: sessionID, refreshToken: token}
		active, err = s.ActiveSessionCount(ctx, tx, userID)
		return err
	})
	if err != nil {
		return nil, err
	}
	if keep != nil {
		s.changed("") // a session may have been revoked
		return nil, keep
	}
	return s.tokens(key, u, result, sv, now, active)
}

// SignOut revokes a session.
func (s *Service) SignOut(ctx context.Context, sessionID string) error {
	defer s.changed("")
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", sessionID); err != nil {
			return internal(err)
		}
		return nil
	})
}

// SignOutAll revokes every session of a user.
func (s *Service) SignOutAll(ctx context.Context, userID string) error {
	defer s.changed(userID)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ?", userID); err != nil {
			return internal(err)
		}
		return nil
	})
}

// settingsView is AuthSettings as Go values.
type settingsView struct {
	access, refresh, lockout time.Duration
	maxFailures              int
}

func viewOf(st *fractalv1.AuthSettings) settingsView {
	return settingsView{
		access:      st.AccessTokenLifetime.AsDuration(),
		refresh:     st.RefreshTokenLifetime.AsDuration(),
		lockout:     st.SignInLockoutDuration.AsDuration(),
		maxFailures: int(st.MaxFailedSignInAttempts),
	}
}

// Session is a live row of the sessions table.
type Session struct {
	ID, UserID, DeviceName, DeviceID, IPAddress, UserAgent string
	CreateTime, LastActiveTime, ExpireTime                 time.Time
}

const sessionColumns = "s.id, s.user_id, s.device_name, s.device_id, s.ip_address, s.user_agent, " +
	"s.create_time, s.last_active_time, s.expire_time"

func scanSession(row rowScanner) (*Session, error) {
	var (
		x                        Session
		created, active, expires int64
	)
	err := row.Scan(&x.ID, &x.UserID, &x.DeviceName, &x.DeviceID, &x.IPAddress, &x.UserAgent, &created, &active, &expires)
	if err != nil {
		return nil, err
	}
	x.CreateTime, x.LastActiveTime, x.ExpireTime = time.UnixMicro(created), time.UnixMicro(active), time.UnixMicro(expires)
	return &x, nil
}

// sessionListSchema orders sessions newest first by their creation time, which
// never changes, so that paging is stable. last_active_time would not be.
var sessionListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"createTime": {Column: "s.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"s.id"},
	DefaultOrder: "createTime desc",
}

// ListSessions returns a page of the live sessions of a user, newest first,
// and how many there are. It is NOT_FOUND for a user that does not exist.
func (s *Service) ListSessions(ctx context.Context, userID string, after filter.Cursor, size int) ([]Session, *filter.Cursor, int, error) {
	order, err := sessionListSchema.Order("")
	if err != nil {
		return nil, nil, 0, err
	}
	q := store.Query{
		Select: filter.SQL{Text: sessionColumns},
		From:   filter.SQL{Text: "sessions s"},
		Where: []filter.SQL{
			{Text: "s.user_id = ?", Args: []any{userID}},
			{Text: "s.expire_time > ?", Args: []any{s.now().UnixMicro()}},
		},
		Order: order,
	}
	var rows []Session
	var next *filter.Cursor
	var total int
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := s.GetUser(ctx, tx, userID); err != nil {
			return err
		}
		var err error
		rows, next, err = store.Page(ctx, tx, q, after, size, func(sc store.Scanner) (Session, error) {
			x, err := scanSession(sc)
			if err != nil {
				return Session{}, err
			}
			return *x, nil
		})
		if err != nil {
			return err
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internalUnlessAPI(err)
	}
	return rows, next, total, nil
}

// GetSession returns a live session of the user. A session that does not
// exist, has expired or is another user's is NOT_FOUND.
func (s *Service) GetSession(ctx context.Context, userID, id string) (*Session, error) {
	x, err := scanSession(s.db.Reader().QueryRowContext(ctx,
		"SELECT "+sessionColumns+" FROM sessions s WHERE s.id = ? AND s.user_id = ? AND s.expire_time > ?",
		id, userID, s.now().UnixMicro()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("session %q not found", id)
	}
	if err != nil {
		return nil, internal(err)
	}
	return x, nil
}

// DeleteSession revokes a live session of the user, and with it its refresh
// tokens. The rules for NOT_FOUND are those of GetSession.
func (s *Service) DeleteSession(ctx context.Context, userID, id string) error {
	defer s.changed(userID)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE id = ? AND user_id = ? AND expire_time > ?",
			id, userID, s.now().UnixMicro())
		if err != nil {
			return internal(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.NotFound("session %q not found", id)
		}
		return nil
	})
}
