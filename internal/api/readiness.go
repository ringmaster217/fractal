package api

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ringmaster217/fractal/internal/api/codec"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	pingTimeout  = 2 * time.Second
	checkTimeout = 5 * time.Second
)

// CheckFunc reports on one component, or on several of one kind, such as the
// storage locations. It must give up when ctx ends. What it reports can be read
// without signing in.
type CheckFunc func(ctx context.Context) []*fractalv1.HealthCheck

// Database is what readiness asks of the database, a *store.DB.
type Database interface {
	Ping(context.Context) error
	Migration() store.MigrationStatus
}

// Readiness answers whether traffic should be sent here (spec section 7.11).
type Readiness struct {
	db  Database
	log *slog.Logger

	mu      sync.Mutex
	checks  []CheckFunc
	pending int // start-up steps not yet done successfully
}

// NewReadiness returns a Readiness that checks the database. A nil log
// discards.
func NewReadiness(db Database, log *slog.Logger) *Readiness {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Readiness{db: db, log: log}
}

// Register adds a check. Checks run only once the database is migrated, so they
// may use its tables.
func (rd *Readiness) Register(c CheckFunc) {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	rd.checks = append(rd.checks, c)
}

// Starting registers a start-up step that runs after migration, such as
// recovering the operations a stop interrupted. Until done is called with nil
// the step is reported as RUNNING, so the server is not ready, and every /v1
// method answers 503. done(err) reports it as FAILED (the error is logged, not
// shown) and keeps the gate closed. Call done once.
func (rd *Readiness) Starting(name string) (done func(error)) {
	const (
		running = iota
		ok
		failed
	)
	state := running
	rd.mu.Lock()
	rd.pending++
	rd.mu.Unlock()
	rd.Register(func(context.Context) []*fractalv1.HealthCheck {
		rd.mu.Lock()
		s := state
		rd.mu.Unlock()
		status := fractalv1.HealthCheck_RUNNING
		switch s {
		case ok:
			status = fractalv1.HealthCheck_OK
		case failed:
			status = fractalv1.HealthCheck_FAILED
		}
		return []*fractalv1.HealthCheck{{Name: name, Status: status}}
	})
	return func(err error) {
		if err != nil {
			rd.log.Error("start-up step failed", "step", name, "error", err)
		}
		rd.mu.Lock()
		defer rd.mu.Unlock()
		if state != running {
			return
		}
		if err != nil {
			state = failed
			return
		}
		state = ok
		rd.pending--
	}
}

// started reports whether every start-up step has finished.
func (rd *Readiness) started() bool {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	return rd.pending == 0
}

// Report runs the checks.
func (rd *Readiness) Report(ctx context.Context) *fractalv1.Readiness {
	database := &fractalv1.HealthCheck{Name: "database", Status: fractalv1.HealthCheck_OK}
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := rd.db.Ping(pingCtx); err != nil {
		// No detail in the response: the caller has not signed in.
		rd.log.WarnContext(ctx, "database check failed", "error", err)
		database.Status = fractalv1.HealthCheck_FAILED
	}

	status := rd.db.Migration()
	migrations := &fractalv1.HealthCheck{Name: "migrations", Status: fractalv1.HealthCheck_OK}
	switch {
	case status.Failed:
		migrations.Status = fractalv1.HealthCheck_FAILED
	case !status.Done:
		migrations.Status = fractalv1.HealthCheck_RUNNING
		migrations.Detail = strconv.Itoa(status.Applied) + " of " + strconv.Itoa(status.Total)
	}

	report := &fractalv1.Readiness{Checks: []*fractalv1.HealthCheck{database, migrations}}
	if status.Done {
		rd.mu.Lock()
		checks := slices.Clone(rd.checks)
		rd.mu.Unlock()
		for _, check := range checks {
			checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
			report.Checks = append(report.Checks, check(checkCtx)...)
			cancel()
		}
	}
	report.Ready = !slices.ContainsFunc(report.Checks, func(c *fractalv1.HealthCheck) bool {
		return c.Status != fractalv1.HealthCheck_OK && c.Status != fractalv1.HealthCheck_DEGRADED
	})
	return report
}

// ServeHTTP is GetReadiness, GET /readyz: the report, with 200 if ready and 503
// if not.
func (rd *Readiness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !probeMethod(w, r) {
		return
	}
	report := rd.Report(r.Context())
	status := http.StatusOK
	if !report.Ready {
		status = http.StatusServiceUnavailable
	}
	out, err := codec.Marshal(report, nil)
	if err != nil {
		rd.log.ErrorContext(r.Context(), "encoding the readiness report", "error", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	writeBody(w, status, out)
}
