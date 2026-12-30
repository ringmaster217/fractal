// Package events is the event hub and its WebSocket (spec section 11).
//
// A service tells the hub of a change with Publish, after the change is
// committed. The hub sends it to the connections subscribed to one of the
// event's topics whose user may see it, numbers it in each user's sequence,
// and keeps reliable events for a while so that a reconnecting client can ask
// for what it missed. PROGRESS, SCAN_PROGRESS and PLAYBACK_PROGRESS are lossy:
// they are coalesced, never replayed, and the first to go when a client is slow.
//
// The socket is an accelerator, never the source of truth: delivery is at most
// once, and a client can always rebuild its state from REST.
package events

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Defaults of Options.
const (
	DefaultMaxConnections        = 200
	DefaultMaxConnectionsPerUser = 10
	DefaultReplayEvents          = 1000
	DefaultReplayAge             = 5 * time.Minute
	DefaultHeartbeat             = 30 * time.Second
	DefaultCoalesce              = time.Second
	DefaultSendQueue             = 1024
)

// maxTopics is how many topics one connection may subscribe to.
const maxTopics = 500

// Options configures a Hub. A zero value takes its default.
type Options struct {
	Log *slog.Logger     // nil discards
	Now func() time.Time // nil = time.Now
	// Revalidate returns the caller of a connection as it stands now, or an
	// error if the credential is gone, which closes the connection. It is
	// auth.Service.Revalidate. Nil keeps the principal of the upgrade.
	Revalidate            func(context.Context, *auth.Principal) (*auth.Principal, error)
	MaxConnections        int
	MaxConnectionsPerUser int
	ReplayEvents          int
	ReplayAge             time.Duration
	Heartbeat             time.Duration // between heartbeats and pings
	Coalesce              time.Duration // least time between two lossy events of one resource
	SendQueue             int           // frames a connection may have waiting
}

// Event is a change to tell subscribers about.
type Event struct {
	// Topics are those the event belongs to, the most specific first. A
	// connection subscribed to several receives it once.
	Topics       []string
	Type         fractalv1.Event_Type
	ResourceType string
	ResourceID   string
	// Payload is sent as its JSON form. Per-user fields must be left empty.
	Payload proto.Message
	// LibraryID restricts the event to those who may see the library.
	LibraryID string
	// KeepsProgress is for an update that leaves any progress waiting to be
	// sent for the resource still true. Other reliable events discard it.
	KeepsProgress bool
}

func lossy(t fractalv1.Event_Type) bool {
	switch t {
	case fractalv1.Event_PROGRESS, fractalv1.Event_SCAN_PROGRESS, fractalv1.Event_PLAYBACK_PROGRESS:
		return true
	}
	return false
}

// record is one published event, shared by everyone it is sent to.
type record struct {
	time         time.Time
	typ          fractalv1.Event_Type
	resourceType string
	resourceID   string
	payload      []byte
	topics       []string
	libraryID    string
}

type buffered struct {
	seq int64
	rec *record
}

// stream is the sequence and replay buffer of one user. It outlives the user's
// connections by the replay age, still buffering what their topics receive.
type stream struct {
	principal *auth.Principal // the last one seen, for buffering while away
	seq       int64
	// floor is the highest sequence that can no longer be replayed from: a
	// client that asks for events after an earlier one has missed some.
	floor    int64
	buffer   []buffered
	conns    map[*conn]struct{}
	retained map[string]time.Time // topics of closed connections, until when
}

type coalesceKey struct {
	typ fractalv1.Event_Type
	id  string
}

type coalesced struct {
	pending *Event
	timer   *time.Timer
}

// Hub is the event hub.
type Hub struct {
	opts Options
	log  *slog.Logger
	now  func() time.Time

	mu      sync.Mutex
	streams map[string]*stream // by user ID
	conns   int
	closed  bool
	lossy   map[coalesceKey]*coalesced
	tickets map[[32]byte]ticket
	wg      sync.WaitGroup // the connections being served
}

// New returns a Hub.
func New(opts Options) *Hub {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	defaultTo := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	defaultTo(&opts.MaxConnections, DefaultMaxConnections)
	defaultTo(&opts.MaxConnectionsPerUser, DefaultMaxConnectionsPerUser)
	defaultTo(&opts.ReplayEvents, DefaultReplayEvents)
	defaultTo(&opts.SendQueue, DefaultSendQueue)
	if opts.ReplayAge <= 0 {
		opts.ReplayAge = DefaultReplayAge
	}
	if opts.Heartbeat <= 0 {
		opts.Heartbeat = DefaultHeartbeat
	}
	if opts.Coalesce <= 0 {
		opts.Coalesce = DefaultCoalesce
	}
	return &Hub{
		opts: opts, log: opts.Log, now: opts.Now,
		streams: map[string]*stream{},
		lossy:   map[coalesceKey]*coalesced{},
		tickets: map[[32]byte]ticket{},
	}
}

// Publish sends an event. It never blocks on a client. A nil Hub discards it,
// so that services need no hub in their tests.
func (h *Hub) Publish(e Event) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || len(h.streams) == 0 {
		return
	}
	// A state change makes the progress that waits to be sent out of date.
	if !lossy(e.Type) {
		if e.KeepsProgress {
			h.sendLocked(e)
			return
		}
		for _, t := range []fractalv1.Event_Type{fractalv1.Event_PROGRESS, fractalv1.Event_SCAN_PROGRESS, fractalv1.Event_PLAYBACK_PROGRESS} {
			if c := h.lossy[coalesceKey{t, e.ResourceID}]; c != nil {
				c.pending = nil
			}
		}
		h.sendLocked(e)
		return
	}
	key := coalesceKey{e.Type, e.ResourceID}
	if c := h.lossy[key]; c != nil {
		c.pending = cloneEvent(e)
		return
	}
	h.sendLocked(e)
	c := &coalesced{}
	h.lossy[key] = c
	c.timer = time.AfterFunc(h.opts.Coalesce, func() { h.flush(key, c) })
}

func cloneEvent(e Event) *Event {
	e.Topics = slices.Clone(e.Topics)
	if e.Payload != nil {
		e.Payload = proto.Clone(e.Payload)
	}
	return &e
}

// flush ends one coalescing interval, sending what arrived during it.
func (h *Hub) flush(key coalesceKey, c *coalesced) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.lossy[key] != c {
		return
	}
	if c.pending == nil {
		delete(h.lossy, key)
		return
	}
	h.sendLocked(*c.pending)
	c.pending = nil
	c.timer = time.AfterFunc(h.opts.Coalesce, func() { h.flush(key, c) })
}

func (h *Hub) newRecord(e Event) (*record, bool) {
	rec := &record{
		time: h.now(), typ: e.Type, resourceType: e.ResourceType, resourceID: e.ResourceID,
		topics: slices.Clone(e.Topics), libraryID: e.LibraryID,
	}
	if e.Payload != nil {
		payload, err := codec.Marshal(e.Payload, nil)
		if err != nil {
			h.log.Error("encoding an event", "type", e.Type.String(), "resource", e.ResourceID, "error", err)
			return nil, false
		}
		rec.payload = payload
	}
	return rec, true
}

func (h *Hub) sendLocked(e Event) {
	h.sweepLocked()
	var rec *record
	for _, s := range h.streams {
		if !visible(s.principal, e.LibraryID) {
			continue
		}
		if !s.wants(e.Topics, h.now()) {
			continue
		}
		if rec == nil {
			var ok bool
			if rec, ok = h.newRecord(e); !ok {
				return
			}
		}
		s.seq++
		if !lossy(rec.typ) {
			s.buffer = append(s.buffer, buffered{s.seq, rec})
			h.trimLocked(s)
		}
		for c := range s.conns {
			if topic, ok := c.match(rec.topics); ok && visible(c.principal, rec.libraryID) {
				c.enqueueLocked(frame{seq: s.seq, topic: topic, rec: rec})
			}
		}
	}
}

// wants reports whether a connection of the stream, or one that has just gone,
// is subscribed to one of the topics, and the user may still be.
func (s *stream) wants(topics []string, now time.Time) bool {
	for _, t := range topics {
		for c := range s.conns {
			if c.topics[t] {
				return true
			}
		}
		if until, ok := s.retained[t]; ok && now.Before(until) {
			if _, err := checkTopic(s.principal, t); err == nil {
				return true
			}
		}
	}
	return false
}

func (h *Hub) trimLocked(s *stream) {
	oldest := h.now().Add(-h.opts.ReplayAge)
	n := max(0, len(s.buffer)-h.opts.ReplayEvents)
	for n < len(s.buffer) && s.buffer[n].rec.time.Before(oldest) {
		n++
	}
	if n > 0 {
		s.floor = s.buffer[n-1].seq
		clear(s.buffer[:n])
		s.buffer = s.buffer[n:]
	}
}

// sweepLocked forgets the streams of users who have been away too long.
func (h *Hub) sweepLocked() {
	now := h.now()
	for userID, s := range h.streams {
		for t, until := range s.retained {
			if !now.Before(until) {
				delete(s.retained, t)
			}
		}
		if len(s.conns) == 0 && len(s.retained) == 0 {
			delete(h.streams, userID)
		}
	}
}

func (h *Hub) streamLocked(p *auth.Principal) *stream {
	s := h.streams[p.UserID]
	if s == nil {
		// Time-based, so that a sequence from before a restart, or from a
		// forgotten stream, is recognisably too old.
		start := h.now().UnixMicro()
		s = &stream{seq: start, floor: start, conns: map[*conn]struct{}{}, retained: map[string]time.Time{}}
		h.streams[p.UserID] = s
	}
	s.principal = p
	return s
}

// PrincipalChanged looks again at the connections of a user, or of everyone if
// userID is "": one whose credential is gone is closed, and one that has lost a
// permission is unsubscribed from what it may no longer see.
func (h *Hub) PrincipalChanged(userID string) {
	if h == nil || h.opts.Revalidate == nil {
		return
	}
	h.mu.Lock()
	var conns []*conn
	for id, s := range h.streams {
		if userID != "" && id != userID {
			continue
		}
		for c := range s.conns {
			conns = append(conns, c)
		}
		// Nothing more is buffered for someone who is away, as their
		// permissions are not known.
		if len(s.conns) == 0 {
			delete(h.streams, id)
		}
	}
	h.mu.Unlock()
	for _, c := range conns {
		h.revalidate(context.Background(), c)
	}
}

// Shutdown warns every connection that the server is stopping and closes it.
// It waits for them until ctx ends. Publish does nothing afterwards.
func (h *Hub) Shutdown(ctx context.Context) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if !h.closed {
		h.closed = true
		for _, c := range h.lossy {
			c.timer.Stop()
		}
		for _, s := range h.streams {
			for c := range s.conns {
				s.seq++
				c.enqueueLocked(frame{seq: s.seq, topic: TopicSystem, rec: &record{time: h.now(), typ: fractalv1.Event_SERVER_SHUTDOWN}})
				c.closeLocked(statusGoingAway, "server shutting down")
			}
		}
	}
	h.mu.Unlock()
	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Connections is how many sockets are connected.
func (h *Hub) Connections() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.conns
}
