// Package api implements the Fractal gRPC services defined in proto/fractal/v1.
// Services are exposed to clients over REST through grpc-gateway (see
// internal/gateway); no gRPC listener is started by default.
package api

import (
	"context"

	fractalv1 "github.com/ringmaster217/fractal/server/gen/fractal/v1"
)

// BuildInfo describes the running binary.
type BuildInfo struct {
	Version string
	Commit  string
}

// SystemService implements fractalv1.SystemServiceServer.
type SystemService struct {
	fractalv1.UnimplementedSystemServiceServer
	build BuildInfo
}

// NewSystemService returns a SystemService reporting the given build info.
func NewSystemService(build BuildInfo) *SystemService {
	return &SystemService{build: build}
}

// GetSystemInfo returns version and build information about the server.
func (s *SystemService) GetSystemInfo(context.Context, *fractalv1.GetSystemInfoRequest) (*fractalv1.SystemInfo, error) {
	return &fractalv1.SystemInfo{
		Version: s.build.Version,
		Commit:  s.build.Commit,
	}, nil
}
