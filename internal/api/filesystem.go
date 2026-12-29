package api

import (
	"net/http"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// registerFilesystem registers BrowseFilesystem (#44),
// CompleteFilesystemPath (#45), ValidateFilesystemPath (#46) and
// ListFilesystemRoots (#47).
func registerFilesystem(rt *Router, opts Options) {
	fsys := opts.Filesystem
	limiter := opts.FilesystemLimiter
	if limiter == nil {
		limiter = NewRateLimiter(filesystemBurst, filesystemPerSecond, nil)
	}
	require, limit := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE), RateLimit(limiter)
	get := func(pattern string, h HandlerFunc) { rt.Handle("GET", pattern, require(limit(h))) }

	get("/v1/filesystem:browse", Unary(NoBody,
		func(r *http.Request, req *fractalv1.BrowseFilesystemRequest) (*fractalv1.BrowseFilesystemResponse, error) {
			size, err := PageSize(req.PageSize)
			if err != nil {
				return nil, err
			}
			query := fsaccess.BrowseQuery{
				Path: req.Path, IncludeFiles: req.IncludeFiles, IncludeHidden: req.IncludeHidden, Size: size,
			}
			if req.PageToken != "" {
				query.After = &fsaccess.Cursor{}
				if err := DecodePageToken(r, req.PageToken, query.After); err != nil {
					return nil, err
				}
			}
			resp, next, err := fsys.Browse(r.Context(), query)
			if err != nil {
				return nil, err
			}
			if next != nil {
				resp.NextPageToken, err = EncodePageToken(r, next)
			}
			return resp, err
		}))

	get("/v1/filesystem:complete", Unary(NoBody,
		func(r *http.Request, req *fractalv1.CompleteFilesystemPathRequest) (*fractalv1.CompleteFilesystemPathResponse, error) {
			return fsys.Complete(r.Context(), req.Prefix, int(req.Limit))
		}))

	get("/v1/filesystem:validate", Unary(NoBody,
		func(r *http.Request, req *fractalv1.ValidateFilesystemPathRequest) (*fractalv1.ValidateFilesystemPathResponse, error) {
			return fsys.Validate(r.Context(), req.Path, req.Purpose)
		}))

	get("/v1/filesystem:listRoots", Unary(NoBody,
		func(r *http.Request, _ *emptypb.Empty) (*fractalv1.ListFilesystemRootsResponse, error) {
			return fsys.ListRoots(r.Context())
		}))
}
