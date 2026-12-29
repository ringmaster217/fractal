package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/storage"
)

// registerStorageLocations registers CreateStorageLocation (#34),
// GetStorageLocation (#35), ListStorageLocations (#36),
// UpdateStorageLocation (#37) and DeleteStorageLocation (#38).
func registerStorageLocations(rt *Router, opts Options) {
	svc := opts.Storage
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)

	rt.Handle("POST", "/v1/storageLocations", manage(Unary("storage_location",
		func(r *http.Request, req *fractalv1.CreateStorageLocationRequest) (*fractalv1.StorageLocation, error) {
			return svc.Create(r.Context(), req.Id, req.StorageLocation, req.ValidateOnly)
		})))

	rt.Handle("GET", "/v1/storageLocations/{storageLocation}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetStorageLocationRequest) (*fractalv1.StorageLocation, error) {
			return svc.Get(r.Context(), r.PathValue("storageLocation"))
		})))

	rt.Handle("GET", "/v1/storageLocations", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListStorageLocationsRequest) (*fractalv1.ListStorageLocationsResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			cond, err := storage.ListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			order, err := storage.ListSchema.Order(req.OrderBy)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.List(r.Context(), cond, order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListStorageLocationsResponse{StorageLocations: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/storageLocations/{storageLocation}", manage(Unary("storage_location",
		func(r *http.Request, req *fractalv1.UpdateStorageLocationRequest) (*fractalv1.StorageLocation, error) {
			return svc.Update(r.Context(), r.PathValue("storageLocation"), req.StorageLocation, req.UpdateMask, req.ValidateOnly)
		})))

	rt.Handle("DELETE", "/v1/storageLocations/{storageLocation}", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteStorageLocationRequest) (*emptypb.Empty, error) {
			err := svc.Delete(r.Context(), r.PathValue("storageLocation"), req.Etag, req.ValidateOnly)
			return &emptypb.Empty{}, err
		})))
}
