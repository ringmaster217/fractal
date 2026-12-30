package storage

// Health: each location is probed at start, then at intervals, and after its
// marker is written.

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Health is what a probe finds.
type Health struct {
	State          fractalv1.StorageLocation_State
	CapacityBytes  int64
	AvailableBytes int64
	Cause          error // why the state is not OK; only logged
}

// ProbeFunc checks the location id at path. It may block for ever.
type ProbeFunc func(ctx context.Context, id, path string) Health

func unreachable(cause error) Health {
	return Health{State: fractalv1.StorageLocation_UNREACHABLE, Cause: cause}
}

// Probe is the real ProbeFunc. Nothing is written to a directory whose marker
// does not name the location.
func Probe(_ context.Context, id, path string) Health {
	info, err := os.Stat(path)
	if err != nil {
		return unreachable(err)
	}
	if !info.IsDir() {
		return unreachable(errors.New("not a directory"))
	}
	if err := checkMarker(path, id); err != nil {
		return unreachable(err)
	}
	total, available, err := fsaccess.DiskUsage(path)
	if err != nil {
		return unreachable(err)
	}
	out := Health{State: fractalv1.StorageLocation_OK, CapacityBytes: total, AvailableBytes: available}
	if err := writeProbe(path); err != nil && !fsaccess.DiskFull(err) {
		out.State, out.Cause = fractalv1.StorageLocation_DEGRADED, err
	}
	return out
}

// target is one probe to make.
type target struct {
	id, path string
	gen      uint64
}

// renew gives a location a new generation, so that no probe already running
// decides its state. Call it with mu held.
func (s *Service) renew(id, path string) target {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	h := s.health[id]
	if h == nil {
		h = &cached{}
		s.health[id] = h
	}
	s.nextGen++
	h.gen = s.nextGen
	return target{id, path, h.gen}
}

func (s *Service) forget(id string) {
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	delete(s.health, id)
}

// probeOne probes a location within the probe timeout and keeps the result,
// unless the location has a newer generation by then.
func (s *Service) probeOne(ctx context.Context, t target) {
	// The generation is in the key, so that a probe made after a marker was
	// written never joins one that started before.
	key := "probe\x00" + t.id + "\x00" + t.path + "\x00" + strconv.FormatUint(t.gen, 10)
	found, err := fsaccess.Do(ctx, s.fs.Background(), key, t.path, s.fs.Timeouts().Probe,
		func(ctx context.Context) (Health, error) { return s.probe(ctx, t.id, t.path), nil })
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		found = unreachable(err)
	}

	s.healthMu.Lock()
	h := s.health[t.id]
	if h == nil || h.gen != t.gen {
		s.healthMu.Unlock()
		return
	}
	first, changed := !h.probed, !h.probed || h.State != found.State
	h.probed, h.Health = true, found
	s.healthMu.Unlock()

	if changed && !first {
		s.announce(ctx, fractalv1.Event_RESOURCE_UPDATED, t.id)
	}
	switch {
	case found.State != fractalv1.StorageLocation_OK && changed:
		s.log.Warn("storage location is not healthy", "id", t.id, "path", t.path, "state", found.State.String(), "error", found.Cause)
	case changed && !first:
		s.log.Info("storage location recovered", "id", t.id, "path", t.path)
	}
}

// probeAll probes every location, disabled ones too, in parallel.
func (s *Service) probeAll(ctx context.Context) error {
	targets, err := s.targets(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, t := range targets {
		wg.Go(func() { s.probeOne(ctx, t) })
	}
	wg.Wait()
	return ctx.Err()
}

// targets is the locations with their generations, read together.
func (s *Service) targets(ctx context.Context) ([]target, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := allRows(ctx, s.db.Reader())
	if err != nil {
		return nil, err
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	var out []target
	for _, r := range rows {
		h := s.health[r.id]
		if h == nil {
			s.nextGen++
			h = &cached{gen: s.nextGen}
			s.health[r.id] = h
		}
		out = append(out, target{r.id, r.path, h.gen})
	}
	return out, nil
}

// Open probes every location once and starts the monitor. Call it once, after
// the database is migrated, and Close when done.
func (s *Service) Open(ctx context.Context) error {
	if err := s.probeAll(ctx); err != nil {
		return err
	}
	loop, stop := context.WithCancel(context.WithoutCancel(ctx))
	s.stop, s.done = stop, make(chan struct{})
	go func() {
		defer close(s.done)
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-loop.Done():
				return
			case <-ticker.C:
				if err := s.probeAll(loop); err != nil && loop.Err() == nil {
					s.log.Error("probing storage locations", "error", err)
				}
			}
		}
	}()
	return nil
}

// Close stops the monitor, without waiting for probes that are stuck. It does
// nothing if Open was not called or failed.
func (s *Service) Close() {
	if s.stop == nil {
		return
	}
	s.stop()
	<-s.done
}

// Checks reports on each enabled location for /readyz, from what the monitor
// last found. It is an api.CheckFunc and discloses no path or error.
func (s *Service) Checks(ctx context.Context) []*fractalv1.HealthCheck {
	rows, err := allRows(ctx, s.db.Reader())
	if err != nil {
		s.log.WarnContext(ctx, "storage check failed", "error", err)
		return []*fractalv1.HealthCheck{{Name: "storage", Status: fractalv1.HealthCheck_FAILED}}
	}
	s.healthMu.Lock()
	defer s.healthMu.Unlock()
	var out []*fractalv1.HealthCheck
	for _, r := range rows {
		if !r.enabled {
			continue
		}
		c := &fractalv1.HealthCheck{Name: "storage:" + r.id, Status: fractalv1.HealthCheck_RUNNING}
		if h := s.health[r.id]; h != nil && h.probed {
			switch h.State {
			case fractalv1.StorageLocation_OK:
				c.Status, c.AvailableBytes = fractalv1.HealthCheck_OK, proto.Int64(h.AvailableBytes)
			case fractalv1.StorageLocation_DEGRADED:
				c.Status, c.AvailableBytes = fractalv1.HealthCheck_DEGRADED, proto.Int64(h.AvailableBytes)
			default:
				c.Status = fractalv1.HealthCheck_FAILED
			}
		}
		out = append(out, c)
	}
	return out
}
