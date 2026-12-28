package auth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

func TestAccessToken(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(1_700_000_000, 0)
	valid := accessClaims{Sub: "u_1", Sid: "s_1", Pwt: 42, Iat: now.Unix(), Exp: now.Add(time.Hour).Unix()}
	token, err := signAccessToken(key, valid)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "eyJ") {
		t.Errorf("token %q does not start with eyJ", token)
	}
	got, err := verifyAccessToken(key, token, now)
	if err != nil || got.Sub != "u_1" || got.Sid != "s_1" || got.Pwt != 42 {
		t.Fatalf("verify = %+v, %v", got, err)
	}

	// claims signs a token with the right key but other claims.
	claims := func(v any) string {
		payload, _ := json.Marshal(v)
		signing := jwtHeader + "." + urlEnc.EncodeToString(payload)
		return signing + "." + urlEnc.EncodeToString(sign(key, signing))
	}
	base := map[string]any{"typ": "access", "sub": "u_1", "sid": "s_1", "pwt": 1, "iat": 1, "exp": now.Add(time.Hour).Unix()}
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}
	parts := strings.Split(token, ".")
	otherKey, _ := signAccessToken([]byte("another key another key another!"), valid)
	for name, bad := range map[string]string{
		"tampered payload":   parts[0] + "." + urlEnc.EncodeToString([]byte(`{"typ":"access","sub":"u_2","sid":"s_1","pwt":42,"iat":1,"exp":9999999999}`)) + "." + parts[2],
		"tampered signature": parts[0] + "." + parts[1] + "." + strings.Repeat("A", len(parts[2])),
		"no signature":       parts[0] + "." + parts[1] + ".",
		"other key":          otherKey,
		"alg none":           urlEnc.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + parts[1] + ".",
		"alg HS512":          urlEnc.EncodeToString([]byte(`{"alg":"HS512","typ":"JWT"}`)) + "." + parts[1] + "." + parts[2],
		"header with space":  urlEnc.EncodeToString([]byte(`{"alg": "HS256","typ":"JWT"}`)) + "." + parts[1] + "." + parts[2],
		"two segments":       parts[0] + "." + parts[1],
		"four segments":      token + ".x",
		"empty":              "",
		"unknown claim":      claims(with("admin", true)),
		"wrong typ":          claims(with("typ", "refresh")),
		"empty sub":          claims(with("sub", "")),
		"empty sid":          claims(with("sid", "")),
		"expired":            claims(with("exp", now.Unix())),
		"not json":           claims("text"),
	} {
		_, err := verifyAccessToken(key, bad, now)
		if e := apierr.From(err); err == nil || e.Code != code.Code_UNAUTHENTICATED {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := verifyAccessToken(key, claims(base), now); err != nil {
		t.Errorf("control token rejected: %v", err)
	}
	if _, err := verifyAccessToken(key, token, now.Add(time.Hour)); err == nil {
		t.Error("expired token accepted")
	}
}

func TestRefreshToken(t *testing.T) {
	a, ha, err := newRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := newRefreshToken()
	if !strings.HasPrefix(a, "rt_") || a == b || len(a) < 40 || ha != hashToken(a) || ha == a || len(ha) != 64 {
		t.Errorf("token %q hash %q", a, ha)
	}
}
