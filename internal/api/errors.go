package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// writeError sends e: as the envelope of spec section 2.16, or for a bare route
// as a status alone. Nothing is written once a response has started.
func writeError(rec *recorder, bare bool, e *apierr.Error) {
	if rec.status != 0 {
		return
	}
	h := rec.Header()
	// Whatever the handler said about its response does not apply to the
	// error, which must not be cached as if it were a segment.
	for _, name := range []string{"Content-Type", "Cache-Control", "ETag", "Last-Modified", "Content-Length"} {
		h.Del(name)
	}
	h.Set("Cache-Control", "no-store")
	status := e.HTTPStatus()
	if bare {
		h.Set("Content-Length", "0")
		rec.WriteHeader(status)
		return
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	if status == http.StatusUnauthorized {
		h.Set("WWW-Authenticate", "Bearer")
	}
	rec.WriteHeader(status)
	// A failed write means the client has gone; there is nothing to report.
	_, _ = rec.Write(encodeError(e, status))
}

// encodeError leaves empty values out, as the examples in the spec do.
func encodeError(e *apierr.Error, status int) []byte {
	body := &fractalv1.ErrorBody{
		Code:    int32(status),
		Message: strings.ToValidUTF8(e.Message, string(utf8.RuneError)),
		Status:  e.Code,
	}
	for _, d := range e.Details {
		// A detail that cannot be encoded is dropped rather than losing the
		// error.
		if packed, err := anypb.New(d); err == nil {
			body.Details = append(body.Details, packed)
		}
	}
	raw, err := protojson.Marshal(&fractalv1.ErrorResponse{Error: body})
	if err != nil {
		body.Details = nil
		raw, _ = protojson.Marshal(&fractalv1.ErrorResponse{Error: body})
	}
	// protojson varies its whitespace on purpose.
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		return raw
	}
	return out.Bytes()
}
