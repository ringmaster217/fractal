package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transcode"
)

// workerPlane requires the worker token of the worker the path names.
func workerPlane(a *auth.Service) Middleware {
	require := RequirePlane(a, auth.PlaneWorker)
	return func(next HandlerFunc) HandlerFunc {
		return require(func(w http.ResponseWriter, r *http.Request) error {
			if auth.FromContext(r.Context()).WorkerID != r.PathValue("worker") {
				return apierr.PermissionDenied("this token is for another worker")
			}
			return next(w, r)
		})
	}
}

// adminOrSelf allows an administrator, or the worker the path names.
func adminOrSelf(a *auth.Service) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			p, err := a.Authenticate(r.Context(), r.Header.Get("Authorization"))
			if err != nil {
				return err
			}
			switch {
			case p.Plane == auth.PlaneWorker && p.WorkerID == r.PathValue("worker"):
			case p.Plane == auth.PlaneUser && p.Has(fractalv1.Permission_SERVER_MANAGE):
			default:
				return apierr.PermissionDenied("missing permission %s", fractalv1.Permission_SERVER_MANAGE)
			}
			return next(w, r.WithContext(auth.NewContext(r.Context(), p)))
		}
	}
}

// onlyFields refuses an update of anything but the fields named.
func onlyFields(applied []string, fields ...string) error {
	for _, path := range applied {
		field, _, _ := strings.Cut(path, ".")
		ok := false
		for _, f := range fields {
			ok = ok || f == field
		}
		if !ok {
			return apierr.InvalidField("updateMask", "%s cannot be changed", field)
		}
	}
	return nil
}

// registerWorkers registers GetTranscodeCapabilities (#24), the pool methods
// (#164-#169), the administrative worker methods (#170-#177), ListWorkerLeases
// (#178), RegisterWorker (#179), Heartbeat (#180), LeaseTask (#181),
// ExtendLease (#182), CompleteLease, FailLease and ReleaseLease (#183) and
// Deregister (#184).
func registerWorkers(rt *Router, opts Options) {
	svc := opts.Workers
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)
	worker := workerPlane(opts.Auth)

	rt.Handle("GET", "/v1/transcodeCapabilities", Require(opts.Auth, fractalv1.Permission_TRANSCODE_MANAGE)(Unary(NoBody,
		func(r *http.Request, req *fractalv1.GetTranscodeCapabilitiesRequest) (*fractalv1.TranscodeCapabilities, error) {
			if req.Availability == fractalv1.TranscodeCapabilities_STALE {
				return nil, apierr.InvalidField("availability", "must be ONLINE or left out")
			}
			return svc.Capabilities(r.Context(), req.Availability == fractalv1.TranscodeCapabilities_ONLINE)
		})))

	rt.Handle("POST", "/v1/workerPools", manage(Unary("worker_pool",
		func(r *http.Request, req *fractalv1.CreateWorkerPoolRequest) (*fractalv1.WorkerPool, error) {
			return svc.CreatePool(r.Context(), req.Id, req.WorkerPool, req.ValidateOnly)
		})))

	rt.Handle("GET", "/v1/workerPools/{workerPool}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetWorkerPoolRequest) (*fractalv1.WorkerPool, error) {
			return svc.GetPool(r.Context(), r.PathValue("workerPool"))
		})))

	rt.Handle("GET", "/v1/workerPools", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListWorkerPoolsRequest) (*fractalv1.ListWorkerPoolsResponse, error) {
			q, err := listQuery(r, transcode.PoolListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListPools(r.Context(), q.Filter, q.Order, q.After, q.Size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListWorkerPoolsResponse{WorkerPools: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/workerPools/{workerPool}", manage(Unary("worker_pool",
		func(r *http.Request, req *fractalv1.UpdateWorkerPoolRequest) (*fractalv1.WorkerPool, error) {
			return svc.UpdatePool(r.Context(), r.PathValue("workerPool"), func(cur *fractalv1.WorkerPool) error {
				if err := CheckETag(cur.Etag, req.WorkerPool.GetEtag()); err != nil {
					return err
				}
				applied, err := codec.ApplyUpdate(cur, req.WorkerPool, req.UpdateMask)
				if err != nil {
					return err
				}
				return onlyFields(applied, "display_name", "enabled", "enrollment_token_expire_time", "max_workers",
					"registration_ttl", "default_labels", "default_max_concurrent_tasks")
			}, req.ValidateOnly)
		})))

	rt.Handle("DELETE", "/v1/workerPools/{workerPool}", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteWorkerPoolRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.DeletePool(r.Context(), r.PathValue("workerPool"), req.Etag, req.Force)
		})))

	rt.Handle("POST", "/v1/workerPools/{workerPool}:rotateEnrollmentToken", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.RotateEnrollmentTokenRequest) (*fractalv1.WorkerPool, error) {
			return svc.RotatePoolToken(r.Context(), r.PathValue("workerPool"), req.GraceSeconds)
		})))

	rt.Handle("POST", "/v1/workers", manage(Unary("worker",
		func(r *http.Request, req *fractalv1.CreatePersistentWorkerRequest) (*fractalv1.CreatePersistentWorkerResponse, error) {
			return svc.CreateWorker(r.Context(), req.Id, req.Worker, req.ValidateOnly)
		})))

	rt.Handle("GET", "/v1/workers/{worker}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetWorkerRequest) (*fractalv1.Worker, error) {
			return svc.GetWorker(r.Context(), r.PathValue("worker"))
		})))

	rt.Handle("GET", "/v1/workers", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListWorkersRequest) (*fractalv1.ListWorkersResponse, error) {
			q, err := listQuery(r, transcode.WorkerListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListWorkers(r.Context(), q.Filter, q.Order, q.After, q.Size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListWorkersResponse{Workers: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/workers/{worker}", manage(Unary("worker",
		func(r *http.Request, req *fractalv1.UpdateWorkerRequest) (*fractalv1.Worker, error) {
			return svc.UpdateWorker(r.Context(), r.PathValue("worker"), func(cur *fractalv1.Worker) error {
				if err := CheckETag(cur.Etag, req.Worker.GetEtag()); err != nil {
					return err
				}
				applied, err := codec.ApplyUpdate(cur, req.Worker, req.UpdateMask)
				if err != nil {
					return err
				}
				return onlyFields(applied, "display_name", "labels", "enabled", "max_concurrent_tasks")
			}, req.ValidateOnly)
		})))

	rt.Handle("DELETE", "/v1/workers/{worker}", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteWorkerRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.DeleteWorker(r.Context(), r.PathValue("worker"), req.Etag, req.Force)
		})))

	rt.Handle("POST", "/v1/workers/{worker}:rotateRegistrationToken", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.RotateWorkerTokenRequest) (*fractalv1.RotateWorkerTokenResponse, error) {
			return svc.RotateRegistrationToken(r.Context(), r.PathValue("worker"), req.GraceSeconds)
		})))

	rt.Handle("POST", "/v1/workers/{worker}:drain", adminOrSelf(opts.Auth)(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.DrainWorkerRequest) (*fractalv1.Worker, error) {
			return svc.Drain(r.Context(), r.PathValue("worker"))
		})))

	rt.Handle("POST", "/v1/workers/{worker}:resume", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.ResumeWorkerRequest) (*fractalv1.Worker, error) {
			return svc.Resume(r.Context(), r.PathValue("worker"))
		})))

	// The worker plane. Registration carries its credential in the body.
	replay := opts.Replay
	if replay == nil {
		replay = NewReplayCache(12*time.Hour, 10000)
	}
	rt.Handle("POST", "/v1/workers:register", Unary(WholeBody,
		func(r *http.Request, req *fractalv1.RegisterWorkerRequest) (*fractalv1.RegisterWorkerResponse, error) {
			sum := sha256.Sum256([]byte(req.Token))
			return Replay(r.Context(), replay, "enroll:"+hex.EncodeToString(sum[:]), req,
				func() (*fractalv1.RegisterWorkerResponse, error) {
					return svc.Register(r.Context(), transcode.Client{IP: ClientIP(r)}, req)
				})
		}))

	rt.Handle("POST", "/v1/workers/{worker}:heartbeat", worker(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.HeartbeatRequest) (*fractalv1.HeartbeatResponse, error) {
			return svc.Heartbeat(r.Context(), transcode.Client{IP: ClientIP(r)}, r.PathValue("worker"), req)
		})))

	rt.Handle("GET", "/v1/workers/{worker}/leases", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListWorkerLeasesRequest) (*fractalv1.ListWorkerLeasesResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			order, err := transcode.LeaseListSchema.Order("")
			if err != nil {
				return nil, err
			}
			leases, next, total, err := svc.ListLeases(r.Context(), r.PathValue("worker"), order, after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListWorkerLeasesResponse{Leases: leases, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("POST", "/v1/workers/{worker}:leaseTask", worker(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.LeaseTaskRequest) (*fractalv1.LeaseTaskResponse, error) {
			return svc.Lease(r.Context(), r.PathValue("worker"), req)
		})))

	rt.Handle("POST", "/v1/workers/{worker}/leases/{lease}:extend", worker(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.ExtendLeaseRequest) (*fractalv1.TaskLease, error) {
			return svc.Extend(r.Context(), r.PathValue("worker"), r.PathValue("lease"), req)
		})))

	rt.Handle("POST", "/v1/workers/{worker}/leases/{lease}:complete", worker(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.CompleteLeaseRequest) (*fractalv1.TranscodeTask, error) {
			return svc.Complete(r.Context(), r.PathValue("worker"), r.PathValue("lease"), req)
		}, KeepOutputOnly())))

	rt.Handle("POST", "/v1/workers/{worker}/leases/{lease}:fail", worker(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.FailLeaseRequest) (*fractalv1.TranscodeTask, error) {
			return svc.Fail(r.Context(), r.PathValue("worker"), r.PathValue("lease"), req)
		})))

	rt.Handle("POST", "/v1/workers/{worker}/leases/{lease}:release", worker(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.ReleaseLeaseRequest) (*fractalv1.TranscodeTask, error) {
			return svc.Release(r.Context(), r.PathValue("worker"), r.PathValue("lease"))
		})))

	registerTaskFiles(rt, opts)

	rt.Handle("POST", "/v1/workers/{worker}:deregister", worker(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.DeregisterRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.Deregister(r.Context(), r.PathValue("worker"))
		})))
}
