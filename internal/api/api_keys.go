package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// registerAPIKeys registers CreateApiKey (#18), ListApiKeys (#19), GetApiKey
// (#20) and DeleteApiKey (#21). Keys are created only for oneself; the rest is
// for the user themselves, or SERVER_MANAGE.
func registerAPIKeys(rt *Router, opts Options) {
	svc := opts.Auth
	authed := Authenticated(svc)

	rt.Handle("POST", "/v1/users/{user}/apiKeys", authed(Unary("api_key",
		func(r *http.Request, req *fractalv1.CreateApiKeyRequest) (*fractalv1.ApiKey, error) {
			// Not selfOrManage: a key acts as its owner, so nobody else makes one.
			p, id := targetUser(r)
			in := auth.CreateAPIKeyInput{
				UserID: id, DisplayName: req.ApiKey.DisplayName, Permissions: req.ApiKey.Permissions, Caller: p,
			}
			if t := req.ApiKey.ExpireTime; t != nil {
				in.ExpireTime = t.AsTime()
			}
			key, secret, err := svc.CreateAPIKey(r.Context(), in)
			if err != nil {
				return nil, err
			}
			out := apiKeyResource(key)
			out.Secret = secret // this once
			return out, nil
		})))

	rt.Handle("GET", "/v1/users/{user}/apiKeys", authed(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListApiKeysRequest) (*fractalv1.ListApiKeysResponse, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListAPIKeys(r.Context(), id, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListApiKeysResponse{TotalSize: proto.Int32(int32(total))}
			for i := range rows {
				resp.ApiKeys = append(resp.ApiKeys, apiKeyResource(&rows[i]))
			}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("GET", "/v1/users/{user}/apiKeys/{apiKey}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetApiKeyRequest) (*fractalv1.ApiKey, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			key, err := svc.GetAPIKey(r.Context(), id, r.PathValue("apiKey"))
			if err != nil {
				return nil, err
			}
			return apiKeyResource(key), nil
		})))

	rt.Handle("DELETE", "/v1/users/{user}/apiKeys/{apiKey}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteApiKeyRequest) (*emptypb.Empty, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			return &emptypb.Empty{}, svc.DeleteAPIKey(r.Context(), id, r.PathValue("apiKey"))
		})))
}

// apiKeyResource converts a key. It never sets the secret: only CreateApiKey
// does, once.
func apiKeyResource(k *auth.APIKey) *fractalv1.ApiKey {
	out := &fractalv1.ApiKey{
		Id: k.ID, UserId: k.UserID, DisplayName: k.DisplayName, Permissions: k.Permissions,
		Prefix: k.Prefix, CreateTime: timestamppb.New(k.CreateTime),
	}
	if !k.ExpireTime.IsZero() {
		out.ExpireTime = timestamppb.New(k.ExpireTime)
	}
	if !k.LastUsedTime.IsZero() {
		out.LastUsedTime = timestamppb.New(k.LastUsedTime)
	}
	return out
}
