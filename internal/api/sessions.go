package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// registerSessions registers ListSessions (#15), GetSession (#16) and
// DeleteSession (#17). Each is for the user themselves, or SERVER_MANAGE.
func registerSessions(rt *Router, opts Options) {
	svc := opts.Auth
	authed := Authenticated(svc)

	rt.Handle("GET", "/v1/users/{user}/sessions", authed(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListSessionsRequest) (*fractalv1.ListSessionsResponse, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListSessions(r.Context(), id, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListSessionsResponse{TotalSize: proto.Int32(int32(total))}
			for i := range rows {
				resp.Sessions = append(resp.Sessions, sessionResource(&rows[i], p))
			}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("GET", "/v1/users/{user}/sessions/{session}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetSessionRequest) (*fractalv1.Session, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			x, err := svc.GetSession(r.Context(), id, r.PathValue("session"))
			if err != nil {
				return nil, err
			}
			return sessionResource(x, p), nil
		})))

	rt.Handle("DELETE", "/v1/users/{user}/sessions/{session}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteSessionRequest) (*emptypb.Empty, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			// Signing out of the current session is allowed: it is a sign-out.
			return &emptypb.Empty{}, svc.DeleteSession(r.Context(), id, r.PathValue("session"))
		})))
}

// sessionResource converts a session; is_current is whether it is the caller's.
func sessionResource(x *auth.Session, caller *auth.Principal) *fractalv1.Session {
	return &fractalv1.Session{
		Id: x.ID, UserId: x.UserID, DeviceName: x.DeviceName, DeviceId: x.DeviceID,
		IpAddress: x.IPAddress, UserAgent: x.UserAgent,
		IsCurrent:      caller.SessionID != "" && x.ID == caller.SessionID,
		CreateTime:     timestamppb.New(x.CreateTime),
		LastActiveTime: timestamppb.New(x.LastActiveTime),
		ExpireTime:     timestamppb.New(x.ExpireTime),
	}
}
