package api

import (
	"net/http"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Authenticated requires a user-plane credential: an access token or an API
// key. The handler reads the caller with auth.FromContext.
func Authenticated(a *auth.Service) Middleware { return RequirePlane(a, auth.PlaneUser) }

// Require is Authenticated that also requires every one of perms. A permission
// the caller lacks is PERMISSION_DENIED.
func Require(a *auth.Service, perms ...fractalv1.Permission) Middleware {
	return guard(a, auth.PlaneUser, perms)
}

// RequirePlane requires a credential of the given plane, for the worker and
// delivery endpoints. A valid credential of another plane is
// PERMISSION_DENIED, an invalid one UNAUTHENTICATED.
func RequirePlane(a *auth.Service, plane auth.Plane) Middleware { return guard(a, plane, nil) }

func guard(a *auth.Service, plane auth.Plane, perms []fractalv1.Permission) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			// A 401 is returned as it is: writeError adds WWW-Authenticate.
			p, err := a.Authenticate(r.Context(), r.Header.Get("Authorization"))
			if err != nil {
				return err
			}
			if p.Plane != plane {
				return apierr.PermissionDenied("this credential cannot be used here")
			}
			for _, perm := range perms {
				if !p.Has(perm) {
					return apierr.PermissionDenied("missing permission %s", perm)
				}
			}
			return next(w, r.WithContext(auth.NewContext(r.Context(), p)))
		}
	}
}
