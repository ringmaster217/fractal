package api

import (
	"net/http"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// registerServerInfo registers GetServerInfo (#1).
func registerServerInfo(rt *Router, opts Options) {
	rt.Handle("GET", "/v1/serverInfo", Unary(NoBody,
		func(r *http.Request, _ *emptypb.Empty) (*fractalv1.ServerInfo, error) {
			ctx := r.Context()
			required, err := opts.Auth.SetupRequired(ctx)
			if err != nil {
				return nil, err
			}
			allowKeys, err := opts.Auth.AllowAPIKeys(ctx)
			if err != nil {
				return nil, err
			}
			name, _, err := store.GetMeta(ctx, opts.DB.Reader(), store.MetaServerName)
			if err != nil {
				return nil, apierr.Internal(err)
			}
			id, _, err := store.GetMeta(ctx, opts.DB.Reader(), store.MetaServerID)
			if err != nil {
				return nil, apierr.Internal(err)
			}
			methods := []fractalv1.AuthMethod{fractalv1.AuthMethod_PASSWORD}
			if allowKeys {
				methods = append(methods, fractalv1.AuthMethod_API_KEY)
			}
			return &fractalv1.ServerInfo{
				ServerName:           name,
				Version:              opts.Version,
				ApiVersion:           "v1",
				SetupRequired:        required,
				SupportedAuthMethods: methods,
				ServerId:             id,
			}, nil
		}))
}
