package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// viewer is what the caller may see of the catalog.
func viewer(r *http.Request) catalog.Viewer {
	v := catalog.ViewerOf(auth.FromContext(r.Context()))
	// Of the reads of the catalog (spec section 2.9).
	q := r.URL.Query()
	v.NoUserState = q.Get("includeUserState") == "false" || q.Get("include_user_state") == "false"
	return v
}

// visibleLibrary is the {library} of the path, or NOT_FOUND if the caller may
// not see it.
func visibleLibrary(r *http.Request) (string, error) {
	id := r.PathValue("library")
	if !viewer(r).Sees(id) {
		return "", apierr.NotFound("library %q not found", id)
	}
	return id, nil
}

// registerLibraries registers CreateLibrary (#28), GetLibrary (#29),
// ListLibraries (#30), UpdateLibrary (#31), DeleteLibrary (#32) and
// ScanLibrary (#33).
func registerLibraries(rt *Router, opts Options) {
	svc := opts.Catalog
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)

	rt.Handle("POST", "/v1/libraries", manage(Unary("library",
		func(r *http.Request, req *fractalv1.CreateLibraryRequest) (*fractalv1.Library, error) {
			return svc.CreateLibrary(r.Context(), req.Id, req.Library, req.ValidateOnly)
		})))

	rt.Handle("GET", "/v1/libraries/{library}", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetLibraryRequest) (*fractalv1.Library, error) {
			return svc.GetLibrary(r.Context(), viewer(r), r.PathValue("library"))
		})))

	rt.Handle("GET", "/v1/libraries", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListLibrariesRequest) (*fractalv1.ListLibrariesResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			cond, err := catalog.LibraryListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			order, err := catalog.LibraryListSchema.Order(req.OrderBy)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListLibraries(r.Context(), viewer(r), cond, order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListLibrariesResponse{Libraries: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/libraries/{library}", manage(Unary("library",
		func(r *http.Request, req *fractalv1.UpdateLibraryRequest) (*fractalv1.Library, error) {
			id, err := visibleLibrary(r)
			if err != nil {
				return nil, err
			}
			return svc.UpdateLibrary(r.Context(), id, req.Library, req.UpdateMask, req.ValidateOnly)
		})))

	rt.Handle("DELETE", "/v1/libraries/{library}", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteLibraryRequest) (*emptypb.Empty, error) {
			id, err := visibleLibrary(r)
			if err != nil {
				return nil, err
			}
			return &emptypb.Empty{}, svc.DeleteLibrary(r.Context(), id, req.Etag, req.ValidateOnly)
		})))

	rt.Handle("POST", "/v1/libraries/{library}:scan", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.ScanLibraryRequest) (*fractalv1.Operation, error) {
			id, err := visibleLibrary(r)
			if err != nil {
				return nil, err
			}
			return svc.ScanLibrary(r.Context(), auth.FromContext(r.Context()).UserID, id)
		})))
}
