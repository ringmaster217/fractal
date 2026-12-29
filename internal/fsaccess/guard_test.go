package fsaccess

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestGuard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		g := NewGuard(2, nil)
		var calls atomic.Int32
		release := map[string]chan struct{}{"a": make(chan struct{}), "b": make(chan struct{}), "c": make(chan struct{})}
		do := func(key string) (string, error) {
			return Do(ctx, g, key, "/x", time.Second, func(context.Context) (string, error) {
				calls.Add(1)
				<-release[key]
				return key + "!", nil
			})
		}

		// Callers of one key share one call.
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				if _, err := do("a"); !errors.Is(err, ErrHung) {
					t.Errorf("a: %v", err)
				}
			})
		}
		wg.Wait()
		// Stuck: the next caller does not wait, and starts nothing.
		start := time.Now()
		if _, err := do("a"); !errors.Is(err, ErrHung) || time.Since(start) != 0 {
			t.Errorf("stuck: %v after %v", err, time.Since(start))
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("%d calls", n)
		}

		// At the limit of stuck calls no new one starts.
		if _, err := do("b"); !errors.Is(err, ErrHung) {
			t.Errorf("b: %v", err)
		}
		if _, err := do("c"); !errors.Is(err, ErrHung) || calls.Load() != 2 {
			t.Errorf("c: %v, %d calls", err, calls.Load())
		}

		// It recovers when they end.
		for _, ch := range release {
			close(ch)
		}
		synctest.Wait()
		for _, key := range []string{"a", "c"} {
			if got, err := do(key); err != nil || got != key+"!" {
				t.Errorf("after release %s: %q, %v", key, got, err)
			}
		}
	})
}

func TestGuardContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := NewGuard(0, nil)
		release := make(chan struct{})
		var deadline atomic.Bool
		ctx, cancel := context.WithCancel(t.Context())
		fn := func(fnCtx context.Context) (int, error) {
			<-release
			_, ok := fnCtx.Deadline()
			deadline.Store(ok)
			return 7, fnCtx.Err()
		}
		done := make(chan error)
		go func() {
			_, err := Do(ctx, g, "k", "/", time.Minute, fn)
			done <- err
		}()
		synctest.Wait()
		// Another joins, then the one that started it gives up.
		joined := make(chan int)
		go func() {
			v, err := Do(t.Context(), g, "k", "/", time.Minute, fn)
			if err != nil {
				t.Error(err)
			}
			joined <- v
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
		close(release)
		if v := <-joined; v != 7 || !deadline.Load() {
			t.Errorf("%d, deadline %v", v, deadline.Load())
		}
	})
}

func TestGuardPanic(t *testing.T) {
	g := NewGuard(0, nil)
	_, err := Do(t.Context(), g, "k", "/", time.Second, func(context.Context) (int, error) { panic("boom") })
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatal(err)
	}
}
