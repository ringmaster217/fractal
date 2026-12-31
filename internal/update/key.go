package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
)

// Both are variables so that a build can set them with
// -ldflags "-X github.com/ringmaster217/fractal/internal/update.NAME=value".
var (
	// publicKey is the Ed25519 key that releases are signed with, in base64.
	// "go run ./internal/update/sign -generate" makes a pair. While it is empty
	// nothing is installed; new releases are only reported.
	publicKey = "CljQSpMF6vgY/21Yo6+RfPrNR1OatcsV8gtb5nCvw44="
	// packaging is "container" in the container image.
	packaging = ""
)

const packagingContainer = "container"

// PublicKey is the key that releases are signed with, or nil if this build has
// none.
func PublicKey() (ed25519.PublicKey, error) { return parsePublicKey(publicKey) }

func parsePublicKey(s string) (ed25519.PublicKey, error) {
	if s == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("the compiled-in release key is not an Ed25519 public key in base64")
	}
	return key, nil
}

// Container reports whether this build is the one in the container image.
func Container() bool { return packaging == packagingContainer }
