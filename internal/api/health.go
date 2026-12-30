package api

import (
	"context"
	"io"
	"net/http"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// healthz is GetLiveness (spec section 7.11). It says only that the process is
// alive, and must not touch the database, disk or anything else.
func healthz(w http.ResponseWriter, r *http.Request) {
	if !probeMethod(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, "ok")
}

// registerHealth registers GetHealth (#25).
func registerHealth(rt *Router, opts Options) {
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)
	rt.Handle("GET", "/v1/health", manage(Unary(NoBody,
		func(r *http.Request, _ *emptypb.Empty) (*fractalv1.Health, error) {
			return health(r.Context(), opts), nil
		})))
}

// severity orders the statuses, worst last.
var severity = map[fractalv1.HealthCheck_Status]int{
	fractalv1.HealthCheck_OK: 0, fractalv1.HealthCheck_DEGRADED: 1, fractalv1.HealthCheck_RUNNING: 2,
	fractalv1.HealthCheck_FAILED: 3,
}

// health is the operator's view (spec section 7.11). It reports what it can:
// a figure that cannot be read is left at zero and logged, as the checks are
// where a failure shows.
func health(ctx context.Context, opts Options) *fractalv1.Health {
	out := &fractalv1.Health{Status: fractalv1.HealthCheck_OK, Checks: opts.Readiness.Report(ctx).Checks}
	for _, c := range out.Checks {
		if severity[c.Status] > severity[out.Status] {
			out.Status = c.Status
		}
	}
	failed := func(what string, err error) bool {
		if err != nil && opts.Log != nil {
			opts.Log.WarnContext(ctx, "health report", "figure", what, "error", err)
		}
		return err != nil
	}
	if opts.DB != nil {
		start := time.Now()
		pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
		defer cancel()
		if !failed("databaseLatency", opts.DB.Ping(pingCtx)) {
			out.DatabaseLatency = durationpb.New(time.Since(start))
		}
	}
	if opts.Workers != nil {
		online, offline, err := opts.Workers.Counts(ctx)
		if !failed("workers", err) {
			out.OnlineWorkerCount, out.OfflineWorkerCount = int32(online), int32(offline)
		}
	}
	if opts.Jobs != nil {
		depths, err := opts.Jobs.QueueDepths(ctx)
		if !failed("queueDepths", err) {
			out.QueueDepths = depths
		}
	}
	if opts.Playback != nil {
		n, err := opts.Playback.ActiveCount(ctx)
		if !failed("activePlaybackSessionCount", err) {
			out.ActivePlaybackSessionCount = int32(n)
		}
	}
	if opts.Events != nil {
		out.EventConnectionCount = int32(opts.Events.Connections())
	}
	return out
}

// probeMethod refuses methods other than GET and HEAD on a probe, and reports
// whether the request may go on.
func probeMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	return false
}
