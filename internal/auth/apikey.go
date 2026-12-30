package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// apiKeyShownPrefix is how much of a secret is kept, to tell keys apart.
	apiKeyShownPrefix = 12
	maxKeyNameRunes   = 128
	maxAPIKeyLength   = 256
	// lastUsedInterval is how often a key's last_used_time is written.
	lastUsedInterval = time.Minute
)

// APIKey is a row of the api_keys table. The secret is not stored.
type APIKey struct {
	ID, UserID, DisplayName, Prefix string
	Permissions                     []fractalv1.Permission // empty = all of the owner's
	ExpireTime, LastUsedTime        time.Time              // zero = unset
	CreateTime                      time.Time
}

const apiKeyColumns = "k.id, k.user_id, k.display_name, k.permissions, k.prefix, k.expire_time, k.last_used_time, k.create_time"

func scanAPIKey(row rowScanner) (*APIKey, error) {
	var (
		k               APIKey
		perms           string
		expire, lastUse sql.NullInt64
		created         int64
	)
	if err := row.Scan(&k.ID, &k.UserID, &k.DisplayName, &perms, &k.Prefix, &expire, &lastUse, &created); err != nil {
		return nil, err
	}
	var err error
	if k.Permissions, err = parsePermissions(perms); err != nil {
		return nil, err
	}
	if expire.Valid {
		k.ExpireTime = time.UnixMicro(expire.Int64)
	}
	if lastUse.Valid {
		k.LastUsedTime = time.UnixMicro(lastUse.Int64)
	}
	k.CreateTime = time.UnixMicro(created)
	return &k, nil
}

// parsePermissions reads the stored list of permission names. An empty stored
// list gives nil, which means every permission of the user. A list that names
// only permissions this version does not know gives a non-nil empty slice: the
// key stays restricted, to nothing.
func parsePermissions(stored string) ([]fractalv1.Permission, error) {
	var names []string
	if err := json.Unmarshal([]byte(stored), &names); err != nil {
		return nil, err
	}
	var out []fractalv1.Permission
	if len(names) > 0 {
		out = []fractalv1.Permission{}
	}
	for _, n := range names {
		v, ok := fractalv1.Permission_value[n]
		if !ok || v == int32(fractalv1.Permission_PERMISSION_UNSPECIFIED) {
			continue // a name this version does not know grants nothing
		}
		out = append(out, fractalv1.Permission(v))
	}
	return out, nil
}

// newAPIKeySecret returns "frk_" and 32 random bytes in base64url.
func newAPIKeySecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return apiKeyPrefix + urlEnc.EncodeToString(b), nil
}

// intersect returns the permissions in both lists, in the order of user. A nil
// key list means every permission of the user; an empty one means none.
func intersect(user, key []fractalv1.Permission) []fractalv1.Permission {
	if key == nil {
		return user
	}
	out := make([]fractalv1.Permission, 0, len(user))
	for _, p := range user {
		if slices.Contains(key, p) {
			out = append(out, p)
		}
	}
	return out
}

// CreateAPIKeyInput is the input of CreateAPIKey.
type CreateAPIKeyInput struct {
	UserID, DisplayName string
	Permissions         []fractalv1.Permission
	ExpireTime          time.Time // zero = never
	Caller              *Principal
}

// CreateAPIKey makes a key for the caller's own account and returns it with its
// secret, which is never available again. A key is limited to permissions the
// caller holds now. A caller that is itself a key with a list of its own cannot
// widen it: asking for none passes that list on, and asking for some must stay
// within it.
func (s *Service) CreateAPIKey(ctx context.Context, in CreateAPIKeyInput) (*APIKey, string, error) {
	c := in.Caller
	if c == nil || in.UserID != c.UserID {
		return nil, "", apierr.PermissionDenied("API keys can only be created for your own account")
	}
	st, err := s.settings(ctx)
	if err != nil {
		return nil, "", err
	}
	if !st.AllowApiKeys {
		return nil, "", apierr.FailedPrecondition("API keys are disabled on this server")
	}
	name := strings.TrimSpace(in.DisplayName)
	if name == "" || utf8.RuneCountInString(name) > maxKeyNameRunes || !utf8.ValidString(name) {
		return nil, "", apierr.InvalidField("apiKey.displayName", "is required and must be valid text of at most %d characters", maxKeyNameRunes)
	}
	now := s.now()
	if !in.ExpireTime.IsZero() && !in.ExpireTime.After(now) {
		return nil, "", apierr.InvalidField("apiKey.expireTime", "must be in the future")
	}
	if c.APIKeyPermissions != nil && len(c.APIKeyPermissions) == 0 {
		return nil, "", apierr.PermissionDenied("this API key grants no permissions")
	}
	perms := slices.Clone(in.Permissions)
	for _, p := range perms {
		if _, ok := fractalv1.Permission_name[int32(p)]; !ok || p == fractalv1.Permission_PERMISSION_UNSPECIFIED {
			return nil, "", apierr.InvalidField("apiKey.permissions", "contains an unknown permission")
		}
	}
	slices.Sort(perms)
	perms = slices.Compact(perms)
	for _, p := range perms {
		if !c.Has(p) {
			return nil, "", apierr.PermissionDenied("you do not hold the permission %s", p)
		}
		if c.APIKeyPermissions != nil && !slices.Contains(c.APIKeyPermissions, p) {
			return nil, "", apierr.PermissionDenied("this API key does not include the permission %s", p)
		}
	}
	if len(perms) == 0 && c.APIKeyPermissions != nil {
		// The stored list, not its intersection: the new key narrows and widens
		// with its user exactly as its parent does, and can never reach further.
		perms = slices.Clone(c.APIKeyPermissions)
	}

	secret, err := newAPIKeySecret()
	if err != nil {
		return nil, "", internal(err)
	}
	names := make([]string, len(perms))
	for i, p := range perms {
		names[i] = p.String()
	}
	stored, err := jsonList(names)
	if err != nil {
		return nil, "", internal(err)
	}
	key := &APIKey{
		ID: store.NewID(store.PrefixAPIKey), UserID: in.UserID, DisplayName: name, Prefix: secret[:apiKeyShownPrefix],
		Permissions: perms, ExpireTime: in.ExpireTime.Truncate(time.Microsecond), CreateTime: now,
	}
	var expire any
	if !key.ExpireTime.IsZero() {
		expire = key.ExpireTime.UnixMicro()
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO api_keys (id, user_id, display_name, permissions, prefix, secret_hash,
			expire_time, create_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			key.ID, key.UserID, key.DisplayName, stored, key.Prefix, hashToken(secret), expire, now.UnixMicro())
		switch {
		case store.IsForeignKeyViolation(err): // the user was deleted meanwhile
			return apierr.NotFound("user %q not found", in.UserID)
		case err != nil:
			return internal(err)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return key, secret, nil
}

var apiKeyListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"createTime": {Column: "k.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"k.id"},
	DefaultOrder: "createTime desc",
}

// ListAPIKeys returns a page of a user's keys, newest first, expired ones
// included, and how many there are. It is NOT_FOUND for a user that does not
// exist.
func (s *Service) ListAPIKeys(ctx context.Context, userID string, after filter.Cursor, size int) ([]APIKey, *filter.Cursor, int, error) {
	order, err := apiKeyListSchema.Order("")
	if err != nil {
		return nil, nil, 0, err
	}
	q := store.Query{
		Select: filter.SQL{Text: apiKeyColumns},
		From:   filter.SQL{Text: "api_keys k"},
		Where:  []filter.SQL{{Text: "k.user_id = ?", Args: []any{userID}}},
		Order:  order,
	}
	var rows []APIKey
	var next *filter.Cursor
	var total int
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := s.GetUser(ctx, tx, userID); err != nil {
			return err
		}
		var err error
		rows, next, err = store.Page(ctx, tx, q, after, size, func(sc store.Scanner) (APIKey, error) {
			k, err := scanAPIKey(sc)
			if err != nil {
				return APIKey{}, err
			}
			return *k, nil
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

// GetAPIKey returns a key of the user. A key that does not exist or is another
// user's is NOT_FOUND.
func (s *Service) GetAPIKey(ctx context.Context, userID, id string) (*APIKey, error) {
	k, err := scanAPIKey(s.db.Reader().QueryRowContext(ctx,
		"SELECT "+apiKeyColumns+" FROM api_keys k WHERE k.id = ? AND k.user_id = ?", id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("API key %q not found", id)
	}
	if err != nil {
		return nil, internal(err)
	}
	return k, nil
}

// DeleteAPIKey deletes a key of the user; it stops working at once.
func (s *Service) DeleteAPIKey(ctx context.Context, userID, id string) error {
	defer s.changed(userID)
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM api_keys WHERE id = ? AND user_id = ?", id, userID)
		if err != nil {
			return internal(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return apierr.NotFound("API key %q not found", id)
		}
		return nil
	})
}

func errInvalidAPIKey() *apierr.Error {
	return apierr.Unauthenticated("the API key is invalid, expired or revoked")
}

// authenticateAPIKey checks a key against the database and the user that owns
// it. The permissions are those of the user now, limited to the key's list, so
// demoting the user narrows their keys at once.
func (s *Service) authenticateAPIKey(ctx context.Context, token string) (*Principal, error) {
	if len(token) > maxAPIKeyLength {
		return nil, errInvalidAPIKey()
	}
	allowed, err := s.AllowAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apierr.Unauthenticated("API keys are disabled on this server")
	}
	var (
		id, userID, perms, overrides, libraries string
		expire, lastUsed                        sql.NullInt64
		role                                    int32
		enabled                                 bool
	)
	err = s.db.Reader().QueryRowContext(ctx, `SELECT k.id, k.user_id, k.permissions, k.expire_time, k.last_used_time,
			u.role, u.permission_overrides, u.library_ids, u.enabled
		FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.secret_hash = ?`, hashToken(token)).
		Scan(&id, &userID, &perms, &expire, &lastUsed, &role, &overrides, &libraries, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvalidAPIKey()
	}
	if err != nil {
		return nil, internal(err)
	}
	now := s.now()
	if !enabled || (expire.Valid && expire.Int64 <= now.UnixMicro()) {
		return nil, errInvalidAPIKey()
	}
	keyPerms, err := parsePermissions(perms)
	if err != nil {
		return nil, internal(err)
	}
	p := &Principal{Plane: PlaneUser, UserID: userID, APIKeyID: id, APIKeyPermissions: keyPerms, Role: fractalv1.Role(role)}
	var ov []string
	if err := errors.Join(json.Unmarshal([]byte(overrides), &ov), json.Unmarshal([]byte(libraries), &p.LibraryIDs)); err != nil {
		return nil, internal(err)
	}
	p.Permissions = intersect(Resolve(p.Role, ov), keyPerms)

	// At most once a minute, so that a busy key does not make a write per request.
	if !lastUsed.Valid || lastUsed.Int64 < now.Add(-lastUsedInterval).UnixMicro() {
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE api_keys SET last_used_time = ? WHERE id = ? AND (last_used_time IS NULL OR last_used_time < ?)",
				now.UnixMicro(), id, now.Add(-lastUsedInterval).UnixMicro())
			return err
		})
		if err != nil {
			s.log.Warn("could not record the use of an API key", "key", id, "error", err)
		}
	}
	return p, nil
}
