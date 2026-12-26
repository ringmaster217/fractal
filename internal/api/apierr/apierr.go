// Package apierr is the API's error type (spec section 2.16). Handlers and the
// packages they call return *Error; the router writes it out.
package apierr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
)

// Error is a failed request.
type Error struct {
	Code    code.Code
	Message string          // sent to the client
	Details []proto.Message // google.rpc.* details, sent to the client
	HTTP    int             // 0 = derived from Code
	Cause   error           // logged, never sent
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return e.Message + ": " + e.Cause.Error()
	}
	return e.Message
}

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.Cause }

// statuses maps the codes that are not a 500.
var statuses = map[code.Code]int{
	code.Code_INVALID_ARGUMENT:    http.StatusBadRequest,
	code.Code_FAILED_PRECONDITION: http.StatusBadRequest,
	code.Code_OUT_OF_RANGE:        http.StatusBadRequest,
	code.Code_UNAUTHENTICATED:     http.StatusUnauthorized,
	code.Code_PERMISSION_DENIED:   http.StatusForbidden,
	code.Code_NOT_FOUND:           http.StatusNotFound,
	code.Code_ALREADY_EXISTS:      http.StatusConflict,
	code.Code_ABORTED:             http.StatusConflict,
	code.Code_RESOURCE_EXHAUSTED:  http.StatusTooManyRequests,
	code.Code_CANCELLED:           499, // client closed request
	code.Code_UNIMPLEMENTED:       http.StatusNotImplemented,
	code.Code_UNAVAILABLE:         http.StatusServiceUnavailable,
	code.Code_DEADLINE_EXCEEDED:   http.StatusGatewayTimeout,
}

// HTTPStatus is the status the error is sent with.
func (e *Error) HTTPStatus() int {
	if e.HTTP != 0 {
		return e.HTTP
	}
	if s, ok := statuses[e.Code]; ok {
		return s
	}
	return http.StatusInternalServerError
}

// WithDetails returns a copy of e with the details added.
func (e *Error) WithDetails(d ...proto.Message) *Error {
	c := *e
	c.Details = append(append([]proto.Message(nil), e.Details...), d...)
	return &c
}

// valid makes s safe to put in a protobuf string: messages often quote input.
func valid(s string) string { return strings.ToValidUTF8(s, string(utf8.RuneError)) }

// New returns an error with the given code.
func New(c code.Code, format string, args ...any) *Error {
	return &Error{Code: c, Message: valid(fmt.Sprintf(format, args...))}
}

// InvalidArgument is INVALID_ARGUMENT.
func InvalidArgument(format string, args ...any) *Error {
	return New(code.Code_INVALID_ARGUMENT, format, args...)
}

// InvalidField is INVALID_ARGUMENT naming the offending field or parameter.
func InvalidField(field, format string, args ...any) *Error {
	field, description := valid(field), valid(fmt.Sprintf(format, args...))
	return &Error{
		Code:    code.Code_INVALID_ARGUMENT,
		Message: field + ": " + description,
		Details: []proto.Message{&errdetails.BadRequest{FieldViolations: []*errdetails.BadRequest_FieldViolation{
			{Field: field, Description: description},
		}}},
	}
}

// Unauthenticated is UNAUTHENTICATED.
func Unauthenticated(format string, args ...any) *Error {
	return New(code.Code_UNAUTHENTICATED, format, args...)
}

// PermissionDenied is PERMISSION_DENIED.
func PermissionDenied(format string, args ...any) *Error {
	return New(code.Code_PERMISSION_DENIED, format, args...)
}

// NotFound is NOT_FOUND.
func NotFound(format string, args ...any) *Error {
	return New(code.Code_NOT_FOUND, format, args...)
}

// AlreadyExists is ALREADY_EXISTS.
func AlreadyExists(format string, args ...any) *Error {
	return New(code.Code_ALREADY_EXISTS, format, args...)
}

// Aborted is ABORTED.
func Aborted(format string, args ...any) *Error {
	return New(code.Code_ABORTED, format, args...)
}

// FailedPrecondition is FAILED_PRECONDITION, with a PreconditionFailure detail
// if there are violations.
func FailedPrecondition(message string, v ...*errdetails.PreconditionFailure_Violation) *Error {
	e := New(code.Code_FAILED_PRECONDITION, "%s", message)
	if len(v) > 0 {
		e.Details = []proto.Message{&errdetails.PreconditionFailure{Violations: v}}
	}
	return e
}

// ResourceExhausted is RESOURCE_EXHAUSTED, with a QuotaFailure detail if there
// are violations.
func ResourceExhausted(message string, v ...*errdetails.QuotaFailure_Violation) *Error {
	e := New(code.Code_RESOURCE_EXHAUSTED, "%s", message)
	if len(v) > 0 {
		e.Details = []proto.Message{&errdetails.QuotaFailure{Violations: v}}
	}
	return e
}

// Internal hides cause from the client and keeps it for the log.
func Internal(cause error) *Error {
	return &Error{Code: code.Code_INTERNAL, Message: "internal error", Cause: cause}
}

// Status is an error with an exact HTTP status, mainly for the delivery paths
// of spec section 10, where the status is all that is sent.
func Status(httpStatus int) *Error {
	c := code.Code_UNKNOWN
	switch httpStatus {
	// Statuses that several codes share.
	case http.StatusBadRequest:
		c = code.Code_INVALID_ARGUMENT
	case http.StatusConflict:
		c = code.Code_ABORTED
	case http.StatusInternalServerError:
		c = code.Code_INTERNAL
	default:
		if httpStatus >= 400 && httpStatus < 500 {
			c = code.Code_INVALID_ARGUMENT
		}
		for k, s := range statuses {
			if s == httpStatus {
				c = k
			}
		}
	}
	return &Error{Code: c, Message: http.StatusText(httpStatus), HTTP: httpStatus}
}

// From turns any error into an *Error. Errors it does not know are internal.
// err must not be nil.
func From(err error) *Error {
	var e *Error
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &e):
		return e
	case errors.As(err, &tooLarge):
		return &Error{
			Code:    code.Code_INVALID_ARGUMENT,
			Message: fmt.Sprintf("request body is larger than %d bytes", tooLarge.Limit),
			HTTP:    http.StatusRequestEntityTooLarge,
		}
	case errors.Is(err, context.Canceled):
		return &Error{Code: code.Code_CANCELLED, Message: "request cancelled", Cause: err}
	case errors.Is(err, context.DeadlineExceeded):
		return &Error{Code: code.Code_DEADLINE_EXCEEDED, Message: "deadline exceeded", Cause: err}
	}
	return Internal(err)
}
