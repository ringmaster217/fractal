package auth

import (
	"strings"
	"testing"
)

// cheap parameters keep the tests fast.
var cheap = HashParams{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func TestHashPassword(t *testing.T) {
	a, err := HashPassword("correct horse", cheap)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := HashPassword("correct horse", cheap)
	if !strings.HasPrefix(a, "$argon2id$v=19$m=64,t=1,p=1$") || a == b {
		t.Errorf("hash %q / %q: wrong format or salt reused", a, b)
	}
	ok, rehash, err := VerifyPassword(a, "correct horse", cheap)
	if !ok || rehash || err != nil {
		t.Errorf("right password: %v %v %v", ok, rehash, err)
	}
	ok, rehash, err = VerifyPassword(a, "wrong", cheap)
	if ok || rehash || err != nil {
		t.Errorf("wrong password: %v %v %v", ok, rehash, err)
	}
}

// The parameters come from the stored string, and a change in the current ones
// asks for a rehash.
func TestVerifyPasswordParams(t *testing.T) {
	old := HashParams{Memory: 32, Time: 2, Threads: 2, SaltLen: 16, KeyLen: 32}
	h, err := HashPassword("pw", old)
	if err != nil {
		t.Fatal(err)
	}
	ok, rehash, err := VerifyPassword(h, "pw", cheap)
	if !ok || !rehash || err != nil {
		t.Errorf("old params: %v %v %v", ok, rehash, err)
	}
	if ok, rehash, _ := VerifyPassword(h, "pw", old); !ok || rehash {
		t.Errorf("same params: %v %v", ok, rehash)
	}
	if ok, rehash, _ := VerifyPassword(h, "no", cheap); ok || rehash {
		t.Error("a wrong password must not ask for a rehash")
	}
}

func TestVerifyPasswordMalformed(t *testing.T) {
	good, _ := HashPassword("pw", cheap)
	parts := strings.Split(good, "$")
	with := func(i int, v string) string {
		p := append([]string(nil), parts...)
		p[i] = v
		return strings.Join(p, "$")
	}
	for name, h := range map[string]string{
		"empty":         "",
		"plain":         "hunter2",
		"truncated":     strings.Join(parts[:5], "$"),
		"bad version":   with(2, "v=18"),
		"other variant": with(1, "argon2i"),
		"huge memory":   with(3, "m=4294967295,t=1,p=1"),
		"1 TiB memory":  with(3, "m=1073741824,t=1,p=1"),
		"huge time":     with(3, "m=64,t=1000,p=1"),
		"zero time":     with(3, "m=64,t=0,p=1"),
		"unknown param": with(3, "m=64,t=1,p=1,x=1"),
		"not a number":  with(3, "m=a,t=1,p=1"),
		"bad salt":      with(4, "!!!"),
		"empty key":     with(5, ""),
	} {
		if _, _, err := VerifyPassword(h, "pw", cheap); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	for pw, ok := range map[string]bool{
		"":                        false,
		"1234567":                 false,
		"12345678":                true,
		"ééééééés":                true, // runes, not bytes
		"éééééé":                  false,
		strings.Repeat("a", 1024): true,
		strings.Repeat("a", 1025): false,
		"abcdefgh\xff":            false,
		"with spaces are fine ok": true,
	} {
		if err := ValidatePassword("password", pw, 8); (err == nil) != ok {
			t.Errorf("ValidatePassword(%q) = %v", pw, err)
		}
	}
}

func TestValidateUsername(t *testing.T) {
	for name, want := range map[string]string{" aaron ": "aaron", "A": "A", strings.Repeat("é", 64): strings.Repeat("é", 64)} {
		if got, err := ValidateUsername("username", name); err != nil || got != want {
			t.Errorf("ValidateUsername(%q) = %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"", "   ", "a b", "a\tb", "a\x00b", strings.Repeat("a", 65), "\xff"} {
		if _, err := ValidateUsername("username", name); err == nil {
			t.Errorf("ValidateUsername(%q) succeeded", name)
		}
	}
}

// The defaults must work, as every other test uses cheap parameters.
func TestDefaultHashParams(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	h, err := HashPassword("pw", DefaultHashParams)
	if err != nil {
		t.Fatal(err)
	}
	if ok, rehash, err := VerifyPassword(h, "pw", DefaultHashParams); !ok || rehash || err != nil {
		t.Errorf("%v %v %v", ok, rehash, err)
	}
}
