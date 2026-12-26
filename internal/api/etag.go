package api

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// NewETag makes an etag from the parts, which must not contain NUL. Build it
// from stored state, such as an ID and a revision column or update_time, never
// from the rendered response, which varies with the user and the view.
func NewETag(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// CheckETag compares the etag a client sent with the resource's current one. A
// client that sends none gets no check; a stale one is ABORTED. Call it in the
// same transaction as the write. PATCH sends the etag in the resource, DELETE
// in the request (?etag=).
func CheckETag(current, supplied string) error {
	if supplied != "" && supplied != current {
		return apierr.Aborted("etag does not match: read the resource again and retry")
	}
	return nil
}
