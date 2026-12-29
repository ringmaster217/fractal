package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/codec"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transcode"
)

// registerTranscodeProfiles registers CreateTranscodeProfile (#39),
// GetTranscodeProfile (#40), ListTranscodeProfiles (#41),
// UpdateTranscodeProfile (#42) and DeleteTranscodeProfile (#43).
func registerTranscodeProfiles(rt *Router, opts Options) {
	svc := opts.Profiles
	read := Require(opts.Auth, fractalv1.Permission_TRANSCODE_MANAGE)
	write := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)

	rt.Handle("POST", "/v1/transcodeProfiles", write(Unary("transcode_profile",
		func(r *http.Request, req *fractalv1.CreateTranscodeProfileRequest) (*fractalv1.TranscodeProfile, error) {
			return svc.Create(r.Context(), req.Id, req.TranscodeProfile, req.ValidateOnly)
		})))

	rt.Handle("GET", "/v1/transcodeProfiles/{transcodeProfile}", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetTranscodeProfileRequest) (*fractalv1.TranscodeProfile, error) {
			return svc.Get(r.Context(), r.PathValue("transcodeProfile"))
		})))

	rt.Handle("GET", "/v1/transcodeProfiles", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListTranscodeProfilesRequest) (*fractalv1.ListTranscodeProfilesResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			cond, err := transcode.ProfileListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			order, err := transcode.ProfileListSchema.Order(req.OrderBy)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.List(r.Context(), cond, order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListTranscodeProfilesResponse{TranscodeProfiles: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/transcodeProfiles/{transcodeProfile}", write(Unary("transcode_profile",
		func(r *http.Request, req *fractalv1.UpdateTranscodeProfileRequest) (*fractalv1.TranscodeProfile, error) {
			return svc.Update(r.Context(), r.PathValue("transcodeProfile"),
				func(cur *fractalv1.TranscodeProfile) error {
					if err := CheckETag(cur.Etag, req.TranscodeProfile.Etag); err != nil {
						return err
					}
					_, err := codec.ApplyUpdate(cur, req.TranscodeProfile, req.UpdateMask)
					return err
				}, req.ValidateOnly)
		})))

	rt.Handle("DELETE", "/v1/transcodeProfiles/{transcodeProfile}", write(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteTranscodeProfileRequest) (*emptypb.Empty, error) {
			err := svc.Delete(r.Context(), r.PathValue("transcodeProfile"), req.Etag, req.ValidateOnly)
			return &emptypb.Empty{}, err
		})))
}
