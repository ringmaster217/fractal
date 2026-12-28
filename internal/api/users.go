package api

import (
	"net/http"
	"strconv"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// registerUsers registers the user methods: GetCurrentUser (#9).
func registerUsers(rt *Router, opts Options) {
	authed := Authenticated(opts.Auth)
	// A literal beats /v1/users/{user}, which another task adds.
	rt.Handle("GET", "/v1/users/me", authed(Unary(NoBody,
		func(r *http.Request, _ *emptypb.Empty) (*fractalv1.User, error) {
			ctx := r.Context()
			u, err := opts.Auth.GetUser(ctx, opts.DB.Reader(), auth.FromContext(ctx).UserID)
			if err != nil {
				return nil, err
			}
			active, err := opts.Auth.ActiveSessionCount(ctx, opts.DB.Reader(), u.ID)
			if err != nil {
				return nil, err
			}
			return userResource(u, active), nil
		})))
}

// userResource converts a user to the API message. It never sets the password.
func userResource(u *auth.User, activeSessions int) *fractalv1.User {
	out := &fractalv1.User{
		Id:                   u.ID,
		Username:             u.Username,
		DisplayName:          u.DisplayName,
		Email:                u.Email,
		Role:                 u.Role,
		Permissions:          auth.Resolve(u.Role, u.PermissionOverrides),
		PermissionOverrides:  u.PermissionOverrides,
		LibraryIds:           u.LibraryIDs,
		Enabled:              u.Enabled,
		Preferences:          proto.CloneOf(u.Preferences),
		PasswordUpdateTime:   timestamppb.New(u.PasswordUpdateTime),
		ActiveSessionCount:   int32(activeSessions),
		MaxConcurrentStreams: u.MaxConcurrentStreams,
		CreateTime:           timestamppb.New(u.CreateTime),
		UpdateTime:           timestamppb.New(u.UpdateTime),
		Etag:                 NewETag(u.ID, strconv.FormatInt(u.UpdateTime.UnixMicro(), 10)),
	}
	if !u.LastSignInTime.IsZero() {
		out.LastSignInTime = timestamppb.New(u.LastSignInTime)
	}
	return out
}
