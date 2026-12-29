package api

import "github.com/ringmaster217/fractal/internal/api/codec"

// NewETag makes an etag from the parts, which must not contain NUL. Build it
// from stored state, such as an ID and a revision column or update_time, never
// from the rendered response, which varies with the user and the view.
func NewETag(parts ...string) string { return codec.ETag(parts...) }

// CheckETag compares the etag a client sent with the resource's current one. A
// client that sends none gets no check; a stale one is ABORTED. Call it in the
// same transaction as the write. PATCH sends the etag in the resource, DELETE
// in the request (?etag=).
func CheckETag(current, supplied string) error { return codec.CheckETag(current, supplied) }
