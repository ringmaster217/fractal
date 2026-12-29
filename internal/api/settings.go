package api

import (
	"database/sql"
	"net/http"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/codec"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
)

// registerSettings registers GetSettings (#22) and UpdateSettings (#23).
func registerSettings(rt *Router, opts Options) {
	svc := opts.Settings
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)

	rt.Handle("GET", "/v1/settings", manage(Unary(NoBody,
		func(r *http.Request, _ *emptypb.Empty) (*fractalv1.Settings, error) {
			return svc.Get(r.Context())
		})))

	rt.Handle("PATCH", "/v1/settings", manage(Unary("settings",
		func(r *http.Request, req *fractalv1.UpdateSettingsRequest) (*fractalv1.Settings, error) {
			return svc.Update(r.Context(), settings.UpdateOptions{ValidateOnly: req.ValidateOnly},
				func(_ *sql.Tx, cur *fractalv1.Settings) error {
					if err := CheckETag(cur.Etag, req.GetSettings().GetEtag()); err != nil {
						return err
					}
					_, err := codec.ApplyUpdate(cur, req.GetSettings(), req.UpdateMask)
					return err
				})
		})))
}
