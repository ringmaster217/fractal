package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/store"
)

// Token prefixes.
const (
	accessPrefix  = "eyJ" // every JWT with the header below begins with it
	refreshPrefix = "rt_"
	apiKeyPrefix  = "frk_" // API key secrets; distinct from the "ak_" of their IDs
)

var urlEnc = base64.RawURLEncoding

// jwtHeader is the only header an access token may have, byte for byte. That
// leaves no room for "alg": "none" or for choosing another algorithm.
var jwtHeader = urlEnc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))

type accessClaims struct {
	Typ string `json:"typ"`
	Sub string `json:"sub"` // user ID
	Sid string `json:"sid"` // session ID
	Pwt int64  `json:"pwt"` // the user's password_update_time, microseconds
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

func errInvalidAccessToken() *apierr.Error {
	return apierr.Unauthenticated("the access token is invalid or has expired")
}

func signAccessToken(key []byte, c accessClaims) (string, error) {
	c.Typ = "access"
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	signing := jwtHeader + "." + urlEnc.EncodeToString(payload)
	return signing + "." + urlEnc.EncodeToString(sign(key, signing)), nil
}

func sign(key []byte, signing string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(signing))
	return mac.Sum(nil)
}

// verifyAccessToken checks the signature, the claims and the expiry. The
// cause of a failure is never sent to the client.
func verifyAccessToken(key []byte, token string, now time.Time) (*accessClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != jwtHeader {
		return nil, errInvalidAccessToken()
	}
	got, err := urlEnc.DecodeString(parts[2])
	if err != nil || !hmac.Equal(got, sign(key, parts[0]+"."+parts[1])) {
		return nil, errInvalidAccessToken()
	}
	payload, err := urlEnc.DecodeString(parts[1])
	if err != nil {
		return nil, errInvalidAccessToken()
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	var c accessClaims
	if err := dec.Decode(&c); err != nil || dec.More() {
		return nil, errInvalidAccessToken()
	}
	if c.Typ != "access" || c.Sub == "" || c.Sid == "" || c.Exp <= now.Unix() {
		return nil, errInvalidAccessToken()
	}
	return &c, nil
}

// newRefreshToken returns a refresh token and the hash that is stored for it.
func newRefreshToken() (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	token = refreshPrefix + urlEnc.EncodeToString(b)
	return token, hashToken(token), nil
}

// hashToken is what the database holds in place of a token.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// signingKey returns the key access tokens are signed with, making it on first
// use. It is cached once read; a failure is retried at the next call.
func (s *Service) signingKey(ctx context.Context) ([]byte, error) {
	if k := s.key.Load(); k != nil {
		return *k, nil
	}
	read := func() ([]byte, bool, error) {
		v, ok, err := store.GetMeta(ctx, s.db.Reader(), store.MetaTokenSigningKey)
		if err != nil || !ok {
			return nil, false, err
		}
		k, err := base64.StdEncoding.DecodeString(v)
		if err != nil || len(k) < 32 {
			return nil, false, fmt.Errorf("the stored token signing key is unusable")
		}
		return k, true, nil
	}
	k, ok, err := read()
	if err != nil {
		return nil, err
	}
	if !ok {
		fresh := make([]byte, 32)
		if _, err := rand.Read(fresh); err != nil {
			return nil, err
		}
		// Two first uses agree on one key: the first insert wins.
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			return store.InsertMetaIfAbsent(ctx, tx, store.MetaTokenSigningKey, base64.StdEncoding.EncodeToString(fresh))
		})
		if err != nil {
			return nil, err
		}
		if k, ok, err = read(); err != nil {
			return nil, err
		} else if !ok {
			return nil, errors.New("the token signing key was not stored")
		}
	}
	s.key.Store(&k)
	return k, nil
}

// mintAccess makes the access token of a session.
func (s *Service) mintAccess(key []byte, userID, sessionID string, pwUpdate, now time.Time, lifetime time.Duration) (string, error) {
	return signAccessToken(key, accessClaims{
		Sub: userID, Sid: sessionID, Pwt: pwUpdate.UnixMicro(),
		Iat: now.Unix(), Exp: now.Add(lifetime).Unix(),
	})
}
