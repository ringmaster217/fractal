// Package server composes the HTTP surface of Fractal on a single listener:
//
//	/api/...    REST API (grpc-gateway)
//	/media/...  pre-transcoded manifests and segments
//	/           embedded web UI
package server

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/ringmaster217/fractal/server/internal/api"
	"github.com/ringmaster217/fractal/server/internal/gateway"
	"github.com/ringmaster217/fractal/server/internal/media"
	"github.com/ringmaster217/fractal/server/internal/webui"
)

// Config configures the HTTP handler.
type Config struct {
	MediaDir string
	Build    api.BuildInfo
	// DB is the application database for future services. It may be nil;
	// no existing route uses it.
	DB *sql.DB
}

// New returns the root http.Handler.
func New(ctx context.Context, cfg Config) (http.Handler, error) {
	restAPI, err := gateway.New(ctx, gateway.Services{
		System: api.NewSystemService(cfg.Build),
	})
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.Handle("/api/", restAPI)
	mux.Handle("/media/", http.StripPrefix("/media/", media.Handler(cfg.MediaDir)))
	mux.Handle("/", webui.Handler())
	return mux, nil
}
