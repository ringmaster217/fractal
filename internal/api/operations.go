package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
)

// registerOperations registers GetOperation (#207), ListOperations (#208),
// CancelOperation (#209) and DeleteOperation (#210). Any signed-in user may call
// them: a caller reaches the operations they started, and SERVER_MANAGE all of
// them. Another's operation is NOT_FOUND, so that its ID reveals nothing.
func registerOperations(rt *Router, opts Options) {
	ops := opts.Operations
	authed := Authenticated(opts.Auth)

	rt.Handle("GET", "/v1/operations/{operation}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetOperationRequest) (*fractalv1.Operation, error) {
			return ops.Get(r.Context(), operationScope(r), r.PathValue("operation"))
		})))

	rt.Handle("GET", "/v1/operations", authed(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListOperationsRequest) (*fractalv1.ListOperationsResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := ops.List(r.Context(), operationScope(r), req.Filter, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListOperationsResponse{Operations: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("POST", "/v1/operations/{operation}:cancel", authed(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.CancelOperationRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, ops.Cancel(r.Context(), operationScope(r), r.PathValue("operation"))
		})))

	rt.Handle("DELETE", "/v1/operations/{operation}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteOperationRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, ops.Delete(r.Context(), operationScope(r), r.PathValue("operation"))
		})))
}

// operationScope is which operations the caller may reach.
func operationScope(r *http.Request) operation.Scope {
	p := auth.FromContext(r.Context())
	return operation.Scope{UserID: p.UserID, All: p.Has(fractalv1.Permission_SERVER_MANAGE)}
}
