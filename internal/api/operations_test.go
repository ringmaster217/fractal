package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
)

type (
	warmMeta = fractalv1.WarmImageCacheMetadata
	warmResp = fractalv1.WarmImageCacheResponse
)

// opSteps drives a test operation: it reports each step it reaches and waits
// to be told to go on. A cancel ends it early.
type opSteps struct {
	reached chan int32
	next    chan struct{}
}

func (e *authEnv) startOp(owner string, total int32) (id string, steps *opSteps) {
	e.t.Helper()
	steps = &opSteps{reached: make(chan int32, 10), next: make(chan struct{})}
	e.t.Cleanup(func() {
		// Frees a function still waiting, before the runner closes.
		close(steps.next)
	})
	op, err := operation.Start(e.t.Context(), e.ops, owner, &warmMeta{TotalCount: total},
		func(ctx context.Context, o *operation.Op[*warmMeta]) (*warmResp, error) {
			for i := int32(1); i <= total; i++ {
				select {
				case <-steps.next:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				o.Update(func(m *warmMeta) { m.CachedCount = i })
				steps.reached <- i
			}
			return &warmResp{CachedCount: total}, nil
		})
	if err != nil {
		e.t.Fatal(err)
	}
	return op.Id, steps
}

// advance lets the operation do one step and waits for it.
func (s *opSteps) advance(t *testing.T) {
	t.Helper()
	select {
	case s.next <- struct{}{}:
	case <-time.After(5 * time.Second):
		t.Fatal("the operation did not take a step")
	}
	select {
	case <-s.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the operation did not report a step")
	}
}

func (e *authEnv) wait(id string) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 5*time.Second)
	defer cancel()
	if err := e.ops.Wait(ctx, id); err != nil {
		e.t.Fatal(err)
	}
}

func (e *authEnv) operation(token, id string) *fractalv1.Operation {
	e.t.Helper()
	return decode(e, e.get("/v1/operations/"+id, token), &fractalv1.Operation{})
}

func (e *authEnv) listOperations(token, query string) *fractalv1.ListOperationsResponse {
	e.t.Helper()
	return decode(e, e.get("/v1/operations"+query, token), &fractalv1.ListOperationsResponse{})
}

func ids(ops []*fractalv1.Operation) []string {
	var out []string
	for _, o := range ops {
		out = append(out, o.Id)
	}
	return out
}

func TestOperationsDoneWhen(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.member.AccessToken

	// Followed.
	followed, steps := e.startOp(w.memberUser.Id, 2)
	o := e.operation(tok, followed)
	if o.Done || o.Metadata.TypeUrl != "type.googleapis.com/fractal.v1.WarmImageCacheMetadata" {
		t.Fatalf("started: %v", o)
	}
	steps.advance(t)
	m := &warmMeta{}
	if o = e.operation(tok, followed); o.Done || o.Metadata.UnmarshalTo(m) != nil || m.CachedCount != 1 || m.TotalCount != 2 {
		t.Errorf("progress: %v", o)
	}
	steps.advance(t)
	e.wait(followed)
	o = e.operation(tok, followed)
	got := &warmResp{}
	if !o.Done || o.GetError() != nil || o.GetResponse().UnmarshalTo(got) != nil || got.CachedCount != 2 {
		t.Errorf("done: %v", o)
	}
	// The JSON carries the type of the metadata and the response.
	var raw struct {
		Metadata map[string]any
		Response map[string]any
		Done     bool
	}
	if err := json.Unmarshal(e.get("/v1/operations/"+followed, tok).Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if raw.Metadata["@type"] != "type.googleapis.com/fractal.v1.WarmImageCacheMetadata" ||
		raw.Response["@type"] != "type.googleapis.com/fractal.v1.WarmImageCacheResponse" || !raw.Done {
		t.Errorf("json %v", raw)
	}

	// Cancelled.
	e.clock.Advance(time.Second)
	cancelled, _ := e.startOp(w.memberUser.Id, 5)
	e.status(e.post("/v1/operations/"+cancelled+":cancel", tok, `{}`), 200)
	e.wait(cancelled)
	o = e.operation(tok, cancelled)
	if !o.Done || o.GetError().GetCode() != 1 {
		t.Errorf("cancelled: %v", o)
	}
	// Cancelling again is fine, and with no body.
	e.status(e.post("/v1/operations/"+cancelled+":cancel", tok, ""), 200)

	// Listed, newest first.
	list := e.listOperations(tok, "")
	if want := []string{cancelled, followed}; strings.Join(ids(list.Operations), ",") != strings.Join(want, ",") || list.GetTotalSize() != 2 {
		t.Errorf("list %v, total %d", ids(list.Operations), list.GetTotalSize())
	}
	if l := e.listOperations(tok, "?filter=done%20%3D%20false"); len(l.Operations) != 0 || l.GetTotalSize() != 0 {
		t.Errorf("done = false: %v", l)
	}
	if l := e.listOperations(tok, "?filter=done%20%3D%20true&pageSize=1"); len(l.Operations) != 1 || l.NextPageToken == "" || l.GetTotalSize() != 2 {
		t.Errorf("done = true, page 1: %v", l)
	} else if next := e.listOperations(tok, "?filter=done%20%3D%20true&pageSize=1&pageToken="+l.NextPageToken); len(next.Operations) != 1 || next.Operations[0].Id != followed || next.NextPageToken != "" {
		t.Errorf("page 2: %v", next)
	}

	// Deleted.
	e.status(e.del("/v1/operations/"+followed, tok), 200)
	e.errStatus(e.get("/v1/operations/"+followed, tok), 404, "NOT_FOUND")
	if l := e.listOperations(tok, ""); l.GetTotalSize() != 1 {
		t.Errorf("after delete: %v", l)
	}
}

func TestOperationsVisibility(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	member, admin, owner := w.member.AccessToken, w.admin.AccessToken, w.owner.AccessToken

	// Finished ones, so that delete may be tried too.
	adminOp, _ := e.startOp(w.adminUser.Id, 0)
	serverOp, _ := e.startOp("", 0)
	memberOp, _ := e.startOp(w.memberUser.Id, 0)
	for _, id := range []string{adminOp, serverOp, memberOp} {
		e.wait(id)
	}
	// A running one, to see that a cancel does not reach it.
	running, _ := e.startOp(w.adminUser.Id, 3)

	for _, id := range []string{adminOp, serverOp, running} {
		e.errStatus(e.get("/v1/operations/"+id, member), 404, "NOT_FOUND")
		e.errStatus(e.post("/v1/operations/"+id+":cancel", member, `{}`), 404, "NOT_FOUND")
		e.errStatus(e.del("/v1/operations/"+id, member), 404, "NOT_FOUND")
	}
	if o := e.operation(admin, running); o.Done {
		t.Errorf("the member's cancel reached it: %v", o)
	}
	if l := e.listOperations(member, ""); strings.Join(ids(l.Operations), ",") != memberOp || l.GetTotalSize() != 1 {
		t.Errorf("member's list: %v", ids(l.Operations))
	}

	// A key acts as its user.
	key := e.createKey(member, `{"displayName":"k"}`)
	if o := e.operation(key.Secret, memberOp); !o.Done {
		t.Errorf("key: %v", o)
	}
	e.errStatus(e.get("/v1/operations/"+adminOp, key.Secret), 404, "NOT_FOUND")
	// A key limited to LIBRARY_READ drops what its owner may hold: here, the
	// administrator's SERVER_MANAGE, so it sees only the administrator's own.
	narrow := e.createKey(admin, `{"displayName":"n","permissions":["LIBRARY_READ"]}`)
	if l := e.listOperations(narrow.Secret, ""); l.GetTotalSize() != 2 {
		t.Errorf("narrow key sees %v", ids(l.Operations))
	}
	e.errStatus(e.get("/v1/operations/"+serverOp, narrow.Secret), 404, "NOT_FOUND")

	// SERVER_MANAGE sees everything, and may cancel and delete.
	if l := e.listOperations(owner, ""); l.GetTotalSize() != 4 {
		t.Errorf("owner's list: %v", ids(l.Operations))
	}
	e.status(e.post("/v1/operations/"+running+":cancel", owner, `{}`), 200)
	e.wait(running)
	if o := e.operation(owner, running); o.GetError().GetCode() != 1 {
		t.Errorf("cancelled by the owner: %v", o)
	}
	e.status(e.del("/v1/operations/"+adminOp, owner), 200)
	e.status(e.del("/v1/operations/"+serverOp, owner), 200)
	if l := e.listOperations(owner, ""); l.GetTotalSize() != 2 {
		t.Errorf("after deletes: %v", ids(l.Operations))
	}
}

func TestOperationsNotFound(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	for _, tok := range []string{w.member.AccessToken, w.owner.AccessToken} {
		e.errStatus(e.get("/v1/operations/op_nobody", tok), 404, "NOT_FOUND")
		e.errStatus(e.post("/v1/operations/op_nobody:cancel", tok, `{}`), 404, "NOT_FOUND")
		e.errStatus(e.del("/v1/operations/op_nobody", tok), 404, "NOT_FOUND")
	}
}

func TestOperationsInvalid(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.member.AccessToken
	id, _ := e.startOp(w.memberUser.Id, 1)

	e.errStatus(e.get("/v1/operations?filter=done%20%3D", tok), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get("/v1/operations?filter=bogus%20%3D%201", tok), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get("/v1/operations?pageSize=-1", tok), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get("/v1/operations?orderBy=done", tok), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get("/v1/operations/"+id+"?bogus=1", tok), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post("/v1/operations/"+id+":cancel", tok, `{"bogus":1}`), 400, "INVALID_ARGUMENT")

	// A token is for the list it came from.
	e.startOp(w.memberUser.Id, 1)
	page := e.listOperations(tok, "?pageSize=1")
	if page.NextPageToken == "" {
		t.Fatal("no next page")
	}
	e.errStatus(e.get("/v1/operations?filter=done%20%3D%20false&pageSize=1&pageToken="+page.NextPageToken, tok), 400, "INVALID_ARGUMENT")

	// An operation that has not finished is not deleted.
	r := e.del("/v1/operations/"+id, tok)
	e.errStatus(r, 400, "FAILED_PRECONDITION")
	if !strings.Contains(r.body(), "OPERATION_NOT_DONE") {
		t.Errorf("no violation: %s", r.body())
	}
	if o := e.operation(tok, id); o.Done {
		t.Errorf("deleted or ended: %v", o)
	}
}

func TestOperationsUnauthenticated(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	for _, c := range [][2]string{
		{"GET", "/v1/operations"},
		{"GET", "/v1/operations/op_x"},
		{"POST", "/v1/operations/op_x:cancel"},
		{"DELETE", "/v1/operations/op_x"},
	} {
		e.errStatus(e.do(c[0], c[1], "", "", ""), 401, "UNAUTHENTICATED")
		e.errStatus(e.do(c[0], c[1], "nonsense", "", ""), 401, "UNAUTHENTICATED")
	}
}
