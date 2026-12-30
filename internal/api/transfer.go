package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transfer"
)

// registerTransfer registers CreateExport (#51), GetExport (#52), ListExports
// (#53), DeleteExport (#54), ExportUserData (#55), CreateImport (#56),
// GetImport (#57), ListImports (#58) and GetExportContent (#200). All need
// SERVER_MANAGE, but a user may make an export of their own data and read it.
func registerTransfer(rt *Router, opts Options) {
	svc := opts.Transfer
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)
	authed := Authenticated(opts.Auth)
	userID := func(r *http.Request) string { return auth.FromContext(r.Context()).UserID }
	all := func(r *http.Request) bool {
		return auth.FromContext(r.Context()).Has(fractalv1.Permission_SERVER_MANAGE)
	}

	rt.Handle("POST", "/v1/exports", manage(Unary("export",
		func(r *http.Request, req *fractalv1.CreateExportRequest) (*fractalv1.Operation, error) {
			return svc.CreateExport(r.Context(), userID(r), req.Export, req.ValidateOnly)
		})))

	rt.Handle("GET", "/v1/exports/{export}", authed(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetExportRequest) (*fractalv1.Export, error) {
			return svc.GetExport(r.Context(), userID(r), r.PathValue("export"), all(r))
		})))

	rt.Handle("GET", "/v1/exports", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListExportsRequest) (*fractalv1.ListExportsResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			cond, err := transfer.ExportListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			order, err := transfer.ExportListSchema.Order(req.OrderBy)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListExports(r.Context(), cond, order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListExportsResponse{Exports: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("DELETE", "/v1/exports/{export}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteExportRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.DeleteExport(r.Context(), r.PathValue("export"))
		})))

	rt.Handle("GET", "/v1/exports/{export}/content", authed(func(w http.ResponseWriter, r *http.Request) error {
		id := r.PathValue("export")
		path, err := svc.ExportContent(r.Context(), userID(r), id, all(r))
		if err != nil {
			return err
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+id+`.tar.zst"`)
		return serveFile(w, r, opts.Filesystem, path, "application/zstd")
	}), Bare())

	rt.Handle("POST", "/v1/users/{user}:exportData", authed(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.ExportUserDataRequest) (*fractalv1.Operation, error) {
			p, id := targetUser(r)
			if err := selfOrManage(p, id); err != nil {
				return nil, err
			}
			return svc.ExportUserData(r.Context(), p.UserID, id)
		})))

	rt.Handle("POST", "/v1/imports", manage(Unary("import_record",
		func(r *http.Request, req *fractalv1.CreateImportRequest) (*fractalv1.Operation, error) {
			owner := auth.FromContext(r.Context()).Role == fractalv1.Role_OWNER
			return svc.CreateImport(r.Context(), userID(r), owner, req.ImportRecord)
		})))

	rt.Handle("GET", "/v1/imports/{import}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetImportRequest) (*fractalv1.Import, error) {
			return svc.GetImport(r.Context(), r.PathValue("import"))
		})))

	rt.Handle("GET", "/v1/imports", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListImportsRequest) (*fractalv1.ListImportsResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			cond, err := transfer.ImportListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			order, err := transfer.ImportListSchema.Order(req.OrderBy)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListImports(r.Context(), cond, order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListImportsResponse{Imports: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))
}
