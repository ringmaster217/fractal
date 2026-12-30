package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// targetUser resolves the {user} path value: "me" is the caller. It is the only
// way a handler may read that value.
func targetUser(r *http.Request) (p *auth.Principal, id string) {
	p = auth.FromContext(r.Context())
	if id = r.PathValue("user"); id == "me" {
		id = p.UserID
	}
	return p, id
}

// selfOrManage is PERMISSION_DENIED unless id is the caller or the caller holds
// SERVER_MANAGE. Call it before looking id up, so that a caller who may not see
// a user learns nothing about whether it exists.
func selfOrManage(p *auth.Principal, id string) error {
	if id != p.UserID && !p.Has(fractalv1.Permission_SERVER_MANAGE) {
		return apierr.PermissionDenied("missing permission %s", fractalv1.Permission_SERVER_MANAGE)
	}
	return nil
}

// selfServiceFields are the only fields of a user that someone without
// SERVER_MANAGE may change, on their own account.
var selfServiceFields = []string{"display_name", "email", "preferences"}

// registerUsers registers CreateUser (#7), GetUser (#8) with GetCurrentUser
// (#9), ListUsers (#10), UpdateUser (#11), DeleteUser (#12) and ChangePassword
// (#13), and SetUserAvatar (#14) where images are stored.
func registerUsers(rt *Router, opts Options) {
	svc := opts.Auth
	replay := opts.Replay
	if replay == nil {
		replay = NewReplayCache(12*time.Hour, 10000)
	}
	authed := Authenticated(svc)
	manage := Require(svc, fractalv1.Permission_SERVER_MANAGE)

	// resource reads a user and counts their sessions.
	resource := func(ctx context.Context, id string) (*fractalv1.User, error) {
		u, err := svc.GetUser(ctx, opts.DB.Reader(), id)
		if err != nil {
			return nil, err
		}
		active, err := svc.ActiveSessionCount(ctx, opts.DB.Reader(), id)
		if err != nil {
			return nil, err
		}
		out := userResource(u, active)
		return out, addAvatars(ctx, opts, out)
	}

	rt.Handle("POST", "/v1/users", manage(Unary("user",
		func(r *http.Request, req *fractalv1.CreateUserRequest) (*fractalv1.User, error) {
			p := auth.FromContext(r.Context())
			return Replay(r.Context(), replay, p.UserID, req, func() (*fractalv1.User, error) {
				u := userFromResource(req.User)
				u, err := svc.CreateUser(r.Context(), u, req.User.Password)
				if err != nil {
					return nil, err
				}
				return userResource(u, 0), nil
			})
		})))

	// "me" is a value of {user}, so this serves GetCurrentUser too.
	rt.Handle("GET", "/v1/users/{user}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetUserRequest) (*fractalv1.User, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			return resource(r.Context(), id)
		})))

	rt.Handle("GET", "/v1/users", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListUsersRequest) (*fractalv1.ListUsersResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			cond, err := auth.UserListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			order, err := auth.UserListSchema.Order(req.OrderBy)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListUsers(r.Context(), cond, order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListUsersResponse{TotalSize: proto.Int32(int32(total))}
			for _, row := range rows {
				resp.Users = append(resp.Users, userResource(row.User, row.ActiveSessions))
			}
			if err := addAvatars(r.Context(), opts, resp.Users...); err != nil {
				return nil, err
			}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/users/{user}", authed(Unary("user",
		func(r *http.Request, req *fractalv1.UpdateUserRequest) (*fractalv1.User, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			canManage := p.Has(fractalv1.Permission_SERVER_MANAGE)
			u, active, err := svc.UpdateUser(r.Context(), id, func(cur *auth.User) (*auth.User, error) {
				dst := userResource(cur, 0)
				if err := CheckETag(dst.Etag, req.User.Etag); err != nil {
					return nil, err
				}
				applied, err := codec.ApplyUpdate(dst, req.User, req.UpdateMask)
				if err != nil {
					return nil, err
				}
				// The paths that were applied, never the mask, which may name a
				// field in either spelling or one that is ignored.
				for _, path := range applied {
					field, _, _ := strings.Cut(path, ".")
					switch {
					case field == "password":
						return nil, apierr.InvalidField("updateMask", "the password is changed with :changePassword")
					case !canManage && !slices.Contains(selfServiceFields, field):
						return nil, apierr.PermissionDenied("only displayName, email and preferences can be changed without %s", fractalv1.Permission_SERVER_MANAGE)
					}
				}
				return userFromResource(dst), nil
			})
			if err != nil {
				return nil, err
			}
			out := userResource(u, active)
			return out, addAvatars(r.Context(), opts, out)
		})))

	rt.Handle("DELETE", "/v1/users/{user}", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteUserRequest) (*emptypb.Empty, error) {
			_, id := targetUser(r)
			err := svc.DeleteUser(r.Context(), id, func(cur *auth.User) error {
				return CheckETag(userETag(cur), req.Etag)
			})
			return &emptypb.Empty{}, err
		})))

	rt.Handle("POST", "/v1/users/{user}:changePassword", authed(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.ChangePasswordRequest) (*fractalv1.User, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			in := auth.ChangePasswordInput{
				UserID: id, CurrentPassword: req.CurrentPassword, NewPassword: req.NewPassword,
				Self: id == p.UserID, IP: ClientIP(r),
			}
			if in.Self {
				// With an API key this is empty, and every session is revoked.
				in.KeepSessionID = p.SessionID
			}
			if _, err := svc.ChangePassword(r.Context(), in); err != nil {
				return nil, err
			}
			return resource(r.Context(), id)
		})))

	if opts.Images == nil {
		return
	}
	rt.Handle("POST", "/v1/users/{user}:setAvatar", authed(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SetUserAvatarRequest) (*fractalv1.User, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			if _, err := svc.GetUser(r.Context(), opts.DB.Reader(), id); err != nil {
				return nil, err
			}
			var bad *images.ErrBadImage
			err := opts.Images.SetAvatar(r.Context(), id, req.Content)
			if errors.As(err, &bad) {
				return nil, apierr.InvalidField("content", "%s", bad)
			}
			if err != nil {
				return nil, err
			}
			return resource(r.Context(), id)
		})), MaxBody(uploadBody))
}

// addAvatars gives each user their avatar.
func addAvatars(ctx context.Context, opts Options, users ...*fractalv1.User) error {
	if opts.Images == nil {
		return nil
	}
	ids := make([]string, len(users))
	for i, u := range users {
		ids[i] = u.Id
	}
	avatars, err := opts.Images.Avatars(ctx, ids)
	if err != nil {
		return err
	}
	for _, u := range users {
		u.Avatar = avatars[u.Id]
	}
	return nil
}

// pageRequest reads the paging parameters of a list request.
func pageRequest(r *http.Request, pageSize int32, pageToken string) (size int, after filter.Cursor, err error) {
	if size, err = PageSize(pageSize); err != nil {
		return 0, after, err
	}
	err = DecodePageToken(r, pageToken, &after)
	return size, after, err
}

// nextPageToken is the nextPageToken of a response: empty on the last page.
func nextPageToken(r *http.Request, next *filter.Cursor) (string, error) {
	if next == nil {
		return "", nil
	}
	return EncodePageToken(r, next)
}

// userETag is the etag of a user, made of stored state.
func userETag(u *auth.User) string {
	return NewETag(u.ID, strconv.FormatInt(u.UpdateTime.UnixMicro(), 10))
}

// userFromResource copies the writable fields of a user message: those that
// create and update may set, and nothing else.
func userFromResource(m *fractalv1.User) *auth.User {
	return &auth.User{
		Username: m.Username, DisplayName: m.DisplayName, Email: m.Email, Role: m.Role,
		PermissionOverrides: m.PermissionOverrides, LibraryIDs: m.LibraryIds, Enabled: m.Enabled,
		Preferences: proto.CloneOf(m.Preferences), MaxConcurrentStreams: m.MaxConcurrentStreams,
	}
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
		Etag:                 userETag(u),
	}
	if !u.LastSignInTime.IsZero() {
		out.LastSignInTime = timestamppb.New(u.LastSignInTime)
	}
	return out
}
