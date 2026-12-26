package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// ReplayCache remembers the results of requests that carried a request_id
// (spec section 2.13), so that a retry does not do the work again. Use it
// through Replay.
//
// It is held in memory only: a retry after a server restart is carried out
// again. Task 16 of plan.md persists it, in the same transaction as job
// creation.
type ReplayCache struct {
	ttl        time.Duration
	maxEntries int

	mu      sync.Mutex
	entries map[replayKey]*replayEntry
	done    []*replayEntry // the completed ones, oldest first
}

type replayKey struct{ scope, message, id string }

type replayEntry struct {
	key         replayKey
	fingerprint [sha256.Size]byte
	finished    chan struct{} // closed when the first call returns

	// Written before finished is closed, and only then.
	response  proto.Message // nil if the call failed
	completed time.Time     // zero while in flight; guarded by the cache's mu
}

// NewReplayCache keeps up to maxEntries results for ttl each. The server uses
// 12 hours.
func NewReplayCache(ttl time.Duration, maxEntries int) *ReplayCache {
	return &ReplayCache{ttl: ttl, maxEntries: maxEntries, entries: map[replayKey]*replayEntry{}}
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Replay calls fn once per request_id and returns a copy of its result to
// repeats. A request without a request_id, or with validate_only set, is simply
// passed to fn. Only successes are remembered. A repeat that arrives while the
// first call is running waits for it.
//
// scope keeps callers apart: it is the caller's user ID, or for
// workers:register "enroll:" and the hex SHA-256 of the enrollment token, so
// that nobody can be given another's response, which may hold secrets. Check
// permission, and set the path values into req, before calling Replay.
func Replay[T proto.Message](ctx context.Context, c *ReplayCache, scope string, req proto.Message, fn func() (T, error)) (T, error) {
	var zero T
	m := req.ProtoReflect()
	fields := m.Descriptor().Fields()
	idField := fields.ByName("request_id")
	if idField == nil || m.Get(idField).String() == "" {
		return fn()
	}
	if v := fields.ByName("validate_only"); v != nil && m.Get(v).Bool() {
		return fn()
	}
	id := strings.ToLower(m.Get(idField).String())
	if !uuidPattern.MatchString(id) {
		return zero, apierr.InvalidField("requestId", "must be a UUID")
	}
	if scope == "" {
		return zero, apierr.Internal(errors.New("api: Replay without a scope"))
	}
	fingerprint, err := requestFingerprint(m, idField)
	if err != nil {
		return zero, apierr.Internal(err)
	}
	key := replayKey{scope, string(m.Descriptor().FullName()), id}

	for {
		entry, first := c.claim(key, fingerprint)
		if first {
			return runReplayed(c, entry, fn)
		}
		if entry.fingerprint != fingerprint {
			return zero, apierr.InvalidField("requestId", "was already used for a different request")
		}
		select {
		case <-entry.finished:
		case <-ctx.Done():
			return zero, ctx.Err()
		}
		if entry.response != nil {
			return proto.Clone(entry.response).(T), nil
		}
		// The first call failed and released the key: try again.
	}
}

// requestFingerprint hashes a request apart from its ID, which is part of the
// key already and may be repeated in another case.
func requestFingerprint(m protoreflect.Message, idField protoreflect.FieldDescriptor) ([sha256.Size]byte, error) {
	req := proto.Clone(m.Interface())
	req.ProtoReflect().Clear(idField)
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	return sha256.Sum256(data), err
}

// claim returns the entry for key, making it if there is none, in which case
// first is true and the caller must run it.
func (c *ReplayCache) claim(key replayKey, fingerprint [sha256.Size]byte) (entry *replayEntry, first bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.entries[key]; ok && (e.completed.IsZero() || time.Since(e.completed) < c.ttl) {
		return e, false
	}
	e := &replayEntry{key: key, fingerprint: fingerprint, finished: make(chan struct{})}
	c.entries[key] = e
	return e, true
}

func runReplayed[T proto.Message](c *ReplayCache, entry *replayEntry, fn func() (T, error)) (T, error) {
	var zero T
	var kept proto.Message
	// Deferred, so that a panic releases the key and wakes the waiters too.
	defer func() { c.finish(entry, kept) }()
	response, err := fn()
	if err != nil {
		return zero, err
	}
	kept = proto.Clone(response)
	return response, nil
}

// finish records the outcome of an entry. A nil response forgets it.
func (c *ReplayCache) finish(entry *replayEntry, response proto.Message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer close(entry.finished)
	if response == nil {
		delete(c.entries, entry.key)
		return
	}
	entry.response, entry.completed = response, time.Now()
	c.done = append(c.done, entry)
	for len(c.done) > 0 && (len(c.done) > c.maxEntries || time.Since(c.done[0].completed) >= c.ttl) {
		oldest := c.done[0]
		c.done[0] = nil
		c.done = c.done[1:]
		// The key may have been claimed again since.
		if c.entries[oldest.key] == oldest {
			delete(c.entries, oldest.key)
		}
	}
}
