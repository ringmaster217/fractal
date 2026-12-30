package events

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	statusGoingAway = websocket.StatusGoingAway
	writeTimeout    = 10 * time.Second
	// maxFrame is the largest client frame accepted.
	maxFrame = 64 << 10
)

// The reasons of an EVENTS_DROPPED frame.
const (
	ReasonSequenceExpired = "SEQUENCE_EXPIRED"
	ReasonBackpressure    = "BACKPRESSURE"
)

type frame struct {
	seq   int64
	topic string
	rec   *record
}

// wireFrame is the JSON of a server frame (the Event message), with the payload
// already encoded.
type wireFrame struct {
	Sequence     string          `json:"sequence"`
	Time         string          `json:"time"`
	Topic        string          `json:"topic,omitempty"`
	Type         string          `json:"type"`
	ResourceType string          `json:"resourceType,omitempty"`
	ResourceID   string          `json:"resourceId,omitempty"`
	Payload      json.RawMessage `json:"payload,omitempty"`
}

func (f frame) encode() ([]byte, error) {
	return json.Marshal(wireFrame{
		Sequence:     strconv.FormatInt(f.seq, 10),
		Time:         f.rec.time.UTC().Format("2006-01-02T15:04:05.000Z07:00"),
		Topic:        f.topic,
		Type:         f.rec.typ.String(),
		ResourceType: f.rec.resourceType,
		ResourceID:   f.rec.resourceID,
		Payload:      f.rec.payload,
	})
}

// conn is one WebSocket. Its fields are guarded by Hub.mu.
type conn struct {
	hub       *Hub
	stream    *stream
	principal *auth.Principal
	topics    map[string]bool
	queue     []frame
	signal    chan struct{} // there is something to write, or to close
	closing   bool
	code      websocket.StatusCode
	reason    string
}

// match returns the first of an event's topics that c subscribes to.
func (c *conn) match(topics []string) (string, bool) {
	for _, t := range topics {
		if c.topics[t] {
			return t, true
		}
	}
	return "", false
}

func (c *conn) wake() {
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// enqueueLocked adds a frame to what waits to be sent. When the queue is full,
// lossy frames go first; if it is still full the client is too slow to follow,
// and is told so and disconnected.
func (c *conn) enqueueLocked(f frame) {
	if c.closing {
		return
	}
	if len(c.queue) >= c.hub.opts.SendQueue {
		c.queue = slices.DeleteFunc(c.queue, func(q frame) bool { return lossy(q.rec.typ) })
		if len(c.queue) >= c.hub.opts.SendQueue {
			if lossy(f.rec.typ) {
				return
			}
			clear(c.queue)
			c.queue = c.queue[:0]
			c.stream.seq++
			c.queue = append(c.queue, frame{seq: c.stream.seq, topic: TopicSystem, rec: c.hub.droppedRecord(ReasonBackpressure)})
			c.closeLocked(websocket.StatusTryAgainLater, "too slow")
			return
		}
	}
	c.queue = append(c.queue, f)
	c.wake()
}

// closeLocked closes the connection once what is queued has been written.
func (c *conn) closeLocked(code websocket.StatusCode, reason string) {
	if c.closing {
		return
	}
	c.closing, c.code, c.reason = true, code, reason
	c.wake()
}

// control makes a frame of the hub's own, with the next sequence number.
func (c *conn) controlLocked(typ fractalv1.Event_Type, topic string, payload proto.Message) {
	rec := &record{time: c.hub.now(), typ: typ}
	if payload != nil {
		b, err := protojson.Marshal(payload)
		if err != nil {
			c.hub.log.Error("encoding a frame", "type", typ.String(), "error", err)
			return
		}
		rec.payload = b
	}
	c.stream.seq++
	c.enqueueLocked(frame{seq: c.stream.seq, topic: topic, rec: rec})
}

func (h *Hub) droppedRecord(reason string) *record {
	// Cannot fail: the message holds one string.
	payload, _ := protojson.Marshal(&fractalv1.EventsDroppedPayload{Reason: reason})
	return &record{time: h.now(), typ: fractalv1.Event_EVENTS_DROPPED, payload: payload}
}

func (c *conn) errorLocked(requestID string, topics []string, e *apierr.Error) {
	c.controlLocked(fractalv1.Event_ERROR, "", &fractalv1.ErrorPayload{
		RequestId: requestID, Topics: topics,
		Error: &statuspb.Status{Code: int32(e.Code), Message: e.Message},
	})
}

// subscribeLocked subscribes to what the caller may, and answers with an ERROR
// for each topic refused and an ACK for the others.
func (c *conn) subscribeLocked(requestID string, topics []string) {
	var accepted []string
	for _, t := range topics {
		canonical, err := checkTopic(c.principal, t)
		if err == nil && !c.topics[canonical] && len(c.topics) >= maxTopics {
			err = apierr.ResourceExhausted("too many topics")
		}
		if err != nil {
			c.errorLocked(requestID, []string{t}, err)
			continue
		}
		c.topics[canonical] = true
		accepted = append(accepted, canonical)
	}
	if len(accepted) > 0 || len(topics) == 0 {
		c.controlLocked(fractalv1.Event_ACK, "", &fractalv1.AckPayload{RequestId: requestID, Topics: accepted})
	}
}

// ServeOptions is what a subscriber asks for on connecting.
type ServeOptions struct {
	Topics []string
	// LastSequence asks for the reliable events after it; nil asks for none.
	LastSequence *int64
}

// Serve upgrades the request to a WebSocket for p, and returns when the
// connection is over. An error means that there was no upgrade, and that the
// caller should write it; nil means the response is done.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, p *auth.Principal, opts ServeOptions) error {
	if len(opts.Topics) > maxTopics {
		return apierr.InvalidField("topics", "at most %d topics", maxTopics)
	}
	if err := h.reserve(p.UserID); err != nil {
		return err
	}
	defer h.release()

	// The credential is a ticket or a header, never a cookie, so a page on
	// another origin can do nothing that it could not do without the browser.
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil // Accept has answered
	}
	defer func() { _ = ws.CloseNow() }()
	ws.SetReadLimit(maxFrame)

	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	defer cancel()

	c := h.join(ws, p, opts)
	if c == nil {
		_ = ws.Close(statusGoingAway, "server shutting down")
		return nil
	}
	defer h.leave(c)

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.write(ctx, ws)
		cancel()
	}()
	go c.keepalive(ctx, cancel, ws)
	c.read(ctx, ws)
	cancel()
	<-done
	return nil
}

// reserve takes a place among the connections, if there is one.
func (h *Hub) reserve(userID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return apierr.New(code.Code_UNAVAILABLE, "the server is shutting down")
	}
	if h.conns >= h.opts.MaxConnections {
		return apierr.ResourceExhausted("the server has too many event connections")
	}
	if s := h.streams[userID]; s != nil && len(s.conns) >= h.opts.MaxConnectionsPerUser {
		return apierr.ResourceExhausted("you have too many event connections")
	}
	h.conns++
	h.wg.Add(1)
	return nil
}

func (h *Hub) release() {
	h.mu.Lock()
	h.conns--
	h.mu.Unlock()
	h.wg.Done()
}

// join adds a connection: first what it missed, then the answer to its topics.
func (h *Hub) join(ws *websocket.Conn, p *auth.Principal, opts ServeOptions) *conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.sweepLocked()
	s := h.streamLocked(p)
	h.trimLocked(s)
	c := &conn{hub: h, stream: s, principal: p, topics: map[string]bool{}, signal: make(chan struct{}, 1)}

	var subscribe []string
	for _, t := range opts.Topics {
		if canonical, err := checkTopic(p, t); err == nil {
			subscribe = append(subscribe, canonical)
		}
	}
	if opts.LastSequence != nil {
		last := *opts.LastSequence
		if last < s.floor || last > s.seq {
			c.controlLocked(fractalv1.Event_EVENTS_DROPPED, TopicSystem,
				&fractalv1.EventsDroppedPayload{Reason: ReasonSequenceExpired})
		} else {
			for _, t := range subscribe {
				c.topics[t] = true
			}
			for _, b := range s.buffer {
				if b.seq <= last || !visible(p, b.rec.libraryID) {
					continue
				}
				if topic, ok := c.match(b.rec.topics); ok {
					c.enqueueLocked(frame{seq: b.seq, topic: topic, rec: b.rec})
				}
			}
		}
	}
	s.conns[c] = struct{}{}
	if len(opts.Topics) > 0 {
		c.subscribeLocked("", opts.Topics)
	}
	for t := range c.topics {
		delete(s.retained, t)
	}
	return c
}

// leave removes a connection, and keeps its topics for a while so that what
// happens meanwhile can be replayed.
func (h *Hub) leave(c *conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(c.stream.conns, c)
	until := h.now().Add(h.opts.ReplayAge)
	for t := range c.topics {
		c.stream.retained[t] = until
	}
	c.closing = true
	c.queue = nil
}

// write sends the queued frames until the connection is closed.
func (c *conn) write(ctx context.Context, ws *websocket.Conn) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.signal:
		}
		for {
			c.hub.mu.Lock()
			if len(c.queue) == 0 {
				closing, status, reason := c.closing, c.code, c.reason
				c.hub.mu.Unlock()
				if closing {
					_ = ws.Close(status, reason)
					return
				}
				break
			}
			f := c.queue[0]
			c.queue[0] = frame{}
			c.queue = c.queue[1:]
			c.hub.mu.Unlock()

			data, err := f.encode()
			if err != nil {
				c.hub.log.Error("encoding a frame", "type", f.rec.typ.String(), "error", err)
				continue
			}
			writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
			err = ws.Write(writeCtx, websocket.MessageText, data)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

// keepalive sends a HEARTBEAT and a ping at intervals. A client that leaves two
// intervals' pings unanswered is gone.
func (c *conn) keepalive(ctx context.Context, cancel context.CancelFunc, ws *websocket.Conn) {
	ticker := time.NewTicker(c.hub.opts.Heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		c.hub.revalidate(ctx, c)
		c.hub.mu.Lock()
		c.controlLocked(fractalv1.Event_HEARTBEAT, TopicSystem, nil)
		c.hub.mu.Unlock()
		pingCtx, stop := context.WithTimeout(ctx, 2*c.hub.opts.Heartbeat)
		err := ws.Ping(pingCtx)
		stop()
		if err != nil {
			cancel()
			return
		}
	}
}

// revalidate applies the present permissions of the caller of c.
func (h *Hub) revalidate(ctx context.Context, c *conn) {
	if h.opts.Revalidate == nil {
		return
	}
	h.mu.Lock()
	old := c.principal
	h.mu.Unlock()
	p, err := h.opts.Revalidate(ctx, old)

	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		var e *apierr.Error
		switch {
		case errors.As(err, &e) && e.Code == code.Code_UNAUTHENTICATED:
			c.closeLocked(websocket.StatusPolicyViolation, "the credential is no longer valid")
			// Nothing is kept for replay to a credential that has ended.
			clear(c.topics)
		case ctx.Err() == nil:
			h.log.Warn("checking an event connection's permissions", "user", old.UserID, "error", err)
		}
		return
	}
	c.principal, c.stream.principal = p, p
	var lost []string
	for t := range c.topics {
		if _, err := checkTopic(p, t); err != nil {
			delete(c.topics, t)
			delete(c.stream.retained, t)
			lost = append(lost, t)
		}
	}
	if len(lost) > 0 {
		slices.Sort(lost)
		c.errorLocked("", lost, apierr.PermissionDenied("permission was withdrawn"))
	}
}

// read handles client frames until the connection ends.
func (c *conn) read(ctx context.Context, ws *websocket.Conn) {
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			return
		}
		var f fractalv1.ClientFrame
		if typ == websocket.MessageText {
			err = protojson.Unmarshal(data, &f)
		}
		c.hub.mu.Lock()
		switch {
		case typ != websocket.MessageText || err != nil:
			c.errorLocked("", nil, apierr.InvalidArgument("a frame must be a JSON object with action, requestId and topics"))
		case len(f.RequestId) > 128:
			c.errorLocked("", nil, apierr.InvalidField("requestId", "is too long"))
		case len(f.Topics) > maxTopics:
			c.errorLocked(f.RequestId, nil, apierr.InvalidField("topics", "at most %d topics", maxTopics))
		case f.Action == "ping":
			c.controlLocked(fractalv1.Event_ACK, "", &fractalv1.AckPayload{RequestId: f.RequestId})
		case f.Action == "subscribe":
			c.subscribeLocked(f.RequestId, f.Topics)
		case f.Action == "unsubscribe":
			var removed []string
			for _, t := range f.Topics {
				if canonical, err := checkTopic(c.principal, t); err == nil {
					t = canonical
				}
				delete(c.topics, t)
				removed = append(removed, t)
			}
			c.controlLocked(fractalv1.Event_ACK, "", &fractalv1.AckPayload{RequestId: f.RequestId, Topics: removed})
		default:
			c.errorLocked(f.RequestId, f.Topics, apierr.InvalidField("action", "must be subscribe, unsubscribe or ping"))
		}
		c.hub.mu.Unlock()
	}
}
