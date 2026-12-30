package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/markers"
)

// registerMarkers registers the Marker methods (#118-#122, #139-#143).
func registerMarkers(rt *Router, opts Options) {
	svc := opts.Markers
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)
	for _, kind := range []struct {
		prefix, value string
		movie         bool
	}{{"/v1/movies/{movie}", "movie", true}, {"/v1/episodes/{episode}", "episode", false}} {
		item := func(r *http.Request) markers.Item {
			return markers.Item{ID: r.PathValue(kind.value), Movie: kind.movie}
		}
		all := kind.prefix + "/markers"
		one := all + "/{marker}"

		rt.Handle("POST", all, edit(Unary("marker",
			func(r *http.Request, req *fractalv1.CreateMarkerRequest) (*fractalv1.Marker, error) {
				return svc.Create(r.Context(), viewer(r), item(r), req.Marker)
			})))

		rt.Handle("GET", one, read(Unary(NoBody,
			func(r *http.Request, _ *fractalv1.GetMarkerRequest) (*fractalv1.Marker, error) {
				return svc.Get(r.Context(), viewer(r), item(r), r.PathValue("marker"))
			})))

		rt.Handle("GET", all, read(Unary(NoBody,
			func(r *http.Request, req *fractalv1.ListMarkersRequest) (*fractalv1.ListMarkersResponse, error) {
				// The page token is for this item's list alone.
				req.ItemId = item(r).ID
				size, after, err := pageRequest(r, req.PageSize, req.PageToken)
				if err != nil {
					return nil, err
				}
				rows, next, total, err := svc.List(r.Context(), viewer(r), item(r), after, size)
				if err != nil {
					return nil, err
				}
				resp := &fractalv1.ListMarkersResponse{Markers: rows, TotalSize: proto.Int32(int32(total))}
				resp.NextPageToken, err = nextPageToken(r, next)
				return resp, err
			})))

		rt.Handle("PATCH", one, edit(Unary("marker",
			func(r *http.Request, req *fractalv1.UpdateMarkerRequest) (*fractalv1.Marker, error) {
				return svc.Update(r.Context(), viewer(r), item(r), r.PathValue("marker"), req.Marker, req.UpdateMask)
			})))

		rt.Handle("DELETE", one, edit(Unary(NoBody,
			func(r *http.Request, req *fractalv1.DeleteMarkerRequest) (*emptypb.Empty, error) {
				return &emptypb.Empty{}, svc.Delete(r.Context(), viewer(r), item(r), r.PathValue("marker"), req.Etag)
			})))
	}
}
