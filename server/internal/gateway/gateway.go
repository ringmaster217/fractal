// Package gateway serves the Fractal gRPC services as a REST/JSON API using
// grpc-gateway, running in-process (no loopback gRPC connection).
//
// Because handlers are registered with Register*HandlerServer, gRPC
// interceptors do NOT run. Cross-cutting concerns (auth, logging, request IDs)
// belong in HTTP middleware wrapped around the handler returned by New.
package gateway

import (
	"context"
	"fmt"
	"net/http"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/protobuf/encoding/protojson"

	fractalv1 "github.com/ringmaster217/fractal/server/gen/fractal/v1"
)

// Services holds the service implementations exposed over REST.
type Services struct {
	System fractalv1.SystemServiceServer
}

// MarshalOptions defines the public JSON encoding of the REST API. Changing
// these is a breaking change for every client.
//
//   - Field names are lowerCamelCase (protojson default, UseProtoNames=false).
//   - Unpopulated fields are emitted with their zero values so clients never
//     have to distinguish "missing" from "zero".
//   - int64/uint64 values are encoded as JSON strings (protojson behavior).
var MarshalOptions = protojson.MarshalOptions{
	UseProtoNames:   false,
	EmitUnpopulated: true,
}

// UnmarshalOptions defines how request bodies are decoded. Unknown fields are
// rejected so client typos surface as errors instead of being ignored.
var UnmarshalOptions = protojson.UnmarshalOptions{
	DiscardUnknown: false,
}

// New returns an http.Handler serving the REST API. Routes are defined by the
// google.api.http annotations in proto/ and all live under /api/.
func New(ctx context.Context, svc Services) (http.Handler, error) {
	mux := runtime.NewServeMux(
		runtime.WithMarshalerOption(runtime.MIMEWildcard, &runtime.JSONPb{
			MarshalOptions:   MarshalOptions,
			UnmarshalOptions: UnmarshalOptions,
		}),
	)
	if err := fractalv1.RegisterSystemServiceHandlerServer(ctx, mux, svc.System); err != nil {
		return nil, fmt.Errorf("register SystemService: %w", err)
	}
	return mux, nil
}
