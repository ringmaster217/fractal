package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/ringmaster217/fractal/internal/filter"
)

const (
	// limiterMaxEntries bounds the memory the limiter can use, about 10 MB.
	limiterMaxEntries = 100_000
	// addressFactor is how many times more failures an address may cause than
	// a username, so that one household behind a NAT does not lock itself out.
	addressFactor = 4
	// maxKeyedUsername is the longest username kept as it is in a key. No
	// username is that long, so a longer one is replaced by its hash.
	maxKeyedUsername = 256
)

// limiter counts failed sign-ins per username and per address, in memory. A
// restart clears it.
//
// Checking and reserving an attempt is one step (begin), and an attempt that
// has begun counts toward the threshold until it finishes, so that parallel
// requests cannot each be given a guess before the first failure is recorded.
type limiter struct {
	now func() time.Time
	log *slog.Logger

	mu        sync.Mutex
	m         map[string]*limitEntry
	max       int
	lastSweep time.Time
	lastWarn  time.Time
}

type limitEntry struct {
	failures, pending int
	last, lockedUntil time.Time
}

// limitKey is a key and the failures it may cause.
type limitKey struct {
	key       string
	threshold int
}

type outcome int

const (
	outcomeFailed outcome = iota + 1
	outcomeSucceeded
	outcomeAborted // neither: the attempt was cut short
)

func newLimiter(now func() time.Time, log *slog.Logger) *limiter {
	return &limiter{now: now, log: log, m: map[string]*limitEntry{}, max: limiterMaxEntries}
}

// usernameKey is the limiter key of a username, however long it is.
func usernameKey(username string) string {
	name := filter.Fold(strings.TrimSpace(username))
	if len(name) > maxKeyedUsername {
		sum := sha256.Sum256([]byte(name))
		name = "sha256:" + hex.EncodeToString(sum[:])
	}
	return "u:" + name
}

// addressKey is the limiter key of an address, or "" if there is none. An IPv6
// address is reduced to its /64, as a single host holds a whole one.
func addressKey(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		p, err := ip.Prefix(64)
		if err != nil {
			return ""
		}
		return "a:" + p.String()
	}
	return "a:" + ip.String()
}

// locked reports whether the entry is refusing attempts at time now.
func (e *limitEntry) locked(now time.Time) bool { return e.lockedUntil.After(now) }

// idle reports whether the entry holds nothing worth keeping: it is not
// locked, has no attempt in flight and its last failure is older than lockout.
func (e *limitEntry) idle(now time.Time, lockout time.Duration) bool {
	return !e.locked(now) && e.pending == 0 && now.Sub(e.last) > lockout
}

// begin checks both keys and, if neither is refusing, reserves one attempt on
// each; it is atomic. The username may make n failures and the address
// addressFactor*n. The caller must call the returned finish exactly once, with
// what became of the attempt. An empty addrKey is not limited.
func (l *limiter) begin(userKey, addrKey string, n int, lockout time.Duration) (finish func(outcome), ok bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	keys := []limitKey{{userKey, n}, {addrKey, n * addressFactor}}
	if addrKey == "" {
		keys = keys[:1]
	}

	missing := 0
	for _, k := range keys {
		e := l.m[k.key]
		if e == nil {
			missing++
			continue
		}
		// A lock that has run out, or failures that are old, are forgotten.
		if e.pending == 0 && ((!e.lockedUntil.IsZero() && !e.locked(now)) || now.Sub(e.last) > lockout) {
			e.failures, e.lockedUntil = 0, time.Time{}
		}
		if e.locked(now) || e.failures+e.pending >= k.threshold {
			return nil, false
		}
	}
	if missing > 0 && !l.makeRoom(now, missing, lockout) {
		return nil, false
	}
	entries := make([]*limitEntry, len(keys))
	for i, k := range keys {
		e := l.m[k.key]
		if e == nil {
			e = &limitEntry{}
			l.m[k.key] = e
		}
		e.pending++
		entries[i] = e
	}

	var once sync.Once
	return func(o outcome) {
		once.Do(func() { l.finish(keys[0].key, keys, entries, o, lockout) })
	}, true
}

func (l *limiter) finish(userKey string, keys []limitKey, entries []*limitEntry, o outcome, lockout time.Duration) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, e := range entries {
		e.pending--
		switch o {
		case outcomeFailed:
			e.failures++
			e.last = now
			if e.failures >= keys[i].threshold && !e.locked(now) {
				e.lockedUntil = now.Add(lockout)
				l.log.Info("sign-in locked", "key", keys[i].key, "until", e.lockedUntil)
			}
		case outcomeSucceeded:
			// A valid account of an attacker's own must not reset the count
			// of their address.
			if keys[i].key == userKey {
				e.failures, e.lockedUntil = 0, time.Time{}
			}
		}
		if e.pending == 0 && e.failures == 0 && e.lockedUntil.IsZero() && l.m[keys[i].key] == e {
			delete(l.m, keys[i].key)
		}
	}
}

// makeRoom frees space for count new entries. It never removes a locked entry
// or one with an attempt in flight, as a flood of invented usernames could then
// unlock its target; if there is nothing else to remove it fails, so the
// attempt is refused.
func (l *limiter) makeRoom(now time.Time, count int, lockout time.Duration) bool {
	if len(l.m)+count <= l.max {
		return true
	}
	if now.Sub(l.lastSweep) >= time.Second {
		l.lastSweep = now
		for k, e := range l.m {
			if e.idle(now, lockout) {
				delete(l.m, k)
			}
		}
	}
	for len(l.m)+count > l.max {
		var oldest string
		var oldestTime time.Time
		for k, e := range l.m {
			if e.locked(now) || e.pending > 0 {
				continue
			}
			if oldest == "" || e.last.Before(oldestTime) {
				oldest, oldestTime = k, e.last
			}
		}
		if oldest == "" {
			if now.Sub(l.lastWarn) >= time.Minute {
				l.lastWarn = now
				l.log.Warn("the sign-in limiter is full of locked entries: refusing new attempts", "entries", len(l.m))
			}
			return false
		}
		delete(l.m, oldest)
	}
	return true
}
