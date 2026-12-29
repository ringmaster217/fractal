package fsaccess

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"
)

// ErrHung reports a disk call that did not answer in time.
var ErrHung = errors.New("fsaccess: the filesystem did not answer in time")

// Guard keeps track of disk calls that may never return. A call that blocks
// holds a goroutine (and an OS thread) until the mount comes back, so calls
// are shared by key and, with a limit, refused once too many are stuck.
type Guard struct {
	maxHung int // 0 = no limit
	before  func(path string)

	mu    sync.Mutex
	calls map[string]*call
	stuck int // calls that have outlived their timeout and not ended
}

type call struct {
	done    chan struct{} // closed when fn has returned
	expired chan struct{} // closed if fn outlives the timeout
	ended   bool
	hung    bool
	val     any
	err     error
}

// NewGuard returns a Guard that refuses new calls while maxHung calls are
// stuck; 0 means no limit. before, if not nil, runs inside each call ahead of
// its function: tests use it to hang chosen paths.
func NewGuard(maxHung int, before func(path string)) *Guard {
	return &Guard{maxHung: maxHung, before: before, calls: map[string]*call{}}
}

// Do runs fn in its own goroutine and waits at most timeout. Calls with the
// same key join the one already running, so a key never has two goroutines.
// Once that one has outlived its timeout, Do returns ErrHung at once until it
// ends. With the guard's limit of stuck calls reached, new calls get ErrHung
// too.
//
// fn's context carries the deadline but not the caller's cancellation, as
// others may have joined; loops in fn should check it. The result is shared and
// read-only. The key names the operation and all its arguments. path is the one
// that the call goes to the disk for first, or "" if fn only gets to the disk
// through calls and walks that say so themselves.
func Do[T any](ctx context.Context, g *Guard, key, path string, timeout time.Duration,
	fn func(ctx context.Context) (T, error),
) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	g.mu.Lock()
	c := g.calls[key]
	if c == nil {
		if g.maxHung > 0 && g.stuck >= g.maxHung {
			g.mu.Unlock()
			return zero, ErrHung
		}
		c = &call{done: make(chan struct{}), expired: make(chan struct{})}
		g.calls[key] = c
		fnCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
		timer := time.AfterFunc(timeout, func() {
			g.mu.Lock()
			defer g.mu.Unlock()
			if !c.ended {
				c.hung = true
				g.stuck++
				close(c.expired)
			}
		})
		go func() {
			var val T
			var err error
			defer func() {
				// A panic here would otherwise take the process down: no
				// request's recovery covers this goroutine.
				if p := recover(); p != nil {
					err = fmt.Errorf("fsaccess: panic: %v\n%s", p, debug.Stack())
				}
				cancel()
				timer.Stop()
				g.mu.Lock()
				defer g.mu.Unlock()
				c.val, c.err, c.ended = val, err, true
				if c.hung {
					g.stuck--
				}
				delete(g.calls, key)
				close(c.done)
			}()
			if g.before != nil && path != "" {
				g.before(path)
			}
			val, err = fn(fnCtx)
		}()
	}
	g.mu.Unlock()

	result := func() (T, error) {
		v, _ := c.val.(T)
		return v, c.err
	}
	select {
	case <-c.done:
		return result()
	case <-c.expired:
		// It may have ended at the same moment.
		select {
		case <-c.done:
			return result()
		default:
			return zero, ErrHung
		}
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}
