package operation

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

type (
	meta = fractalv1.WarmImageCacheMetadata
	resp = fractalv1.WarmImageCacheResponse
	op   = Op[*meta]
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newClock() *clock { return &clock{t: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)} }

// env is a database with a runner on it.
type env struct {
	t     *testing.T
	db    *store.DB
	clock *clock
	r     *Runner
}

// newEnv opens a runner. Functions blocked on release are freed by a cleanup
// registered before the runner's Close, so it runs after it (cleanups run last
// in, first out) and before the database closes.
func newEnv(t *testing.T, opts Options) *env {
	t.Helper()
	db := storetest.Open(t)
	e := &env{t: t, db: db, clock: newClock()}
	opts.Now = e.clock.Now
	if opts.ProgressInterval == 0 {
		opts.ProgressInterval = -1
	}
	e.r = e.runner(db, opts)
	if err := e.r.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	return e
}

// runner makes a runner that is closed when the test ends. The context of Close
// is not t.Context(): that is already cancelled when cleanups run.
func (e *env) runner(db *store.DB, opts Options) *Runner {
	r := New(db, opts)
	e.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.Close(ctx); err != nil {
			e.t.Error(err)
		}
	})
	return r
}

func (e *env) user(id string) string {
	e.t.Helper()
	e.exec(`INSERT INTO users (id, username, username_key, password_hash, role, password_update_time, create_time, update_time)
		VALUES (?, ?, ?, 'x', 3, 0, 0, 0)`, id, id, id)
	return id
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	err := e.db.Write(e.t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(e.t.Context(), query, args...)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

var all = Scope{All: true}

func (e *env) get(id string) *fractalv1.Operation {
	e.t.Helper()
	o, err := e.r.Get(e.t.Context(), all, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return o
}

// finished waits for the operation to end and returns it.
func (e *env) finished(id string) *fractalv1.Operation {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 10*time.Second)
	defer cancel()
	if err := e.r.Wait(ctx, id); err != nil {
		e.t.Fatalf("waiting for %s: %v", id, err)
	}
	return e.get(id)
}

func (e *env) start(owner string, fn Func[*meta, *resp]) string {
	e.t.Helper()
	o, err := Start(e.t.Context(), e.r, owner, &meta{}, fn)
	if err != nil {
		e.t.Fatal(err)
	}
	return o.Id
}

func okFn(*testing.T) Func[*meta, *resp] {
	return func(context.Context, *op) (*resp, error) { return &resp{}, nil }
}

// blocker is a function that reports that it started and waits to be released
// or cancelled.
type blocker struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	ctxErr  atomic.Value // error seen when it stopped
}

func (b *blocker) free() { b.once.Do(func() { close(b.release) }) }

func newBlocker(t *testing.T) *blocker {
	b := &blocker{started: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(b.free)
	return b
}

func (b *blocker) fn(result *resp) Func[*meta, *resp] {
	return func(ctx context.Context, _ *op) (*resp, error) {
		close(b.started)
		select {
		case <-b.release:
			return result, nil
		case <-ctx.Done():
			b.ctxErr.Store(ctx.Err())
			return nil, ctx.Err()
		}
	}
}

func recv[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func metaOf(t *testing.T, o *fractalv1.Operation) *meta {
	t.Helper()
	m := &meta{}
	if err := o.Metadata.UnmarshalTo(m); err != nil {
		t.Fatal(err)
	}
	return m
}

func errCode(o *fractalv1.Operation) code.Code {
	if o.GetError() == nil {
		return -1
	}
	return code.Code(o.GetError().Code)
}

func TestFollow(t *testing.T) {
	e := newEnv(t, Options{})
	updated := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	started, err := Start(t.Context(), e.r, "", &meta{TotalCount: 3}, func(ctx context.Context, o *op) (*resp, error) {
		o.Update(func(m *meta) { m.CachedCount = 1 })
		close(updated)
		<-release
		o.Update(func(m *meta) { m.CachedCount = 3 })
		return &resp{CachedCount: 3, FailedCount: 0}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if started.Done || started.Result != nil || metaOf(t, started).TotalCount != 3 {
		t.Errorf("started: %v", started)
	}
	recv(t, updated)
	running := e.get(started.Id)
	if m := metaOf(t, running); running.Done || m.TotalCount != 3 || m.CachedCount != 1 {
		t.Errorf("running: %v", running)
	}
	close(release)
	done := e.finished(started.Id)
	if !done.Done || done.GetError() != nil {
		t.Fatalf("done: %v", done)
	}
	if m := metaOf(t, done); m.CachedCount != 3 {
		t.Errorf("metadata %v", m)
	}
	got := &resp{}
	if err := done.GetResponse().UnmarshalTo(got); err != nil || got.CachedCount != 3 {
		t.Errorf("response %v, %v", done.GetResponse(), err)
	}
}

func TestCancelRunning(t *testing.T) {
	e := newEnv(t, Options{})
	b := newBlocker(t)
	id := e.start("", b.fn(&resp{}))
	recv(t, b.started)
	if err := e.r.Cancel(t.Context(), all, id); err != nil {
		t.Fatal(err)
	}
	o := e.finished(id)
	if !o.Done || errCode(o) != code.Code_CANCELLED {
		t.Errorf("operation %v", o)
	}
	if err, _ := b.ctxErr.Load().(error); err == nil {
		t.Error("the function did not see its context end")
	}
}

func TestCancelQueued(t *testing.T) {
	e := newEnv(t, Options{MaxConcurrent: 1})
	a := newBlocker(t)
	idA := e.start("", a.fn(&resp{}))
	recv(t, a.started)

	var ran atomic.Int32
	queued := func(context.Context, *op) (*resp, error) {
		ran.Add(1)
		return &resp{}, nil
	}
	idB, idC := e.start("", queued), e.start("", queued)
	if o := e.get(idB); o.Done {
		t.Fatalf("B is %v, want queued", o)
	}

	if err := e.r.Cancel(t.Context(), all, idB); err != nil {
		t.Fatal(err)
	}
	// At once, while A still holds the only slot.
	if o := e.get(idB); !o.Done || errCode(o) != code.Code_CANCELLED {
		t.Errorf("B: %v", o)
	}
	if e.get(idA).Done {
		t.Error("A ended")
	}
	a.free()
	if o := e.finished(idC); o.GetError() != nil {
		t.Errorf("C: %v", o)
	}
	e.finished(idA)
	if n := ran.Load(); n != 1 {
		t.Errorf("%d queued functions ran, want only C's", n)
	}
	if o := e.get(idB); errCode(o) != code.Code_CANCELLED {
		t.Errorf("B after: %v", o)
	}
}

// A function that finishes in spite of the cancel keeps its result.
func TestCancelFinishWins(t *testing.T) {
	e := newEnv(t, Options{})
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	id := e.start("", func(context.Context, *op) (*resp, error) {
		close(started)
		<-release // ignores its context
		return &resp{CachedCount: 7}, nil
	})
	recv(t, started)
	if err := e.r.Cancel(t.Context(), all, id); err != nil {
		t.Fatal(err)
	}
	if e.get(id).Done {
		t.Fatal("ended before the function returned")
	}
	release <- struct{}{}
	o := e.finished(id)
	got := &resp{}
	if o.GetError() != nil || o.GetResponse().UnmarshalTo(got) != nil || got.CachedCount != 7 {
		t.Errorf("operation %v", o)
	}
}

func TestCancelDone(t *testing.T) {
	e := newEnv(t, Options{})
	id := e.start("", okFn(t))
	before := e.finished(id)
	var updated int64
	read := func() {
		err := e.db.Reader().QueryRowContext(t.Context(), "SELECT update_time FROM operations WHERE id = ?", id).Scan(&updated)
		if err != nil {
			t.Fatal(err)
		}
	}
	read()
	was := updated
	e.clock.Advance(time.Minute)
	if err := e.r.Cancel(t.Context(), all, id); err != nil {
		t.Fatal(err)
	}
	read()
	if !proto.Equal(before, e.get(id)) || updated != was {
		t.Errorf("a cancel changed a finished operation: %v", e.get(id))
	}
}

func TestConcurrencyLimit(t *testing.T) {
	e := newEnv(t, Options{MaxConcurrent: 2})
	var inFlight, highest atomic.Int32
	started := make(chan struct{}, 10)
	proceed := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(proceed) }) })
	fn := func(context.Context, *op) (*resp, error) {
		n := inFlight.Add(1)
		for {
			h := highest.Load()
			if n <= h || highest.CompareAndSwap(h, n) {
				break
			}
		}
		started <- struct{}{}
		<-proceed
		inFlight.Add(-1)
		return &resp{}, nil
	}
	ids := make([]string, 10)
	for i := range ids {
		ids[i] = e.start("", fn)
	}
	recv(t, started)
	recv(t, started)
	for _, id := range ids[2:] {
		if e.get(id).Done {
			t.Errorf("%s finished while the limit is reached", id)
		}
	}
	once.Do(func() { close(proceed) })
	for _, id := range ids {
		if o := e.finished(id); o.GetError() != nil {
			t.Errorf("%s: %v", id, o)
		}
	}
	if h := highest.Load(); h != 2 {
		t.Errorf("at most %d ran at once, want exactly 2", h)
	}
}

func TestStartOrder(t *testing.T) {
	for range 20 {
		e := newEnv(t, Options{MaxConcurrent: 1})
		a := newBlocker(t)
		e.start("", a.fn(&resp{}))
		recv(t, a.started)
		var mu sync.Mutex
		var order []string
		named := func(name string) Func[*meta, *resp] {
			return func(context.Context, *op) (*resp, error) {
				mu.Lock()
				defer mu.Unlock()
				order = append(order, name)
				return &resp{}, nil
			}
		}
		ids := []string{e.start("", named("B")), e.start("", named("C")), e.start("", named("D"))}
		a.free()
		e.finished(ids[2])
		mu.Lock()
		got := slices.Clone(order)
		mu.Unlock()
		if !slices.Equal(got, []string{"B", "C", "D"}) {
			t.Fatalf("order %v", got)
		}
	}
}

func TestErrors(t *testing.T) {
	e := newEnv(t, Options{MaxConcurrent: 1})
	fail := func(err error) Func[*meta, *resp] {
		return func(context.Context, *op) (*resp, error) { return nil, err }
	}
	violation := &errdetails.PreconditionFailure_Violation{Type: "X", Subject: "s", Description: "d"}
	o := e.finished(e.start("", fail(apierr.FailedPrecondition("not now", violation))))
	if errCode(o) != code.Code_FAILED_PRECONDITION || o.GetError().Message != "not now" || len(o.GetError().Details) != 1 {
		t.Fatalf("api error: %v", o)
	}
	pf := &errdetails.PreconditionFailure{}
	if err := o.GetError().Details[0].UnmarshalTo(pf); err != nil || len(pf.Violations) != 1 || pf.Violations[0].Type != "X" {
		t.Errorf("detail %v, %v", pf, err)
	}

	o = e.finished(e.start("", fail(errors.New("secret path /etc/x"))))
	if errCode(o) != code.Code_INTERNAL || o.GetError().Message != "internal error" || len(o.GetError().Details) != 0 {
		t.Errorf("plain error: %v", o)
	}
	var raw []byte
	err := e.db.Reader().QueryRowContext(t.Context(), "SELECT error FROM operations WHERE id = ?", o.Id).Scan(&raw)
	if err != nil || strings.Contains(string(raw), "secret") {
		t.Errorf("the cause was stored: %q, %v", raw, err)
	}

	o = e.finished(e.start("", func(context.Context, *op) (*resp, error) { panic("boom") }))
	if errCode(o) != code.Code_INTERNAL || o.GetError().Message != "internal error" {
		t.Errorf("panic: %v", o)
	}
	// The slot was released.
	if o := e.finished(e.start("", okFn(t))); o.GetError() != nil {
		t.Errorf("after the panic: %v", o)
	}
}

func TestNilResponse(t *testing.T) {
	e := newEnv(t, Options{})
	o := e.finished(e.start("", func(context.Context, *op) (*resp, error) { return nil, nil }))
	if o.GetResponse() == nil || !o.GetResponse().MessageIs(&emptypb.Empty{}) {
		t.Errorf("response %v", o)
	}
}

func TestProgressThrottle(t *testing.T) {
	stored := func(e *env, id string) int32 {
		return metaOf(t, e.get(id)).CachedCount
	}
	t.Run("long interval", func(t *testing.T) {
		e := newEnv(t, Options{ProgressInterval: time.Hour})
		step, release := make(chan struct{}), make(chan struct{})
		t.Cleanup(func() { close(release) })
		id := e.start("", func(_ context.Context, o *op) (*resp, error) {
			o.Update(func(m *meta) { m.CachedCount = 1 })
			step <- struct{}{}
			o.Update(func(m *meta) { m.CachedCount = 2 })
			step <- struct{}{}
			<-release
			o.Update(func(m *meta) { m.CachedCount = 3 })
			return &resp{}, nil
		})
		recv(t, step)
		if n := stored(e, id); n != 1 {
			t.Errorf("first update: stored %d, want 1 (written at once)", n)
		}
		recv(t, step)
		if n := stored(e, id); n != 1 {
			t.Errorf("second update: stored %d, want 1 (throttled)", n)
		}
		release <- struct{}{}
		e.finished(id)
		if n := stored(e, id); n != 3 {
			t.Errorf("finished: stored %d, want the newest, 3", n)
		}
	})
	t.Run("trailing write", func(t *testing.T) {
		e := newEnv(t, Options{ProgressInterval: 20 * time.Millisecond})
		step, release := make(chan struct{}), make(chan struct{})
		t.Cleanup(func() { close(release) })
		id := e.start("", func(_ context.Context, o *op) (*resp, error) {
			o.Update(func(m *meta) { m.CachedCount = 1 })
			o.Update(func(m *meta) { m.CachedCount = 2 })
			close(step)
			<-release
			return &resp{}, nil
		})
		recv(t, step)
		eventually(t, "the trailing write", func() bool { return stored(e, id) == 2 })
		if e.get(id).Done {
			t.Error("finished")
		}
	})
	t.Run("many updates", func(t *testing.T) {
		e := newEnv(t, Options{ProgressInterval: time.Millisecond})
		id := e.start("", func(_ context.Context, o *op) (*resp, error) {
			for i := int32(1); i <= 1000; i++ {
				o.Update(func(m *meta) { m.CachedCount = i })
			}
			return &resp{}, nil
		})
		e.finished(id)
		// A late timer must not bring back an older value.
		time.Sleep(20 * time.Millisecond)
		if n := stored(e, id); n != 1000 {
			t.Errorf("stored %d, want 1000", n)
		}
	})
}

// A process that is gone leaves unfinished rows, which the next one fails.
func TestRestartCrash(t *testing.T) {
	e := newEnv(t, Options{})
	b := newBlocker(t)
	id := e.start("", b.fn(&resp{CachedCount: 1}))
	recv(t, b.started)

	// The second process uses the same database, and the first is not closed.
	r2 := e.runner(e.db, Options{Now: e.clock.Now})
	_, err := Start(t.Context(), r2, "", &meta{}, okFn(t))
	if apierr.From(err).Code != code.Code_UNAVAILABLE {
		t.Errorf("Start before Open: %v", err)
	}
	if err := r2.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	o := e.get(id)
	if !o.Done || errCode(o) != code.Code_ABORTED || o.GetError().Message != InterruptedMessage {
		t.Fatalf("after Open: %v", o)
	}
	// The first process's function now returns: its result is not recorded.
	b.free()
	if err := e.r.Wait(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if after := e.get(id); !proto.Equal(o, after) {
		t.Errorf("a late finish changed the operation: %v", after)
	}
}

func TestCloseInterrupts(t *testing.T) {
	db := storetest.Open(t)
	e := &env{t: t, db: db, clock: newClock()}
	r := New(db, Options{Now: e.clock.Now, ProgressInterval: -1, MaxConcurrent: 2})
	e.r = r
	if err := r.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	honours := newBlocker(t)
	idHonours := e.start("", honours.fn(&resp{}))
	recv(t, honours.started)
	ignoring, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	idIgnores := e.start("", func(context.Context, *op) (*resp, error) {
		close(ignoring)
		<-release
		return &resp{}, nil
	})
	recv(t, ignoring)
	var ran atomic.Bool
	idQueued := e.start("", func(context.Context, *op) (*resp, error) { ran.Store(true); return &resp{}, nil })

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"honours": idHonours, "ignores": idIgnores, "queued": idQueued} {
		if o := e.get(id); !o.Done || errCode(o) != code.Code_ABORTED || o.GetError().Message != InterruptedMessage {
			t.Errorf("%s: %v", name, o)
		}
	}
	if ran.Load() {
		t.Error("the queued function ran")
	}
	// The late result of the one that ignored Close does not overwrite it.
	release <- struct{}{}
	if err := r.Wait(t.Context(), idIgnores); err != nil {
		t.Fatal(err)
	}
	if o := e.get(idIgnores); errCode(o) != code.Code_ABORTED {
		t.Errorf("late result: %v", o)
	}
	_, err := Start(t.Context(), r, "", &meta{}, okFn(t))
	if apierr.From(err).Code != code.Code_UNAVAILABLE {
		t.Errorf("Start after Close: %v", err)
	}
	if err := r.Close(t.Context()); err != nil {
		t.Errorf("second Close: %v", err)
	}
	// Without Open: an unfinished row (another server's, say) is left alone.
	e.exec("INSERT INTO operations (id, metadata, create_time, update_time) VALUES ('op_foreign', x'', 1, 1)")
	never := New(db, Options{})
	if err := never.Close(t.Context()); err != nil {
		t.Errorf("Close without Open: %v", err)
	}
	if err := never.Close(t.Context()); err != nil {
		t.Errorf("second Close without Open: %v", err)
	}
	if o := e.get("op_foreign"); o.Done {
		t.Errorf("Close without Open ended an operation: %v", o)
	}
	if err := never.Open(t.Context()); err == nil {
		t.Error("Open after Close succeeded")
	}
}

func TestScope(t *testing.T) {
	e := newEnv(t, Options{})
	a, b := e.user("u_a"), e.user("u_b")
	idA := e.start(a, okFn(t))
	idServer := e.start("", okFn(t))
	e.finished(idA)
	e.finished(idServer)

	for name, tc := range map[string]struct{ id string }{"other's": {idA}, "the server's": {idServer}} {
		sb := Scope{UserID: b}
		if _, err := e.r.Get(t.Context(), sb, tc.id); apierr.From(err).Code != code.Code_NOT_FOUND {
			t.Errorf("%s Get: %v", name, err)
		}
		if err := e.r.Cancel(t.Context(), sb, tc.id); apierr.From(err).Code != code.Code_NOT_FOUND {
			t.Errorf("%s Cancel: %v", name, err)
		}
		if err := e.r.Delete(t.Context(), sb, tc.id); apierr.From(err).Code != code.Code_NOT_FOUND {
			t.Errorf("%s Delete: %v", name, err)
		}
		if err := e.r.Delete(t.Context(), Scope{UserID: a}, idServer); apierr.From(err).Code != code.Code_NOT_FOUND {
			t.Errorf("%s Delete by the owner of another: %v", name, err)
		}
	}
	if o, err := e.r.Get(t.Context(), Scope{UserID: a}, idA); err != nil || o.Id != idA {
		t.Errorf("own: %v, %v", o, err)
	}
	// Nothing was deleted.
	rows, _, total, err := e.r.List(t.Context(), all, "", filter.Cursor{}, 10)
	if err != nil || total != 2 || len(rows) != 2 {
		t.Errorf("all: %d, %v", total, err)
	}
	rows, _, total, err = e.r.List(t.Context(), Scope{UserID: b}, "", filter.Cursor{}, 10)
	if err != nil || total != 0 || len(rows) != 0 {
		t.Errorf("b's list: %d, %v", total, err)
	}
	rows, _, total, err = e.r.List(t.Context(), Scope{UserID: a}, "", filter.Cursor{}, 10)
	if err != nil || total != 1 || rows[0].Id != idA {
		t.Errorf("a's list: %d, %v", total, err)
	}
}

func TestList(t *testing.T) {
	e := newEnv(t, Options{})
	b := newBlocker(t)
	var ids []string
	for range 4 {
		ids = append(ids, e.start("", okFn(t)))
		e.finished(ids[len(ids)-1])
		e.clock.Advance(time.Second)
	}
	running := e.start("", b.fn(&resp{}))
	recv(t, b.started)
	// The same time as the last: ties are broken by ID.
	tie := e.start("", okFn(t))
	e.finished(tie)

	list := func(expr string, size int, after filter.Cursor) ([]*fractalv1.Operation, *filter.Cursor, int) {
		rows, next, total, err := e.r.List(t.Context(), all, expr, after, size)
		if err != nil {
			t.Fatalf("List(%q): %v", expr, err)
		}
		return rows, next, total
	}
	rows, _, total := list("", 50, filter.Cursor{})
	if total != 6 || len(rows) != 6 {
		t.Fatalf("%d rows, total %d", len(rows), total)
	}
	// Newest first: the last two share a time and go by ID.
	wantTail := []string{ids[3], ids[2], ids[1], ids[0]}
	var got []string
	for _, o := range rows[2:] {
		got = append(got, o.Id)
	}
	if !slices.Equal(got, wantTail) {
		t.Errorf("order %v, want %v", got, wantTail)
	}
	if first, second := rows[0].Id, rows[1].Id; first > second {
		t.Errorf("tie not by ID: %s, %s", first, second)
	}
	if _, _, n := list("done = false", 50, filter.Cursor{}); n != 1 {
		t.Errorf("done = false: %d", n)
	}
	if r, _, n := list("done = true", 50, filter.Cursor{}); n != 5 || len(r) != 5 {
		t.Errorf("done = true: %d", n)
	}
	_, _, _, err := e.r.List(t.Context(), all, `createTime > "2026-01-01T00:00:00Z"`, filter.Cursor{}, 10)
	if apierr.From(err).Code != code.Code_INVALID_ARGUMENT {
		t.Errorf("createTime filter: %v", err)
	}
	_, _, _, err = e.r.List(t.Context(), all, `done =`, filter.Cursor{}, 10)
	if apierr.From(err).Code != code.Code_INVALID_ARGUMENT {
		t.Errorf("bad filter: %v", err)
	}

	// Paging by one, with an insert halfway.
	seen := map[string]bool{}
	var after filter.Cursor
	for page := 0; ; page++ {
		rows, next, _ := list("", 1, after)
		if len(rows) != 1 {
			t.Fatalf("page %d has %d rows", page, len(rows))
		}
		if seen[rows[0].Id] {
			t.Errorf("%s twice", rows[0].Id)
		}
		seen[rows[0].Id] = true
		if page == 1 {
			e.clock.Advance(time.Hour)
			e.start("", okFn(t)) // newer than anything seen: not on a later page
		}
		if next == nil {
			break
		}
		after = *next
	}
	if len(seen) != 6 || !seen[running] {
		t.Errorf("paging saw %d operations", len(seen))
	}
}

func TestDelete(t *testing.T) {
	e := newEnv(t, Options{})
	id := e.start("", okFn(t))
	e.finished(id)
	if err := e.r.Delete(t.Context(), all, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.Get(t.Context(), all, id); apierr.From(err).Code != code.Code_NOT_FOUND {
		t.Errorf("Get after Delete: %v", err)
	}

	b := newBlocker(t)
	running := e.start("", b.fn(&resp{}))
	recv(t, b.started)
	err := e.r.Delete(t.Context(), all, running)
	ae := apierr.From(err)
	if ae.Code != code.Code_FAILED_PRECONDITION || len(ae.Details) != 1 {
		t.Fatalf("Delete of a running operation: %v", err)
	}
	if pf, ok := ae.Details[0].(*errdetails.PreconditionFailure); !ok || pf.Violations[0].Type != "OPERATION_NOT_DONE" || pf.Violations[0].Subject != running {
		t.Errorf("detail %v", ae.Details[0])
	}
	if e.get(running).Done {
		t.Error("the operation was affected")
	}
}

func TestRetention(t *testing.T) {
	db := storetest.Open(t)
	e := &env{t: t, db: db, clock: newClock()}
	insert := func(id string, done bool, ended time.Duration) {
		now := e.clock.Now()
		md, err := anypb.New(&meta{})
		if err != nil {
			t.Fatal(err)
		}
		blob, _ := proto.Marshal(md)
		if done {
			rb, _ := proto.Marshal(md)
			e.exec("INSERT INTO operations (id, metadata, done, response, create_time, update_time, end_time) VALUES (?, ?, 1, ?, ?, ?, ?)",
				id, blob, rb, now.UnixMicro(), now.UnixMicro(), now.Add(-ended).UnixMicro())
			return
		}
		e.exec("INSERT INTO operations (id, metadata, create_time, update_time) VALUES (?, ?, ?, ?)",
			id, blob, now.Add(-ended).UnixMicro(), now.Add(-ended).UnixMicro())
	}
	day := 24 * time.Hour
	insert("op_old", true, 8*day)
	insert("op_recent", true, 6*day)
	insert("op_unfinished", false, 30*day)

	e.r = e.runner(db, Options{Now: e.clock.Now})
	if err := e.r.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.r.Get(t.Context(), all, "op_old"); apierr.From(err).Code != code.Code_NOT_FOUND {
		t.Errorf("old: %v", err)
	}
	if o := e.get("op_recent"); !o.Done || o.GetError() != nil {
		t.Errorf("recent: %v", o)
	}
	// Unfinished at the start: failed by the restart sweep, and kept.
	if o := e.get("op_unfinished"); !o.Done || errCode(o) != code.Code_ABORTED {
		t.Errorf("unfinished: %v", o)
	}
}

func TestUserDeleted(t *testing.T) {
	e := newEnv(t, Options{})
	u := e.user("u_gone")
	b := newBlocker(t)
	id := e.start(u, b.fn(&resp{}))
	recv(t, b.started)
	e.exec("DELETE FROM users WHERE id = ?", u)
	if _, err := e.r.Get(t.Context(), Scope{UserID: u}, id); apierr.From(err).Code != code.Code_NOT_FOUND {
		t.Errorf("visible to the deleted user's ID: %v", err)
	}
	b.free()
	if o := e.finished(id); !o.Done || o.GetError() != nil {
		t.Errorf("operation %v", o)
	}
}

func TestStartUnknownOwner(t *testing.T) {
	e := newEnv(t, Options{})
	_, err := Start(t.Context(), e.r, "u_nobody", &meta{}, okFn(t))
	if apierr.From(err).Code != code.Code_NOT_FOUND {
		t.Errorf("Start: %v", err)
	}
}
