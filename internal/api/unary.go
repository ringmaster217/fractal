package api

import (
	"errors"
	"io"
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
)

// HandlerFunc is a handler that leaves writing errors to the router.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// Body says which part of the request message the JSON body fills: NoBody,
// WholeBody, or the proto name of one of its message fields.
type Body string

const (
	NoBody    Body = ""
	WholeBody Body = "*"
)

// UnaryOption changes how Unary treats a method.
type UnaryOption func(*unaryOptions)

type unaryOptions struct{ keepOutputOnly bool }

// KeepOutputOnly is for worker-plane methods, whose callers report values that
// users may not write.
func KeepOutputOnly() UnaryOption { return func(o *unaryOptions) { o.keepOutputOnly = true } }

// Unary adapts a method taking and returning one message. It decodes the JSON
// body into the part of the request that body names, then binds the query
// string (so updateMask arrives in the request's update_mask and validateOnly
// in validate_only), calls fn and writes its result, applying "fields".
//
// Choose the body by method: NoBody for GET and DELETE, the resource's field
// name for Create and Update, WholeBody for custom POSTs. A method without
// parameters takes *emptypb.Empty, so that its query is still checked. A
// request with no validate_only field rejects ?validateOnly, so a dry run can
// never be carried out for real; one with it must do all its validation and
// then return before persisting anything.
//
// Both type parameters must be generated messages. fn must set the path values
// into the request itself, overwriting what the client put there.
func Unary[Req, Resp proto.Message](body Body, fn func(*http.Request, Req) (Resp, error), options ...UnaryOption) HandlerFunc {
	var opts unaryOptions
	for _, o := range options {
		o(&opts)
	}
	// Generated messages describe themselves even through a nil pointer.
	var zeroReq Req
	var zeroResp Resp
	reqType := zeroReq.ProtoReflect().Type()
	respDesc := zeroResp.ProtoReflect().Descriptor()
	target := func(req Req) proto.Message { return req }
	if body != NoBody && body != WholeBody {
		fd := reqType.Descriptor().Fields().ByName(protoreflect.Name(body))
		if fd == nil || fd.Message() == nil || fd.IsList() || fd.IsMap() {
			panic("api: no message field " + string(body) + " in " + string(reqType.Descriptor().FullName()))
		}
		// Mutable, so that the handler never sees a nil resource.
		target = func(req Req) proto.Message { return req.ProtoReflect().Mutable(fd).Message().Interface() }
	}
	return func(w http.ResponseWriter, r *http.Request) error {
		// Before fn, so that a bad mask cannot fail a change already made.
		sel, err := codec.ParseFields(respDesc, r.URL.Query().Get("fields"))
		if err != nil {
			return err
		}
		req := reqType.New().Interface().(Req)
		if body != NoBody {
			if err := decodeBody(r, target(req), opts.keepOutputOnly); err != nil {
				return err
			}
		}
		// After the body: decoding resets the message.
		if err := BindQuery(r, req); err != nil {
			return err
		}
		resp, err := fn(r, req)
		if err != nil {
			return err
		}
		return write(w, http.StatusOK, resp, sel)
	}
}

// DecodeBody reads the JSON body into msg and clears what clients may not
// write. An empty body leaves msg as it is.
func DecodeBody(r *http.Request, msg proto.Message) error { return decodeBody(r, msg, false) }

func decodeBody(r *http.Request, msg proto.Message, keepOutputOnly bool) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err // apierr.From makes it a 413
		}
		// The client's connection or framing failed, not the server.
		e := apierr.InvalidArgument("could not read the request body")
		e.Cause = err
		return e
	}
	if len(data) == 0 {
		return nil
	}
	if err := codec.Unmarshal(data, msg); err != nil {
		return err
	}
	if !keepOutputOnly {
		codec.ClearOutputOnly(msg)
	}
	return nil
}

// WriteJSON writes msg as the response.
func WriteJSON(w http.ResponseWriter, status int, msg proto.Message) error {
	return write(w, status, msg, nil)
}

func write(w http.ResponseWriter, status int, msg proto.Message, sel *codec.Selection) error {
	out, err := codec.Marshal(msg, sel)
	if err != nil {
		return err
	}
	writeBody(w, status, out)
	return nil
}

// writeBody sends a JSON body that must not be cached.
func writeBody(w http.ResponseWriter, status int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	// A failed write means the client has gone; there is nothing to report.
	_, _ = w.Write(body)
}
