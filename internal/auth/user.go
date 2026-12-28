package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// User is a row of the users table.
type User struct {
	ID                   string
	Username             string
	DisplayName          string
	Email                string
	PasswordHash         string // never leaves the package
	Role                 fractalv1.Role
	PermissionOverrides  []string
	LibraryIDs           []string
	Enabled              bool
	Preferences          *fractalv1.UserPreferences
	MaxConcurrentStreams int32
	LastSignInTime       time.Time // zero if never
	PasswordUpdateTime   time.Time
	CreateTime           time.Time
	UpdateTime           time.Time
}

const userColumns = `id, username, display_name, email, password_hash, role, permission_overrides,
	library_ids, enabled, preferences, max_concurrent_streams, last_sign_in_time,
	password_update_time, create_time, update_time`

type rowScanner interface{ Scan(dest ...any) error }

func scanUser(row rowScanner) (*User, error) {
	var (
		u                           User
		role                        int32
		overrides, libraries, prefs string
		enabled                     bool
		lastSignIn                  sql.NullInt64
		pwUpdate, created, updated  int64
	)
	err := row.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.PasswordHash, &role, &overrides,
		&libraries, &enabled, &prefs, &u.MaxConcurrentStreams, &lastSignIn, &pwUpdate, &created, &updated)
	if err != nil {
		return nil, err
	}
	u.Role, u.Enabled = fractalv1.Role(role), enabled
	if err := json.Unmarshal([]byte(overrides), &u.PermissionOverrides); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(libraries), &u.LibraryIDs); err != nil {
		return nil, err
	}
	u.Preferences = &fractalv1.UserPreferences{}
	if err := protojson.Unmarshal([]byte(prefs), u.Preferences); err != nil {
		return nil, err
	}
	if lastSignIn.Valid {
		u.LastSignInTime = time.UnixMicro(lastSignIn.Int64)
	}
	u.PasswordUpdateTime, u.CreateTime, u.UpdateTime = time.UnixMicro(pwUpdate), time.UnixMicro(created), time.UnixMicro(updated)
	return &u, nil
}

// GetUser returns the user with the given ID, or NOT_FOUND.
func (s *Service) GetUser(ctx context.Context, q store.Querier, id string) (*User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("user %q not found", id)
	}
	if err != nil {
		return nil, internal(err)
	}
	return u, nil
}

func getUserByUsername(ctx context.Context, q store.Querier, username string) (*User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE username_key = ?",
		filter.Fold(strings.TrimSpace(username))))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return u, err
}

// SetupRequired reports whether no user exists yet.
func (s *Service) SetupRequired(ctx context.Context) (bool, error) {
	return setupRequired(ctx, s.db.Reader())
}

func setupRequired(ctx context.Context, q store.Querier) (bool, error) {
	var required bool
	err := q.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT 1 FROM users)").Scan(&required)
	if err != nil {
		return false, internal(err)
	}
	return required, nil
}

// ActiveSessionCount counts the user's sessions that have not expired.
func (s *Service) ActiveSessionCount(ctx context.Context, q store.Querier, userID string) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions WHERE user_id = ? AND expire_time > ?",
		userID, s.now().UnixMicro()).Scan(&n)
	if err != nil {
		return 0, internal(err)
	}
	return n, nil
}

// SetupInput is what the first user chooses.
type SetupInput struct {
	Username, Password, DisplayName, Email, ServerName string
}

func errAlreadySetUp() *apierr.Error {
	return apierr.FailedPrecondition("setup has already been completed")
}

func validateSetup(in SetupInput, minPassword int) (SetupInput, error) {
	var err error
	if in.Username, err = ValidateUsername(in.Username); err != nil {
		return in, err
	}
	if err := ValidatePassword(in.Password, minPassword); err != nil {
		return in, err
	}
	in.Email = strings.TrimSpace(in.Email)
	if in.Email != "" && (len(in.Email) > 254 || !strings.Contains(in.Email, "@")) {
		return in, apierr.InvalidField("email", "must be an email address")
	}
	in.DisplayName = strings.TrimSpace(in.DisplayName)
	if utf8.RuneCountInString(in.DisplayName) > 128 || !utf8.ValidString(in.DisplayName) {
		return in, apierr.InvalidField("displayName", "must be valid text of at most 128 characters")
	}
	in.ServerName = strings.TrimSpace(in.ServerName)
	if utf8.RuneCountInString(in.ServerName) > 100 || !utf8.ValidString(in.ServerName) {
		return in, apierr.InvalidField("serverName", "must be valid text of at most 100 characters")
	}
	if in.ServerName == "" {
		in.ServerName = "Fractal"
	}
	return in, nil
}

// Setup creates the one OWNER and signs them in. It fails with
// FAILED_PRECONDITION once any user exists, and of several calls at once only
// one succeeds.
func (s *Service) Setup(ctx context.Context, in SetupInput, c Client) (*Tokens, error) {
	// Before validating or hashing, so that after setup this unauthenticated
	// endpoint costs one read and never a hash.
	if required, err := s.SetupRequired(ctx); err != nil {
		return nil, err
	} else if !required {
		return nil, errAlreadySetUp()
	}
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	in, err = validateSetup(in, int(st.MinPasswordLength))
	if err != nil {
		return nil, err
	}
	key, err := s.signingKey(ctx)
	if err != nil {
		return nil, internal(err)
	}
	// Before the write transaction: Argon2 must not hold the only writer.
	hash, err := s.hash(ctx, in.Password)
	if err != nil {
		return nil, internal(err)
	}
	prefs, err := protojson.Marshal(&fractalv1.UserPreferences{ResumeThresholdPercent: 2, PlayedThresholdPercent: 90})
	if err != nil {
		return nil, internal(err)
	}

	now := s.now()
	u := &User{
		ID: store.NewID(store.PrefixUser), Username: in.Username, DisplayName: in.DisplayName, Email: in.Email,
		PasswordHash: hash, Role: fractalv1.Role_OWNER, Enabled: true,
		LastSignInTime: now, PasswordUpdateTime: now, CreateTime: now, UpdateTime: now,
	}
	u.Preferences = &fractalv1.UserPreferences{}
	if err := protojson.Unmarshal(prefs, u.Preferences); err != nil {
		return nil, internal(err)
	}
	var sess *newSessionResult
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		// Writes are serialised, so a setup that raced this one is visible.
		if required, err := setupRequired(ctx, tx); err != nil {
			return err
		} else if !required {
			return errAlreadySetUp()
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, username_key, display_name, email,
			password_hash, role, enabled, preferences, last_sign_in_time, password_update_time, create_time, update_time)
			VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)`,
			u.ID, u.Username, filter.Fold(u.Username), u.DisplayName, u.Email, u.PasswordHash, int32(u.Role),
			string(prefs), now.UnixMicro(), now.UnixMicro(), now.UnixMicro(), now.UnixMicro())
		if store.IsUniqueViolation(err) {
			return errAlreadySetUp()
		}
		if err != nil {
			return internal(err)
		}
		if err := store.SetMeta(ctx, tx, store.MetaServerName, in.ServerName); err != nil {
			return internal(err)
		}
		sess, err = s.newSession(ctx, tx, u.ID, c, viewOf(st), now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.tokens(key, u, sess, viewOf(st), now, 1)
}

// SetPassword changes a user's password. It invalidates every outstanding
// access token of the user, through password_update_time, and revokes all
// sessions but keepSessionID, so that a refresh cannot bring a stolen session
// back. The kept session can refresh and gets a token for the new password.
// Pass "" to keep none, as when an administrator resets another user's.
func (s *Service) SetPassword(ctx context.Context, userID, password, keepSessionID string) error {
	st, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if err := ValidatePassword(password, int(st.MinPasswordLength)); err != nil {
		return err
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return internal(err)
	}
	now := s.now().UnixMicro()
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			// MAX: the time must move, even if the clock has not, or tokens of
			// the old password would still match.
			"UPDATE users SET password_hash = ?, password_update_time = MAX(?, password_update_time + 1), update_time = ? WHERE id = ?",
			hash, now, now, userID)
		if err != nil {
			return internal(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.NotFound("user %q not found", userID)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE user_id = ? AND id != ?", userID, keepSessionID); err != nil {
			return internal(err)
		}
		return nil
	})
}
