// Command sign signs the checksums of a release, and makes the key pair to sign
// them with.
//
//	go run ./internal/update/sign -generate
//	FRACTAL_SIGNING_KEY=… go run ./internal/update/sign dist/SHA256SUMS
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ringmaster217/fractal/internal/update"
)

const keyVariable = "FRACTAL_SIGNING_KEY"

func main() {
	generate := flag.Bool("generate", false, "make a new key pair and print it")
	flag.Parse()
	public, err := update.PublicKey()
	if err == nil {
		if *generate {
			err = newPair(os.Stdout)
		} else {
			err = sign(flag.Args(), os.Getenv(keyVariable), public)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sign:", err)
		os.Exit(1)
	}
}

func newPair(out io.Writer) error {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, `Public key, for publicKey in internal/update/key.go:
  %s

Private key, for the %s secret. Keep a copy somewhere safe, and
nowhere else: whoever has it can run code on every install.
  %s
`, base64.StdEncoding.EncodeToString(public), keyVariable, base64.StdEncoding.EncodeToString(private.Seed()))
	return err
}

// sign writes the signature of the file named by args beside it. It refuses a
// key that the programs of the release would not accept.
func sign(args []string, secret string, public ed25519.PublicKey) error {
	if len(args) != 1 {
		return errors.New("name the SHA256SUMS file to sign")
	}
	if public == nil {
		return errors.New("internal/update/key.go has no public key: run this with -generate")
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(secret))
	if err != nil || len(seed) != ed25519.SeedSize {
		return fmt.Errorf("%s is not set to a private key", keyVariable)
	}
	private := ed25519.NewKeyFromSeed(seed)
	if !public.Equal(private.Public()) {
		return fmt.Errorf("%s does not belong to the public key in internal/update/key.go", keyVariable)
	}
	sums, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	return os.WriteFile(args[0]+".sig", update.Sign(private, sums), 0o644) //nolint:gosec // Published.
}
