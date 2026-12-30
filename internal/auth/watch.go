package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// OnChange registers fn to be called after a change that can alter what a
// signed-in caller may do: a user edited or deleted, a password changed, a
// session or an API key revoked. userID is the user concerned, or "" if it is
// not known and every holder of a credential should look again. Register before
// serving. fn runs on the caller's goroutine, outside any transaction.
func (s *Service) OnChange(fn func(userID string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watchers = append(s.watchers, fn)
}

func (s *Service) changed(userID string) {
	s.mu.RLock()
	watchers := slices.Clone(s.watchers)
	s.mu.RUnlock()
	for _, fn := range watchers {
		fn(userID)
	}
}

// Revalidate returns a user-plane principal as it stands now, for something
// that outlives the request that authenticated it, such as an event stream. The
// session or API key behind it must still exist and the user be enabled;
// otherwise it is UNAUTHENTICATED. The expiry of an access token does not end
// what was opened with it.
func (s *Service) Revalidate(ctx context.Context, p *Principal) (*Principal, error) {
	var (
		role                 int32
		overrides, libraries string
		enabled              bool
		expire               sql.NullInt64
		keyPerms             string
	)
	now := s.now().UnixMicro()
	gone := apierr.Unauthenticated("the credential is no longer valid")
	var err error
	switch {
	case p.SessionID != "":
		err = s.db.Reader().QueryRowContext(ctx, `SELECT u.role, u.permission_overrides, u.library_ids, u.enabled, s.expire_time, '[]'
			FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = ? AND u.id = ?`, p.SessionID, p.UserID).
			Scan(&role, &overrides, &libraries, &enabled, &expire, &keyPerms)
	case p.APIKeyID != "":
		allowed, aerr := s.AllowAPIKeys(ctx)
		if aerr != nil {
			return nil, aerr
		}
		if !allowed {
			return nil, gone
		}
		err = s.db.Reader().QueryRowContext(ctx, `SELECT u.role, u.permission_overrides, u.library_ids, u.enabled, k.expire_time, k.permissions
			FROM api_keys k JOIN users u ON u.id = k.user_id WHERE k.id = ? AND u.id = ?`, p.APIKeyID, p.UserID).
			Scan(&role, &overrides, &libraries, &enabled, &expire, &keyPerms)
	default:
		return nil, gone
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, gone
	}
	if err != nil {
		return nil, internal(err)
	}
	if !enabled || (expire.Valid && expire.Int64 <= now) {
		return nil, gone
	}
	out := &Principal{Plane: PlaneUser, UserID: p.UserID, SessionID: p.SessionID, APIKeyID: p.APIKeyID, Role: fractalv1.Role(role)}
	var ov []string
	if err := errors.Join(json.Unmarshal([]byte(overrides), &ov), json.Unmarshal([]byte(libraries), &out.LibraryIDs)); err != nil {
		return nil, internal(err)
	}
	out.Permissions = Resolve(out.Role, ov)
	if p.APIKeyID != "" {
		if out.APIKeyPermissions, err = parsePermissions(keyPerms); err != nil {
			return nil, internal(err)
		}
		out.Permissions = intersect(out.Permissions, out.APIKeyPermissions)
	}
	return out, nil
}

// Changed tells the watchers that a user was changed by other than this
// service, as an import does.
func (s *Service) Changed(userID string) { s.changed(userID) }

// UnusablePassword is the hash of a password nobody knows, for an account that
// is to have none until it is given one.
func (s *Service) UnusablePassword(ctx context.Context) (string, error) {
	return s.hash(ctx, rand.Text())
}
