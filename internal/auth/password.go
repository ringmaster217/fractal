package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// HashParams are the Argon2id parameters new hashes are made with.
type HashParams struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	SaltLen int
	KeyLen  uint32
}

// DefaultHashParams are 64 MiB, two passes and one lane.
var DefaultHashParams = HashParams{Memory: 64 * 1024, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}

// What a stored hash may ask for, so that a corrupt row cannot exhaust the
// host.
const (
	maxHashMemory  = 1 << 20 // KiB, 1 GiB
	maxHashTime    = 10
	maxHashThreads = 64
	maxHashKeyLen  = 1024
)

const maxPasswordBytes = 1024

var b64 = base64.RawStdEncoding

// HashPassword returns the PHC string of pw:
// $argon2id$v=19$m=65536,t=2,p=1$salt$key.
func HashPassword(pw string, p HashParams) (string, error) {
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

var errMalformedHash = errors.New("malformed password hash")

// parseHash reads the parameters, salt and key out of a PHC string.
func parseHash(encoded string) (p HashParams, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return p, nil, nil, errMalformedHash
	}
	if v, ok := strings.CutPrefix(parts[2], "v="); !ok || v != strconv.Itoa(argon2.Version) {
		return p, nil, nil, errMalformedHash
	}
	var m, t, th uint64
	for _, kv := range strings.Split(parts[3], ",") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return p, nil, nil, errMalformedHash
		}
		n, err := strconv.ParseUint(v, 10, 32)
		if err != nil {
			return p, nil, nil, errMalformedHash
		}
		switch k {
		case "m":
			m = n
		case "t":
			t = n
		case "p":
			th = n
		default:
			return p, nil, nil, errMalformedHash
		}
	}
	if m == 0 || m > maxHashMemory || t == 0 || t > maxHashTime || th == 0 || th > maxHashThreads {
		return p, nil, nil, errMalformedHash
	}
	if salt, err = b64.DecodeString(parts[4]); err != nil || len(salt) == 0 {
		return p, nil, nil, errMalformedHash
	}
	if key, err = b64.DecodeString(parts[5]); err != nil || len(key) == 0 || len(key) > maxHashKeyLen {
		return p, nil, nil, errMalformedHash
	}
	return HashParams{Memory: uint32(m), Time: uint32(t), Threads: uint8(th), SaltLen: len(salt), KeyLen: uint32(len(key))}, salt, key, nil
}

// VerifyPassword checks pw against encoded, using the parameters written in it.
// rehash reports that they differ from current, so the hash should be remade.
func VerifyPassword(encoded, pw string, current HashParams) (ok, rehash bool, err error) {
	p, salt, key, err := parseHash(encoded)
	if err != nil {
		return false, false, err
	}
	got := argon2.IDKey([]byte(pw), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	ok = subtle.ConstantTimeCompare(got, key) == 1
	return ok, ok && p != current, nil
}

// ValidatePassword checks a new password against the minimum length. field is
// the request field an error names: "password", "user.password" or
// "newPassword".
func ValidatePassword(field, pw string, minLen int) error {
	switch {
	case !utf8.ValidString(pw):
		return apierr.InvalidField(field, "must be valid UTF-8")
	case utf8.RuneCountInString(pw) < minLen:
		return apierr.InvalidField(field, "must be at least %d characters", minLen)
	case len(pw) > maxPasswordBytes:
		return apierr.InvalidField(field, "must be at most %d bytes", maxPasswordBytes)
	}
	return nil
}

// ValidateUsername checks and returns a username: trimmed, 1 to 64 runes, with
// no whitespace or control characters. field is the request field an error
// names: "username" or "user.username".
func ValidateUsername(field, name string) (string, error) {
	name = strings.TrimSpace(name)
	switch n := utf8.RuneCountInString(name); {
	case !utf8.ValidString(name):
		return "", apierr.InvalidField(field, "must be valid UTF-8")
	case n == 0:
		return "", apierr.InvalidField(field, "is required")
	case n > 64:
		return "", apierr.InvalidField(field, "must be at most 64 characters")
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", apierr.InvalidField(field, "must not contain spaces or control characters")
		}
	}
	return name, nil
}

// hasher runs Argon2 under a limit on how many run at once, so that a burst of
// sign-ins cannot allocate memory without bound.
type hasher struct {
	slots chan struct{}
}

func newHasher(n int) *hasher { return &hasher{slots: make(chan struct{}, n)} }

func (h *hasher) acquire(ctx context.Context) (release func(), err error) {
	select {
	case h.slots <- struct{}{}:
		return func() { <-h.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
