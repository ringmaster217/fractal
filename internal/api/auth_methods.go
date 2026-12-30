package api

import (
	"net/http"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// registerAuth registers Setup (#2), SignIn (#3), Refresh (#4), SignOut (#5)
// and SignOutAll (#6).
func registerAuth(rt *Router, opts Options) {
	svc := opts.Auth
	client := func(r *http.Request, deviceName, deviceID string) auth.Client {
		return auth.Client{
			DeviceName: deviceName, DeviceID: deviceID,
			UserAgent: r.UserAgent(), IP: ClientIP(r),
		}
	}
	respond := func(r *http.Request, t *auth.Tokens, err error) (*fractalv1.SignInResponse, error) {
		if err != nil {
			return nil, err
		}
		user := userResource(t.User, t.ActiveSessions)
		if err := addAvatars(r.Context(), opts, user); err != nil {
			return nil, err
		}
		return &fractalv1.SignInResponse{
			TokenType:             "Bearer",
			AccessToken:           t.AccessToken,
			ExpiresIn:             durationpb.New(t.ExpiresIn),
			RefreshToken:          t.RefreshToken,
			RefreshTokenExpiresIn: durationpb.New(t.RefreshExpiresIn),
			SessionId:             t.SessionID,
			User:                  user,
		}, nil
	}

	rt.Handle("POST", "/v1/auth:setup", Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SetupRequest) (*fractalv1.SignInResponse, error) {
			t, err := svc.Setup(r.Context(), auth.SetupInput{
				Username: req.Username, Password: req.Password, DisplayName: req.DisplayName,
				Email: req.Email, ServerName: req.ServerName,
			}, client(r, req.DeviceName, req.DeviceId))
			return respond(r, t, err)
		}))

	rt.Handle("POST", "/v1/auth:signIn", Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SignInRequest) (*fractalv1.SignInResponse, error) {
			t, err := svc.SignIn(r.Context(), req.Username, req.Password, client(r, req.DeviceName, req.DeviceId))
			return respond(r, t, err)
		}))

	rt.Handle("POST", "/v1/auth:refresh", Unary(WholeBody,
		func(r *http.Request, req *fractalv1.RefreshRequest) (*fractalv1.SignInResponse, error) {
			t, err := svc.Refresh(r.Context(), req.RefreshToken, client(r, "", ""))
			return respond(r, t, err)
		}))

	authed := Authenticated(svc)
	rt.Handle("POST", "/v1/auth:signOut", authed(Unary(WholeBody,
		func(r *http.Request, _ *emptypb.Empty) (*emptypb.Empty, error) {
			p := auth.FromContext(r.Context())
			if p.SessionID == "" {
				return nil, apierr.FailedPrecondition("this credential has no session to sign out of")
			}
			return &emptypb.Empty{}, svc.SignOut(r.Context(), p.SessionID)
		})))

	rt.Handle("POST", "/v1/auth:signOutAll", authed(Unary(WholeBody,
		func(r *http.Request, _ *emptypb.Empty) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.SignOutAll(r.Context(), auth.FromContext(r.Context()).UserID)
		})))
}
