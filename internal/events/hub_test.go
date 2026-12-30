package events

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func admin(id string) *auth.Principal {
	return &auth.Principal{Plane: auth.PlaneUser, UserID: id, Permissions: auth.AllPermissions()}
}

func deleted(id string) *fractalv1.ResourceDeletedPayload {
	return &fractalv1.ResourceDeletedPayload{Id: id}
}

func queued(h *Hub, c *conn) []frame {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]frame(nil), c.queue...)
	c.queue = nil
	return out
}

func progress(id string) Event {
	return Event{Topics: []string{TranscodeJobTopic("j_1")}, Type: fractalv1.Event_PROGRESS, ResourceID: id, Payload: deleted(id)}
}

func state(id string) Event {
	return Event{Topics: []string{TopicTranscodeTasks, TranscodeJobTopic("j_1")}, Type: fractalv1.Event_RESOURCE_UPDATED, ResourceID: id, Payload: deleted(id)}
}

func TestSlowClientBounded(t *testing.T) {
	h := New(Options{SendQueue: 10, ReplayEvents: 5})
	c := h.join(nil, admin("u_1"), ServeOptions{Topics: []string{TranscodeJobTopic("j_1"), TopicTranscodeTasks}})
	queued(h, c)

	// Progress goes first.
	for i := range 8 {
		h.Publish(progress(string(rune('a' + i))))
	}
	for i := range 6 {
		h.Publish(state(string(rune('A' + i))))
	}
	h.mu.Lock()
	lossyLeft, length := 0, len(c.queue)
	for _, f := range c.queue {
		if lossy(f.rec.typ) {
			lossyLeft++
		}
	}
	closing := c.closing
	h.mu.Unlock()
	if closing || length > 10 || lossyLeft == 8 {
		t.Fatalf("closing %v, %d queued, %d lossy", closing, length, lossyLeft)
	}
	// Then reliable events overflow, and the connection is given up.
	for range 100 {
		h.Publish(state("x"))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !c.closing || c.code != websocket.StatusTryAgainLater || len(c.queue) != 1 || c.queue[0].rec.typ != fractalv1.Event_EVENTS_DROPPED {
		t.Errorf("closing %v %v, queue %d", c.closing, c.code, len(c.queue))
	}
	if len(c.stream.buffer) > 5 {
		t.Errorf("replay buffer holds %d", len(c.stream.buffer))
	}
}

func TestCoalescing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New(Options{})
		c := h.join(nil, admin("u_1"), ServeOptions{Topics: []string{TranscodeJobTopic("j_1")}})
		queued(h, c)

		for range 5 {
			h.Publish(progress("t_a"))
		}
		h.Publish(progress("t_b"))
		if got := len(queued(h, c)); got != 2 {
			t.Fatalf("%d frames at once, want one per task", got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := queued(h, c); len(got) != 1 || got[0].rec.resourceID != "t_a" {
			t.Fatalf("after the interval: %d frames", len(got))
		}
		// A state change discards the progress that was waiting.
		h.Publish(progress("t_a"))
		h.Publish(state("t_a"))
		time.Sleep(3 * time.Second)
		synctest.Wait()
		got := queued(h, c)
		if len(got) != 1 || got[0].rec.typ != fractalv1.Event_RESOURCE_UPDATED || got[0].topic != TranscodeJobTopic("j_1") {
			t.Fatalf("after a state change: %v", got)
		}
		// An update that leaves it true does not.
		h.Publish(progress("t_c"))
		h.Publish(progress("t_c"))
		keeping := state("t_c")
		keeping.KeepsProgress = true
		h.Publish(keeping)
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := queued(h, c); len(got) != 3 {
			t.Fatalf("after an update that keeps progress: %d frames", len(got))
		}

		h.mu.Lock()
		defer h.mu.Unlock()
		if len(h.lossy) != 0 {
			t.Errorf("%d coalescers left", len(h.lossy))
		}
	})
}

func TestReplayWhileAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New(Options{})
		p := admin("u_1")
		c := h.join(nil, p, ServeOptions{Topics: []string{TopicTranscodeTasks}})
		ack := queued(h, c)[0].seq
		h.leave(c)

		h.Publish(state("t_a"))
		h.Publish(Event{Topics: []string{TopicSettings}, Type: fractalv1.Event_RESOURCE_UPDATED})
		c = h.join(nil, p, ServeOptions{Topics: []string{TopicTranscodeTasks}, LastSequence: &ack})
		got := queued(h, c)
		if len(got) != 2 || got[0].rec.resourceID != "t_a" || got[1].rec.typ != fractalv1.Event_ACK {
			t.Fatalf("replay %+v", got)
		}
		h.leave(c)

		// Past the replay age, the sequence has expired.
		time.Sleep(DefaultReplayAge + time.Second)
		h.Publish(state("t_b"))
		c = h.join(nil, p, ServeOptions{Topics: []string{TopicTranscodeTasks}, LastSequence: &ack})
		if got := queued(h, c); got[0].rec.typ != fractalv1.Event_EVENTS_DROPPED {
			t.Fatalf("after the replay age: %v", got[0].rec.typ)
		}
	})
}

func TestLibraryVisibility(t *testing.T) {
	h := New(Options{})
	limited := &auth.Principal{Plane: auth.PlaneUser, UserID: "u_2", Permissions: auth.AllPermissions(), LibraryIDs: []string{"films"}}
	c := h.join(nil, limited, ServeOptions{Topics: []string{TopicCatalog}})
	queued(h, c)
	h.Publish(Event{Topics: []string{TopicCatalog}, Type: fractalv1.Event_RESOURCE_UPDATED, ResourceID: "a", LibraryID: "home-videos"})
	h.Publish(Event{Topics: []string{TopicCatalog}, Type: fractalv1.Event_RESOURCE_UPDATED, ResourceID: "b", LibraryID: "films"})
	if got := queued(h, c); len(got) != 1 || got[0].rec.resourceID != "b" {
		t.Errorf("got %d frames", len(got))
	}
}

func TestTicketExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := New(Options{})
		secret, expires, err := h.CreateTicket(admin("u_1"))
		if err != nil || !expires.Equal(time.Now().Add(time.Minute)) {
			t.Fatal(expires, err)
		}
		time.Sleep(time.Minute)
		if _, err := h.RedeemTicket(secret); err == nil {
			t.Error("an expired ticket was accepted")
		}
		for range maxTickets {
			if _, _, err := h.CreateTicket(admin("u_1")); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := h.CreateTicket(admin("u_1")); err == nil {
			t.Error("no limit on unused tickets")
		}
		if _, _, err := h.CreateTicket(admin("u_2")); err != nil {
			t.Error(err)
		}
	})
}
