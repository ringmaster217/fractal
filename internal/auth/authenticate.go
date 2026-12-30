package auth

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Verifier checks a credential that is not an access token and returns who it
// belongs to. It returns an UNAUTHENTICATED error for a bad one.
type Verifier func(ctx context.Context, token string) (*Principal, error)

// RegisterVerifier sends tokens that start with prefix to v. Call it before
// serving. It panics if the prefix is taken or is one the service handles.
func (s *Service) RegisterVerifier(prefix string, v Verifier) {
	if prefix == "" || strings.HasPrefix(prefix, accessPrefix) || strings.HasPrefix(accessPrefix, prefix) || isNeverBearer(prefix) ||
		strings.HasPrefix(prefix, apiKeyPrefix) || strings.HasPrefix(apiKeyPrefix, prefix) {
		panic("auth: cannot register verifier for prefix " + prefix)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.verifiers {
		if strings.HasPrefix(p, prefix) || strings.HasPrefix(prefix, p) {
			panic("auth: verifier prefix " + prefix + " overlaps " + p)
		}
	}
	s.verifiers[prefix] = v
}

// isNeverBearer reports whether tokens of this prefix are never bearer
// credentials: refresh, enrollment and ticket tokens (spec section 2.2).
func isNeverBearer(token string) bool {
	for _, p := range []string{refreshPrefix, "wet_", "wrt_", "et_"} {
		if strings.HasPrefix(token, p) || strings.HasPrefix(p, token) {
			return true
		}
	}
	return false
}

func errNoBearer() *apierr.Error { return apierr.Unauthenticated("a bearer token is required") }

// Authenticate turns the value of an Authorization header into a Principal. It
// does not check the plane: the middleware does. Every failure is
// UNAUTHENTICATED.
func (s *Service) Authenticate(ctx context.Context, authorization string) (*Principal, error) {
	scheme, token, ok := strings.Cut(authorization, " ")
	token = strings.TrimSpace(token)
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return nil, errNoBearer()
	}
	switch {
	case strings.HasPrefix(token, accessPrefix):
		return s.authenticateAccess(ctx, token)
	case strings.HasPrefix(token, apiKeyPrefix):
		return s.authenticateAPIKey(ctx, token)
	case isNeverBearer(token):
		// Without a lookup: a refresh token sent as a bearer must never be able
		// to trigger reuse detection.
		return nil, apierr.Unauthenticated("this token cannot be used as a bearer credential")
	}
	s.mu.RLock()
	var verify Verifier
	for prefix, v := range s.verifiers {
		if strings.HasPrefix(token, prefix) {
			verify = v
			break
		}
	}
	s.mu.RUnlock()
	if verify == nil {
		return nil, apierr.Unauthenticated("the token is not recognised")
	}
	return verify(ctx, token)
}

// authenticateAccess verifies an access token and checks it against the
// session and the user, in one read.
func (s *Service) authenticateAccess(ctx context.Context, token string) (*Principal, error) {
	key, err := s.signingKey(ctx)
	if err != nil {
		return nil, internal(err)
	}
	now := s.now()
	claims, err := verifyAccessToken(key, token, now)
	if err != nil {
		return nil, err
	}
	var (
		role                  int32
		overrides, libraries  string
		enabled               bool
		pwUpdate, sessionExpr int64
	)
	err = s.db.Reader().QueryRowContext(ctx, `SELECT u.role, u.permission_overrides, u.library_ids, u.enabled,
			u.password_update_time, s.expire_time
		FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.id = ? AND u.id = ?`, claims.Sid, claims.Sub).
		Scan(&role, &overrides, &libraries, &enabled, &pwUpdate, &sessionExpr)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvalidAccessToken()
	}
	if err != nil {
		return nil, internal(err)
	}
	if sessionExpr <= now.UnixMicro() || !enabled || pwUpdate != claims.Pwt {
		return nil, errInvalidAccessToken()
	}
	p := &Principal{Plane: PlaneUser, UserID: claims.Sub, SessionID: claims.Sid, Role: fractalv1.Role(role)}
	var ov []string
	if err := errors.Join(json.Unmarshal([]byte(overrides), &ov), json.Unmarshal([]byte(libraries), &p.LibraryIDs)); err != nil {
		return nil, internal(err)
	}
	p.Permissions = Resolve(p.Role, ov)
	return p, nil
}
