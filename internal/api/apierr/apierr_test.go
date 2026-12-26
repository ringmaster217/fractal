package apierr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

func TestConstructorsAndStatus(t *testing.T) {
	for _, tt := range []struct {
		err    *Error
		code   code.Code
		status int
	}{
		{InvalidArgument("x"), code.Code_INVALID_ARGUMENT, 400},
		{InvalidField("f", "x"), code.Code_INVALID_ARGUMENT, 400},
		{FailedPrecondition("x"), code.Code_FAILED_PRECONDITION, 400},
		{New(code.Code_OUT_OF_RANGE, "x"), code.Code_OUT_OF_RANGE, 400},
		{Unauthenticated("x"), code.Code_UNAUTHENTICATED, 401},
		{PermissionDenied("x"), code.Code_PERMISSION_DENIED, 403},
		{NotFound("x"), code.Code_NOT_FOUND, 404},
		{AlreadyExists("x"), code.Code_ALREADY_EXISTS, 409},
		{Aborted("x"), code.Code_ABORTED, 409},
		{ResourceExhausted("x"), code.Code_RESOURCE_EXHAUSTED, 429},
		{New(code.Code_CANCELLED, "x"), code.Code_CANCELLED, 499},
		{New(code.Code_UNIMPLEMENTED, "x"), code.Code_UNIMPLEMENTED, 501},
		{New(code.Code_UNAVAILABLE, "x"), code.Code_UNAVAILABLE, 503},
		{New(code.Code_DEADLINE_EXCEEDED, "x"), code.Code_DEADLINE_EXCEEDED, 504},
		{New(code.Code_DATA_LOSS, "x"), code.Code_DATA_LOSS, 500},
		{Internal(io.EOF), code.Code_INTERNAL, 500},
		{Status(400), code.Code_INVALID_ARGUMENT, 400},
		{Status(401), code.Code_UNAUTHENTICATED, 401},
		{Status(403), code.Code_PERMISSION_DENIED, 403},
		{Status(404), code.Code_NOT_FOUND, 404},
		{Status(409), code.Code_ABORTED, 409},
		{Status(416), code.Code_INVALID_ARGUMENT, 416},
		{Status(429), code.Code_RESOURCE_EXHAUSTED, 429},
		{Status(500), code.Code_INTERNAL, 500},
		{Status(502), code.Code_UNKNOWN, 502},
		{Status(503), code.Code_UNAVAILABLE, 503},
	} {
		if tt.err.Code != tt.code || tt.err.HTTPStatus() != tt.status {
			t.Errorf("%q: %s %d, want %s %d", tt.err.Message, tt.err.Code, tt.err.HTTPStatus(), tt.code, tt.status)
		}
	}
}

func TestDetails(t *testing.T) {
	if e := FailedPrecondition("100% sure"); len(e.Details) != 0 || e.Message != "100% sure" {
		t.Errorf("no violations: %q %v", e.Message, e.Details)
	}
	if e := ResourceExhausted("full"); len(e.Details) != 0 {
		t.Errorf("no violations: %v", e.Details)
	}
	e := FailedPrecondition("x", &errdetails.PreconditionFailure_Violation{Type: "T"})
	if _, ok := e.Details[0].(*errdetails.PreconditionFailure); !ok || len(e.Details) != 1 {
		t.Errorf("details = %v", e.Details)
	}
	q := ResourceExhausted("x", &errdetails.QuotaFailure_Violation{Subject: "s"})
	if _, ok := q.Details[0].(*errdetails.QuotaFailure); !ok {
		t.Errorf("details = %v", q.Details)
	}
	base := NotFound("x")
	with := base.WithDetails(&errdetails.ResourceInfo{})
	if len(base.Details) != 0 || len(with.Details) != 1 {
		t.Errorf("WithDetails changed the original: %v %v", base.Details, with.Details)
	}
}

func TestInvalidUTF8IsReplaced(t *testing.T) {
	e := InvalidField("a\xff", "bad %s", "b\xfe")
	v := e.Details[0].(*errdetails.BadRequest).FieldViolations[0]
	for _, s := range []string{e.Message, v.Field, v.Description, NotFound("%s", "\xff").Message} {
		if !utf8.ValidString(s) {
			t.Errorf("%q is not valid UTF-8", s)
		}
	}
}

func TestFrom(t *testing.T) {
	known := NotFound("gone")
	if got := From(fmt.Errorf("loading: %w", known)); got != known {
		t.Errorf("wrapped: %v", got)
	}
	if got := From(&http.MaxBytesError{Limit: 3}); got.HTTPStatus() != 413 || got.Code != code.Code_INVALID_ARGUMENT {
		t.Errorf("too large: %v %d", got.Code, got.HTTPStatus())
	}
	if got := From(context.Canceled); got.Code != code.Code_CANCELLED {
		t.Errorf("cancelled: %v", got.Code)
	}
	if got := From(context.DeadlineExceeded); got.Code != code.Code_DEADLINE_EXCEEDED {
		t.Errorf("deadline: %v", got.Code)
	}
	cause := errors.New("disk on fire")
	got := From(cause)
	if got.Code != code.Code_INTERNAL || got.Message != "internal error" || !errors.Is(got, cause) {
		t.Errorf("other: %+v", got)
	}
	if got.Error() != "internal error: disk on fire" || known.Error() != "gone" {
		t.Errorf("Error() = %q, %q", got.Error(), known.Error())
	}
}
