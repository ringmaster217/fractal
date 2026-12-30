package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

type wsFrame struct {
	Sequence     string
	Time         string
	Topic        string
	Type         string
	ResourceType string
	ResourceID   string `json:"resourceId"`
	Payload      map[string]any
}

func (f wsFrame) seq() int64 {
	n, _ := strconv.ParseInt(f.Sequence, 10, 64)
	return n
}

type wsClient struct {
	t    *testing.T
	conn *websocket.Conn
}

// subscribe opens a WebSocket; a token is sent as a bearer credential.
func subscribe(t *testing.T, srv *httptest.Server, query, token string) (*wsClient, int) {
	t.Helper()
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	conn, resp, err := websocket.Dial(t.Context(), srv.URL+"/v1/events:subscribe?"+query, &websocket.DialOptions{HTTPHeader: header})
	status := 0
	if resp != nil {
		status = resp.StatusCode
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}
	if err != nil {
		return nil, status
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return &wsClient{t, conn}, status
}

func (c *wsClient) next() wsFrame {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(c.t.Context(), 5*time.Second)
	defer cancel()
	_, data, err := c.conn.Read(ctx)
	if err != nil {
		c.t.Fatalf("reading a frame: %v", err)
	}
	var f wsFrame
	if err := json.Unmarshal(data, &f); err != nil {
		c.t.Fatalf("decoding %s: %v", data, err)
	}
	return f
}

func (c *wsClient) expect(typ, topic string) wsFrame {
	c.t.Helper()
	f := c.next()
	if f.Type != typ || (topic != "" && f.Topic != topic) {
		c.t.Fatalf("got %s on %q %v, want %s on %q", f.Type, f.Topic, f.Payload, typ, topic)
	}
	return f
}

func (c *wsClient) send(frame string) {
	c.t.Helper()
	if err := c.conn.Write(c.t.Context(), websocket.MessageText, []byte(frame)); err != nil {
		c.t.Fatal(err)
	}
}

func (e *authEnv) ticket(token string) string {
	e.t.Helper()
	return decode(e, e.post("/v1/events:createTicket", token, ""), &fractalv1.CreateEventTicketResponse{}).Ticket
}

func TestEventTickets(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	token := e.setup().AccessToken
	srv := httptest.NewServer(e.h)
	defer srv.Close()

	e.errStatus(e.post("/v1/events:createTicket", "", ""), 401, "UNAUTHENTICATED")

	ticket := e.ticket(token)
	if !strings.HasPrefix(ticket, "et_") {
		t.Fatalf("ticket %q", ticket)
	}
	c, status := subscribe(t, srv, "ticket="+ticket+"&topics=settings", "")
	if c == nil {
		t.Fatalf("refused: %d", status)
	}
	c.expect("ACK", "")
	if _, status := subscribe(t, srv, "ticket="+ticket, ""); status != 401 {
		t.Errorf("reused ticket: %d", status)
	}
	old := e.ticket(token)
	e.clock.Advance(61 * time.Second)
	// The clock of the hub is real, so only the redemption rules are checked
	// here; expiry is tested in package events.
	_ = old
	if _, status := subscribe(t, srv, "ticket=et_nonsense", ""); status != 401 {
		t.Errorf("unknown ticket: %d", status)
	}
	if _, status := subscribe(t, srv, "", ""); status != 401 {
		t.Errorf("no credential: %d", status)
	}
	if _, status := subscribe(t, srv, "bogus=1", token); status != 400 {
		t.Errorf("unknown parameter: %d", status)
	}
	if _, status := subscribe(t, srv, "lastSequence=x", token); status != 400 {
		t.Errorf("bad sequence: %d", status)
	}
}

func TestEventsDeliveryAndReplay(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	token := e.setup().AccessToken
	srv := httptest.NewServer(e.h)
	defer srv.Close()

	c, _ := subscribe(t, srv, "topics=settings", token)
	ack := c.expect("ACK", "")
	e.status(e.patch("/v1/settings?updateMask=serverName", token, `{"serverName":"One"}`), 200)
	first := c.expect("RESOURCE_UPDATED", "settings")
	if first.Payload["serverName"] != "One" || first.ResourceType != "Settings" || first.seq() <= ack.seq() {
		t.Errorf("frame %+v", first)
	}
	if _, ok := first.Payload["tmdbApiKey"]; ok {
		t.Error("the frame carries the TMDB key field")
	}
	_ = c.conn.Close(websocket.StatusNormalClosure, "")
	// Until the server has noticed, the event would go to the old connection;
	// either way it must be replayed.
	e.status(e.patch("/v1/settings?updateMask=serverName", token, `{"serverName":"Two"}`), 200)

	c, _ = subscribe(t, srv, "topics=settings&lastSequence="+first.Sequence, token)
	replayed := c.expect("RESOURCE_UPDATED", "settings")
	if replayed.Payload["serverName"] != "Two" || replayed.seq() <= first.seq() {
		t.Errorf("replayed %+v", replayed)
	}
	c.expect("ACK", "")

	for _, last := range []string{"1", "999999999999999999"} {
		c, _ := subscribe(t, srv, "topics=settings&lastSequence="+last, token)
		f := c.expect("EVENTS_DROPPED", "system")
		if f.Payload["reason"] != events.ReasonSequenceExpired {
			t.Errorf("lastSequence %s: %v", last, f.Payload)
		}
		c.expect("ACK", "")
	}
}

func TestEventsFramesAndPermissions(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	token := e.setup().AccessToken
	member := e.createUser(token, "mia", "MEMBER")
	session := e.signInAs("mia")
	srv := httptest.NewServer(e.h)
	defer srv.Close()

	c, _ := subscribe(t, srv, "", session.AccessToken)
	c.send(`{"action":"subscribe","requestId":"r1","topics":["settings","transcodeJobs","system","users/me/watchStates","nonsense","users/u_other/watchStates"]}`)
	refused := map[string]string{}
	for {
		f := c.next()
		if f.Type == "ACK" {
			want := []any{"transcodeJobs", "system", "users/" + member.Id + "/watchStates"}
			if f.Payload["requestId"] != "r1" || fmt.Sprint(f.Payload["topics"]) != fmt.Sprint(want) {
				t.Errorf("ACK %v", f.Payload)
			}
			break
		}
		if f.Type != "ERROR" {
			t.Fatalf("got %s", f.Type)
		}
		refused[f.Payload["topics"].([]any)[0].(string)] = fmt.Sprint(f.Payload["error"].(map[string]any)["code"])
	}
	want := map[string]string{"settings": "7", "nonsense": "3", "users/u_other/watchStates": "7"}
	if fmt.Sprint(refused) != fmt.Sprint(want) {
		t.Errorf("refused %v, want %v", refused, want)
	}
	c.send(`{"action":"ping","requestId":"r2"}`)
	if f := c.expect("ACK", ""); f.Payload["requestId"] != "r2" {
		t.Errorf("ping: %v", f.Payload)
	}
	c.send(`{"action":"unsubscribe","requestId":"r3","topics":["system"]}`)
	c.expect("ACK", "")
	c.send(`{"action":"mutate"}`)
	c.expect("ERROR", "")
	c.send(`not json`)
	c.expect("ERROR", "")

	// A permission taken away unsubscribes the topic.
	e.status(e.patch("/v1/users/"+member.Id+"?updateMask=permissionOverrides", token,
		`{"permissionOverrides":["-TRANSCODE_MANAGE"]}`), 200)
	f := c.expect("ERROR", "")
	if fmt.Sprint(f.Payload["topics"]) != "[transcodeJobs]" {
		t.Errorf("forced unsubscribe: %v", f.Payload)
	}

	// Signing out closes the connection.
	e.status(e.post("/v1/auth:signOut", session.AccessToken, ""), 200)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := c.conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Errorf("after sign-out: %v", err)
	}
}

func TestEventsStorageLocationsAndShutdown(t *testing.T) {
	root := t.TempDir()
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}})
	token := e.setup().AccessToken
	srv := httptest.NewServer(e.h)
	defer srv.Close()

	c, _ := subscribe(t, srv, "topics=storageLocations", token)
	c.expect("ACK", "")
	e.status(e.post("/v1/storageLocations?id=disk", token,
		fmt.Sprintf(`{"displayName":"Disk","path":%q,"enabled":true}`, root)), 200)
	f := c.expect("RESOURCE_CREATED", "storageLocations")
	if f.ResourceID != "disk" || f.Payload["path"] == "" {
		t.Errorf("created %+v", f)
	}
	e.status(e.patch("/v1/storageLocations/disk?updateMask=displayName", token, `{"displayName":"Big"}`), 200)
	c.expect("RESOURCE_UPDATED", "storageLocations")
	e.status(e.del("/v1/storageLocations/disk", token), 200)
	if f := c.expect("RESOURCE_DELETED", "storageLocations"); f.Payload["id"] != "disk" {
		t.Errorf("deleted %v", f.Payload)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.hub.Shutdown(t.Context())
	}()
	c.expect("SERVER_SHUTDOWN", "system")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := c.conn.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Errorf("close: %v", err)
	}
	<-done
	if _, status := subscribe(t, srv, "", token); status != 503 {
		t.Errorf("after shutdown: %d", status)
	}
}

func TestEventConnectionLimit(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	token := e.setup().AccessToken
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	var open []int
	for range events.DefaultMaxConnectionsPerUser + 1 {
		_, status := subscribe(t, srv, "", token)
		open = append(open, status)
	}
	if open[len(open)-1] != 429 || slices.Contains(open[:len(open)-1], 429) {
		t.Errorf("statuses %v", open)
	}
}
