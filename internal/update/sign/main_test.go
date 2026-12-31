package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestSign(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := base64.StdEncoding.EncodeToString(private.Seed())
	sums := filepath.Join(t.TempDir(), "SHA256SUMS")
	if err := os.WriteFile(sums, []byte("abc  file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"no public key":      sign([]string{sums}, secret, nil),
		"no secret":          sign([]string{sums}, "", public),
		"another public key": sign([]string{sums}, secret, other),
		"no file":            sign(nil, secret, public),
	} {
		if err == nil {
			t.Errorf("%s: signed", name)
		}
	}
	if err := sign([]string{sums}, secret+"\n", public); err != nil {
		t.Fatal(err)
	}
	signature, err := os.ReadFile(sums + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.StdEncoding.DecodeString(string(signature[:len(signature)-1]))
	if err != nil || !ed25519.Verify(public, []byte("abc  file\n"), decoded) {
		t.Errorf("the signature does not verify: %v", err)
	}
}
