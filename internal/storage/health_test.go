//go:build unix

package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The marker's name may hold anything that someone with access to the
// directory puts there.
func TestMarkerSafety(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, marker, victim string){
		"symlink": func(t *testing.T, marker, victim string) {
			if err := os.Symlink(victim, marker); err != nil {
				t.Fatal(err)
			}
		},
		"fifo": func(t *testing.T, marker, _ string) {
			if err := syscall.Mkfifo(marker, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"oversized": func(t *testing.T, marker, _ string) {
			if err := os.WriteFile(marker, []byte("x"+strings.Repeat(" ", 10_000)), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			dir := e.dir("a")
			path := filepath.Join(dir, markerName)
			// It even holds the ID.
			victim := filepath.Join(e.root, "victim")
			if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			intact := func() {
				t.Helper()
				b, err := os.ReadFile(victim)
				info, statErr := os.Stat(victim)
				if err != nil || statErr != nil || string(b) != "x" || info.Mode().Perm() != 0o600 {
					t.Errorf("the target changed: %q %v", b, err)
				}
			}
			replant := func() {
				t.Helper()
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				plant(t, path, victim)
			}

			// Creating replaces it.
			replant()
			e.create("x", dir)
			if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || marker(dir) != "x" {
				t.Fatal("not replaced", err)
			}
			intact()

			// The probe does not take it for a marker, and writes nothing.
			replant()
			before := files(t, dir)
			if err := e.s.probeAll(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := e.get("x"); got.State != stateUnreachable {
				t.Error(got.State)
			}
			if files(t, dir) != before {
				t.Errorf("the probe wrote %q", files(t, dir))
			}

			// Re-adopting replaces it.
			if got, err := e.update("x", "path", &location{Path: dir}); err != nil || got.State != stateOK || marker(dir) != "x" {
				t.Error(got, err)
			}
			intact()

			// Deleting leaves what is not this location's marker.
			replant()
			if err := e.s.Delete(t.Context(), "x", "", false); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(path); err != nil {
				t.Error("removed", err)
			}
			intact()
		})
	}
}

func TestMarkerBlockedByDirectory(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.dir("a/" + markerName + "/inside")
	_, err := e.s.Create(t.Context(), "x", &location{Path: dir}, false)
	wantCode(t, err, code.Code_FAILED_PRECONDITION)
	if files(t, dir) != markerName || e.list("", "") != "" {
		t.Errorf("left %q", files(t, dir))
	}
}

func TestMarkerOfAnotherLocationStays(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.create("x", dir)
	if err := os.WriteFile(filepath.Join(dir, markerName), []byte("someone-else"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Delete(t.Context(), "x", "", false); err != nil {
		t.Fatal(err)
	}
	if marker(dir) != "someone-else" {
		t.Errorf("marker %q", marker(dir))
	}
}

func TestNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permission bits")
	}
	e := newEnv(t)
	dir := e.dir("ro")
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	for _, validateOnly := range []bool{true, false} {
		_, err := e.s.Create(t.Context(), "x", &location{Path: dir}, validateOnly)
		wantCode(t, err, code.Code_FAILED_PRECONDITION)
	}

	// A directory that turns read-only is degraded.
	other := e.dir("rw")
	e.create("y", other)
	if err := os.Chmod(other, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(other, 0o755) })
	if err := e.s.probeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := e.get("y"); got.State != stateDegraded || got.CapacityBytes <= 0 {
		t.Error(got)
	}
}

func checks(e *env) map[string]fractalv1.HealthCheck_Status {
	out := map[string]fractalv1.HealthCheck_Status{}
	for _, c := range e.s.Checks(e.t.Context()) {
		ok := c.Status == fractalv1.HealthCheck_OK || c.Status == fractalv1.HealthCheck_DEGRADED
		if c.Detail != "" || (c.AvailableBytes != nil) != ok {
			e.t.Errorf("check %v", c)
		}
		out[c.Name] = c.Status
	}
	return out
}

func TestMonitor(t *testing.T) {
	e := newEnv(t)
	gone, unmarked, disabled := e.dir("gone"), e.dir("unmarked"), e.dir("disabled")
	e.create("gone", gone)
	e.create("unmarked", unmarked)
	e.create("fine", e.dir("fine"))
	e.create("sick", e.dir("sick"))
	e.create("disabled", disabled)
	if _, err := e.update("disabled", "enabled", &location{}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{gone, filepath.Join(unmarked, markerName), filepath.Join(disabled, markerName)} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	e.setProbe(func(ctx context.Context, id, path string) Health {
		if id == "sick" {
			return Health{State: stateDegraded, CapacityBytes: 10, AvailableBytes: 5}
		}
		return Probe(ctx, id, path)
	})
	if err := e.s.probeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]fractalv1.StorageLocation_State{
		"gone": stateUnreachable, "unmarked": stateUnreachable, "fine": stateOK, "sick": stateDegraded,
		// Disabled ones are watched too.
		"disabled": stateUnreachable,
	} {
		if got := e.get(id).State; got != want {
			t.Errorf("%s: %v, want %v", id, got, want)
		}
	}
	got := checks(e)
	want := map[string]fractalv1.HealthCheck_Status{
		"storage:gone": fractalv1.HealthCheck_FAILED, "storage:unmarked": fractalv1.HealthCheck_FAILED,
		"storage:fine": fractalv1.HealthCheck_OK, "storage:sick": fractalv1.HealthCheck_DEGRADED,
	}
	if len(got) != len(want) {
		t.Errorf("checks %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %v, want %v", k, got[k], v)
		}
	}
}

func TestOpenProbesAndTicks(t *testing.T) {
	e := newEnv(t)
	e.create("x", e.dir("a"))
	var probes atomic.Int32
	again := New(e.db, Options{
		Settings: e.cfg, FS: e.s.fs, Interval: 5 * time.Millisecond,
		Probe: func(context.Context, string, string) Health {
			probes.Add(1)
			return Health{State: stateOK}
		},
	})
	if err := again.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if probes.Load() != 1 {
		t.Errorf("%d probes on opening", probes.Load())
	}
	for deadline := time.Now().Add(5 * time.Second); probes.Load() < 3 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	again.Close()
	n := probes.Load()
	if n < 3 {
		t.Errorf("%d probes", n)
	}
	time.Sleep(20 * time.Millisecond)
	if probes.Load() != n {
		t.Error("still probing after Close")
	}
}

func TestHungProbe(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.create("x", dir)
	e.hang.block(dir)
	for range 3 {
		if err := e.s.probeAll(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if got := e.get("x"); got.State != stateUnreachable {
		t.Error(got.State)
	}
	if n := e.hang.entered(); n != 1 {
		t.Errorf("%d probes are stuck", n)
	}
	if got := checks(e)["storage:x"]; got != fractalv1.HealthCheck_FAILED {
		t.Error(got)
	}
}

// A probe that was already running when a marker was written decides nothing.
func TestStaleProbe(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.create("x", dir)
	if err := os.Remove(filepath.Join(dir, markerName)); err != nil {
		t.Fatal(err)
	}
	var stall atomic.Bool
	stall.Store(true)
	entered, release := make(chan struct{}), make(chan struct{})
	e.setProbe(func(ctx context.Context, id, path string) Health {
		h := Probe(ctx, id, path) // has read that there is no marker
		if stall.CompareAndSwap(true, false) {
			close(entered)
			<-release
		}
		return h
	})
	done := make(chan error)
	go func() { done <- e.s.probeAll(t.Context()) }()
	<-entered
	got, err := e.update("x", "path", &location{Path: dir})
	if err != nil || got.State != stateOK {
		t.Error(got, err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := e.get("x"); got.State != stateOK {
		t.Error(got.State)
	}
}

func TestReadsDuringHungWrite(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	e.create("x", dir)
	// Usage is read just before the marker is written.
	var once sync.Once
	writing := make(chan struct{})
	e.onUsage = func() {
		once.Do(func() {
			e.hang.block(dir)
			close(writing)
		})
	}
	done := make(chan error)
	go func() {
		_, err := e.update("x", "path", &location{Path: dir})
		done <- err
	}()
	<-writing
	// Until the write is given up, the service mutex is held.
	start := time.Now()
	e.get("x")
	e.list("", "")
	checks(e)
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("reads took %v", d)
	}
	select {
	case err := <-done:
		t.Fatal("the write did not hang", err)
	default:
	}
	wantCode(t, <-done, code.Code_UNAVAILABLE)
}

func TestConcurrentUpdates(t *testing.T) {
	e := newEnv(t)
	dir := e.dir("a")
	first := e.create("x", dir)
	errs := make(chan error)
	for _, name := range []string{"one", "two"} {
		go func() {
			_, err := e.update("x", "displayName", &location{DisplayName: name, Etag: first.Etag})
			errs <- err
		}()
	}
	a, b := <-errs, <-errs
	if (a == nil) == (b == nil) {
		t.Fatal(a, b)
	}
	wantCode(t, errors.Join(a, b), code.Code_ABORTED)

	// What changes while an update is on its way is not undone.
	if _, err := e.update("x", "isDefault", &location{IsDefault: true}); err != nil {
		t.Fatal(err)
	}
	during := func(change string, update func() (*location, error)) (*location, error) {
		e.s.mu.Lock()
		type result struct {
			l   *location
			err error
		}
		done := make(chan result)
		go func() {
			l, err := update()
			done <- result{l, err}
		}()
		time.Sleep(200 * time.Millisecond) // for it to get to the mutex
		e.exec(change)
		e.s.mu.Unlock()
		r := <-done
		return r.l, r.err
	}
	got, err := during("UPDATE storage_locations SET is_default = 0", func() (*location, error) {
		return e.update("x", "displayName", &location{DisplayName: "n"})
	})
	if err != nil || got.IsDefault || e.get("x").IsDefault {
		t.Error("the default came back", got, err)
	}
	_, err = during("UPDATE storage_locations SET path = path || '-moved'", func() (*location, error) {
		return e.update("x", "path,displayName", &location{Path: dir, DisplayName: "m"})
	})
	wantCode(t, err, code.Code_ABORTED)
}

// One dead drive does not get in the way of the others.
func TestHungLocation(t *testing.T) {
	e := newEnv(t)
	dead, live := e.dir("dead"), e.dir("live")
	e.create("dead", dead)
	e.create("live", live)
	e.hang.block(dead)

	free := e.dir("free")
	if _, err := e.s.fs.Validate(t.Context(), free, fractalv1.ValidateFilesystemPathRequest_STORAGE_LOCATION); err != nil {
		t.Error(err)
	}
	e.create("free", free)
	if _, err := e.update("live", "path", &location{Path: e.dir("moved")}); err != nil {
		t.Error(err)
	}
	// A path on the dead drive cannot be looked at.
	_, err := e.s.Create(t.Context(), "x", &location{Path: dead + "/sub"}, true)
	wantCode(t, err, code.Code_UNAVAILABLE)
	// One that holds it is still refused, by name.
	_, err = e.s.Create(t.Context(), "x", &location{Path: e.root}, true)
	wantViolation(t, err, "OVERLAPS_STORAGE_LOCATION")
	// It can be turned off and deleted.
	if _, err := e.update("dead", "path,enabled", &location{Path: dead}); err != nil {
		t.Error(err)
	}
	if err := e.s.Delete(t.Context(), "free", "", false); err != nil {
		t.Error(err)
	}
	if err := e.s.Delete(t.Context(), "dead", "", false); err != nil {
		t.Error(err)
	}
	if got := e.list("", ""); got != "live" {
		t.Error(got)
	}
}
