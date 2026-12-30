package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/netip"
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
	ID                  string
	Username            string
	DisplayName         string
	Email               string
	PasswordHash        string // never leaves the package
	Role                fractalv1.Role
	PermissionOverrides []string
	// LibraryIDs limits the user to these libraries; empty means all of them.
	// When libraries can be deleted (task 12) and removed from this list, a user
	// restricted to only the deleted one must not end up with an empty list,
	// which would grant everything.
	LibraryIDs           []string
	Enabled              bool
	Preferences          *fractalv1.UserPreferences
	MaxConcurrentStreams int32
	LastSignInTime       time.Time // zero if never
	PasswordUpdateTime   time.Time
	CreateTime           time.Time
	UpdateTime           time.Time
}

const userColumns = "id, username, display_name, email, password_hash, role, permission_overrides, " +
	"library_ids, enabled, preferences, max_concurrent_streams, last_sign_in_time, " +
	"password_update_time, create_time, update_time"

// userColumnsOf is userColumns of the table that alias names.
func userColumnsOf(alias string) string {
	return alias + "." + strings.ReplaceAll(userColumns, ", ", ", "+alias+".")
}

type rowScanner interface{ Scan(dest ...any) error }

// scanUser reads the columns of userColumns, then those that extra point to.
func scanUser(row rowScanner, extra ...any) (*User, error) {
	var (
		u                           User
		role                        int32
		overrides, libraries, prefs string
		enabled                     bool
		lastSignIn                  sql.NullInt64
		pwUpdate, created, updated  int64
	)
	dest := append([]any{&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.PasswordHash, &role, &overrides,
		&libraries, &enabled, &prefs, &u.MaxConcurrentStreams, &lastSignIn, &pwUpdate, &created, &updated}, extra...)
	err := row.Scan(dest...)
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
	if in.Username, err = ValidateUsername("username", in.Username); err != nil {
		return in, err
	}
	if err := ValidatePassword("password", in.Password, minPassword); err != nil {
		return in, err
	}
	if in.Email, err = validateEmail("email", in.Email); err != nil {
		return in, err
	}
	if in.DisplayName, err = validateDisplayName("displayName", in.DisplayName); err != nil {
		return in, err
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
	prefs, err := protojson.Marshal(defaultPreferences())
	if err != nil {
		return nil, internal(err)
	}

	now := s.now()
	u := &User{
		ID: store.NewID(store.PrefixUser), Username: in.Username, DisplayName: in.DisplayName, Email: in.Email,
		PasswordHash: hash, Role: fractalv1.Role_OWNER, Enabled: true,
		LastSignInTime: now, PasswordUpdateTime: now, CreateTime: now, UpdateTime: now,
	}
	u.Preferences = defaultPreferences()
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
//
// The error for a bad password names the request field "newPassword".
func (s *Service) SetPassword(ctx context.Context, userID, password, keepSessionID string) error {
	st, err := s.settings(ctx)
	if err != nil {
		return err
	}
	if err := ValidatePassword("newPassword", password, int(st.MinPasswordLength)); err != nil {
		return err
	}
	hash, err := s.hash(ctx, password)
	if err != nil {
		return internal(err)
	}
	now := s.now().UnixMicro()
	defer s.changed(userID)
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

func usernameTaken(err error) bool {
	return store.IsUniqueViolation(err) && strings.Contains(err.Error(), "username_key")
}

func errUsernameTaken(name string) *apierr.Error {
	return apierr.AlreadyExists("the username %q is taken", name)
}

func marshalPreferences(p *fractalv1.UserPreferences) (string, error) {
	b, err := protojson.Marshal(p)
	return string(b), err
}

func jsonList(list []string) (string, error) {
	if list == nil {
		list = []string{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

// CreateUser makes a user from the writable fields of u (username, display
// name, email, role, overrides, libraries, preferences and stream limit) and a
// password. The user is always enabled. An unspecified role is MEMBER, and OWNER
// cannot be given: Setup makes the only one.
func (s *Service) CreateUser(ctx context.Context, u *User, password string) (*User, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	in := *u
	if in.Role == fractalv1.Role_ROLE_UNSPECIFIED {
		in.Role = fractalv1.Role_MEMBER
	}
	if in.Role == fractalv1.Role_OWNER {
		return nil, apierr.InvalidField("user.role", "OWNER cannot be given: the owner is made by setup")
	}
	if err := validateUser("user.", &in); err != nil {
		return nil, err
	}
	if err := ValidatePassword("user.password", password, int(st.MinPasswordLength)); err != nil {
		return nil, err
	}
	overrides, err := jsonList(in.PermissionOverrides)
	if err != nil {
		return nil, internal(err)
	}
	libraries, err := jsonList(in.LibraryIDs)
	if err != nil {
		return nil, internal(err)
	}
	prefs, err := marshalPreferences(in.Preferences)
	if err != nil {
		return nil, internal(err)
	}
	// Before the write transaction: Argon2 must not hold the only writer.
	hash, err := s.hash(ctx, password)
	if err != nil {
		return nil, internal(err)
	}
	now := s.now()
	in.ID, in.PasswordHash, in.Enabled = store.NewID(store.PrefixUser), hash, true
	in.LastSignInTime, in.PasswordUpdateTime, in.CreateTime, in.UpdateTime = time.Time{}, now, now, now
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO users (id, username, username_key, display_name, email, password_hash,
			role, permission_overrides, library_ids, enabled, preferences, max_concurrent_streams,
			password_update_time, create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)`,
			in.ID, in.Username, filter.Fold(in.Username), in.DisplayName, in.Email, hash, int32(in.Role),
			overrides, libraries, prefs, in.MaxConcurrentStreams,
			now.UnixMicro(), now.UnixMicro(), now.UnixMicro())
		switch {
		case usernameTaken(err):
			return errUsernameTaken(in.Username)
		case err != nil:
			return internal(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// UpdateUser changes a user. mutate receives the stored user inside the write
// transaction and returns the user it should become: only the writable fields
// of what it returns are used (those CreateUser takes, and Enabled). The result
// is validated and checked against the OWNER rules before it is stored.
// It returns the stored user and its active session count.
func (s *Service) UpdateUser(ctx context.Context, id string, mutate func(cur *User) (*User, error)) (*User, int, error) {
	var out *User
	var active int
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		cur, err := s.GetUser(ctx, tx, id)
		if err != nil {
			return err
		}
		want, err := mutate(cur)
		if err != nil {
			return err
		}
		next := *cur
		next.Username, next.DisplayName, next.Email, next.Role = want.Username, want.DisplayName, want.Email, want.Role
		next.PermissionOverrides, next.LibraryIDs, next.Enabled = want.PermissionOverrides, want.LibraryIDs, want.Enabled
		next.Preferences, next.MaxConcurrentStreams = want.Preferences, want.MaxConcurrentStreams
		if cur.Role != fractalv1.Role_OWNER && next.Role == fractalv1.Role_OWNER {
			return apierr.InvalidField("user.role", "OWNER cannot be given: there is only one, made by setup")
		}
		if err := validateUser("user.", &next); err != nil {
			return err
		}
		if cur.Role == fractalv1.Role_OWNER {
			switch {
			case next.Role != fractalv1.Role_OWNER:
				return ownerViolation(id, "the owner cannot be demoted")
			case !next.Enabled:
				return ownerViolation(id, "the owner cannot be disabled")
			case len(next.PermissionOverrides) > 0:
				return ownerViolation(id, "the owner's permissions cannot be overridden")
			case len(next.LibraryIDs) > 0:
				return ownerViolation(id, "the owner cannot be limited to some libraries")
			}
		}
		overrides, err := jsonList(next.PermissionOverrides)
		if err != nil {
			return internal(err)
		}
		libraries, err := jsonList(next.LibraryIDs)
		if err != nil {
			return internal(err)
		}
		prefs, err := marshalPreferences(next.Preferences)
		if err != nil {
			return internal(err)
		}
		// MAX: the etag is made of this time, and must change even if the clock
		// has not.
		updated := s.now()
		if !updated.After(cur.UpdateTime) {
			updated = cur.UpdateTime.Add(time.Microsecond)
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET username = ?, username_key = ?, display_name = ?, email = ?,
			role = ?, permission_overrides = ?, library_ids = ?, enabled = ?, preferences = ?,
			max_concurrent_streams = ?, update_time = ? WHERE id = ?`,
			next.Username, filter.Fold(next.Username), next.DisplayName, next.Email, int32(next.Role),
			overrides, libraries, next.Enabled, prefs, next.MaxConcurrentStreams, updated.UnixMicro(), id)
		switch {
		case usernameTaken(err):
			return errUsernameTaken(next.Username)
		case err != nil:
			return internal(err)
		}
		next.UpdateTime = updated
		if active, err = s.ActiveSessionCount(ctx, tx, id); err != nil {
			return err
		}
		out = &next
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	s.changed(id)
	return out, active, nil
}

// DeleteUser deletes a user, with their sessions and API keys. check, if not
// nil, is called with the stored user inside the transaction, for the etag. The
// OWNER cannot be deleted.
func (s *Service) DeleteUser(ctx context.Context, id string, check func(cur *User) error) error {
	defer s.changed(id)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		cur, err := s.GetUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if check != nil {
			if err := check(cur); err != nil {
				return err
			}
		}
		if cur.Role == fractalv1.Role_OWNER {
			return ownerViolation(id, "the owner cannot be deleted")
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id); err != nil { // cascades
			return internal(err)
		}
		return nil
	})
}

// UserListSchema is what ListUsers filters and sorts by.
var UserListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"username":       {Column: "u.username", Type: filter.String, Sortable: true, SortColumn: "u.username_key", NotNull: true},
		"displayName":    {Column: "u.display_name", Type: filter.String, Sortable: true, NotNull: true},
		"email":          {Column: "u.email", Type: filter.String},
		"role":           {Column: "u.role", Type: filter.Enum, Enum: fractalv1.Role(0).Descriptor(), Sortable: true, NotNull: true},
		"enabled":        {Column: "u.enabled", Type: filter.Bool},
		"createTime":     {Column: "u.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"lastSignInTime": {Column: "u.last_sign_in_time", Type: filter.Timestamp, Sortable: true},
	},
	Key:          []string{"u.id"},
	DefaultOrder: "username",
}

// UserRow is a user with the number of sessions that have not expired.
type UserRow struct {
	*User
	ActiveSessions int
}

// ListUsers returns a page of users and how many there are in all that match
// cond, which comes from UserListSchema.Filter.
func (s *Service) ListUsers(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (rows []UserRow, next *filter.Cursor, total int, err error) {
	q := store.Query{
		Select: filter.SQL{
			Text: userColumnsOf("u") + ", (SELECT count(*) FROM sessions s WHERE s.user_id = u.id AND s.expire_time > ?)",
			Args: []any{s.now().UnixMicro()},
		},
		From:  filter.SQL{Text: "users u"},
		Where: []filter.SQL{cond},
		Order: order,
	}
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		rows, next, err = store.Page(ctx, tx, q, after, size, func(sc store.Scanner) (UserRow, error) {
			var active int
			u, err := scanUser(sc, &active)
			return UserRow{u, active}, err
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

// internalUnlessAPI makes a server fault of err unless it is an API error
// already.
func internalUnlessAPI(err error) error {
	var e *apierr.Error
	if errors.As(err, &e) {
		return err
	}
	return internal(err)
}

// ChangePasswordInput is the input of ChangePassword.
type ChangePasswordInput struct {
	UserID, CurrentPassword, NewPassword string
	Self                                 bool       // the caller is the target: CurrentPassword is required and checked
	KeepSessionID                        string     // the caller's session when Self; "" otherwise
	IP                                   netip.Addr // for the sign-in limiter
}

func errWrongCurrentPassword() *apierr.Error {
	return apierr.InvalidField("currentPassword", "is incorrect")
}

// ChangePassword sets a user's password. Only the OWNER changes the OWNER's.
// Someone changing their own must give the current one, and wrong guesses count
// toward the sign-in limits: a refusal by the limiter looks like a wrong
// password. Sessions are revoked as SetPassword does.
func (s *Service) ChangePassword(ctx context.Context, in ChangePasswordInput) (*User, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	u, err := s.GetUser(ctx, s.db.Reader(), in.UserID)
	if err != nil {
		return nil, err
	}
	if !in.Self && u.Role == fractalv1.Role_OWNER {
		return nil, apierr.PermissionDenied("only the owner can change the owner's password")
	}
	if err := ValidatePassword("newPassword", in.NewPassword, int(st.MinPasswordLength)); err != nil {
		return nil, err
	}
	if in.Self {
		if in.CurrentPassword == "" {
			return nil, apierr.InvalidField("currentPassword", "is required")
		}
		if err := s.checkCurrentPassword(ctx, u, in.CurrentPassword, in.IP, viewOf(st)); err != nil {
			return nil, err
		}
	}
	if err := s.SetPassword(ctx, in.UserID, in.NewPassword, in.KeepSessionID); err != nil {
		return nil, err
	}
	return s.GetUser(ctx, s.db.Reader(), in.UserID)
}

// checkCurrentPassword verifies a password the way SignIn does, under the
// limiter.
func (s *Service) checkCurrentPassword(ctx context.Context, u *User, pw string, ip netip.Addr, sv settingsView) error {
	finish, ok := s.limiter.begin(usernameKey(u.Username), addressKey(ip), sv.maxFailures, sv.lockout)
	if !ok {
		return errWrongCurrentPassword() // before any hashing
	}
	reported := false
	report := func(o outcome) {
		if !reported {
			reported = true
			finish(o)
		}
	}
	defer report(outcomeAborted)
	valid, _, err := s.verify(ctx, u.PasswordHash, pw)
	if err != nil {
		if errors.Is(err, errMalformedHash) {
			s.log.Error("a stored password hash is malformed", "user", u.ID)
		}
		return internal(err)
	}
	if !valid {
		report(outcomeFailed)
		return errWrongCurrentPassword()
	}
	report(outcomeSucceeded)
	return nil
}
