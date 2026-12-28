package auth

import (
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

const lockout = 15 * time.Minute

func testLimiter() (*limiter, *fakeClock) {
	clock := newClock()
	return newLimiter(clock.Now, slog.New(slog.DiscardHandler)), clock
}

func fail(t *testing.T, l *limiter, user, addr string, n int) {
	t.Helper()
	finish, ok := l.begin(user, addr, n, lockout)
	if !ok {
		t.Fatalf("begin(%s, %s) refused", user, addr)
	}
	finish(outcomeFailed)
}

func TestLimiterReservationCounts(t *testing.T) {
	l, _ := testLimiter()
	var finishes []func(outcome)
	for i := range 5 {
		finish, ok := l.begin("u:a", "a:1.1.1.1", 5, lockout)
		if !ok {
			t.Fatalf("attempt %d refused", i)
		}
		finishes = append(finishes, finish)
	}
	// Five are in flight, none has failed yet: the sixth must still be refused.
	if _, ok := l.begin("u:a", "a:1.1.1.1", 5, lockout); ok {
		t.Fatal("a sixth attempt was allowed while five were in flight")
	}
	// Another username from the same address is still fine.
	if finish, ok := l.begin("u:b", "a:1.1.1.1", 5, lockout); !ok {
		t.Error("another user refused")
	} else {
		finish(outcomeAborted)
	}
	// Aborted attempts release their slot without counting.
	for _, f := range finishes {
		f(outcomeAborted)
	}
	for range 5 {
		finish, ok := l.begin("u:a", "a:1.1.1.1", 5, lockout)
		if !ok {
			t.Fatal("refused after aborts")
		}
		finish(outcomeAborted)
	}
	// finish is idempotent.
	finishes[0](outcomeFailed)
	if e := l.m["u:a"]; e != nil && e.failures != 0 {
		t.Error("a second finish counted")
	}
}

func TestLimiterLockAndExpiry(t *testing.T) {
	l, clock := testLimiter()
	for range 5 {
		fail(t, l, "u:a", "a:1.1.1.1", 5)
	}
	if _, ok := l.begin("u:a", "a:2.2.2.2", 5, lockout); ok {
		t.Fatal("not locked after 5 failures")
	}
	// A refusal does not extend the lock.
	clock.Advance(lockout - time.Second)
	if _, ok := l.begin("u:a", "a:2.2.2.2", 5, lockout); ok {
		t.Fatal("unlocked early")
	}
	clock.Advance(time.Second) // exactly lockout after the failure that set it
	finish, ok := l.begin("u:a", "a:2.2.2.2", 5, lockout)
	if !ok {
		t.Fatal("still locked after the lockout duration")
	}
	finish(outcomeFailed)
	if _, ok := l.begin("u:a", "a:2.2.2.2", 5, lockout); !ok {
		t.Error("the count was not reset when the lock ended")
	}
}

func TestLimiterOldFailuresForgotten(t *testing.T) {
	l, clock := testLimiter()
	for range 4 {
		fail(t, l, "u:a", "", 5)
	}
	clock.Advance(lockout + time.Second)
	for range 4 {
		fail(t, l, "u:a", "", 5)
	}
	if _, ok := l.begin("u:a", "", 5, lockout); !ok {
		t.Error("failures from outside the window counted")
	}
}

func TestLimiterSuccess(t *testing.T) {
	l, _ := testLimiter()
	for range 4 {
		fail(t, l, "u:a", "a:1.1.1.1", 5)
	}
	finish, _ := l.begin("u:a", "a:1.1.1.1", 5, lockout)
	finish(outcomeSucceeded)
	if _, ok := l.m["u:a"]; ok {
		t.Error("success did not clear the username")
	}
	if e := l.m["a:1.1.1.1"]; e == nil || e.failures != 4 {
		t.Errorf("success changed the address count: %+v", e)
	}
	// The address threshold is 4x.
	for range 16 {
		fail(t, l, "u:"+fmt.Sprint(len(l.m)), "a:1.1.1.1", 5)
	}
	if _, ok := l.begin("u:fresh", "a:1.1.1.1", 5, lockout); ok {
		t.Error("address not locked after 20 failures")
	}
	if finish, ok := l.begin("u:fresh", "a:9.9.9.9", 5, lockout); !ok {
		t.Error("another address refused")
	} else {
		finish(outcomeAborted)
	}
}

func TestLimiterRefusalReservesNothing(t *testing.T) {
	l, _ := testLimiter()
	for range 5 {
		fail(t, l, "u:a", "a:1.1.1.1", 5)
	}
	// The username is locked: the free address must gain nothing.
	if _, ok := l.begin("u:a", "a:2.2.2.2", 5, lockout); ok || l.m["a:2.2.2.2"] != nil {
		t.Error("a refused attempt created an entry")
	}
	// The address is at its threshold (20): the free username must gain nothing.
	for i := range 15 {
		fail(t, l, fmt.Sprint("u:", i), "a:1.1.1.1", 5)
	}
	if _, ok := l.begin("u:free", "a:1.1.1.1", 5, lockout); ok || l.m["u:free"] != nil {
		t.Error("a refused attempt reserved on the username")
	}
	if e := l.m["a:1.1.1.1"]; e.pending != 0 {
		t.Errorf("leaked a reservation: %+v", e)
	}
}

func TestAddressKey(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.1":                     "a:192.0.2.1",
		"::ffff:192.0.2.1":              "a:192.0.2.1",
		"2001:db8:1:2:3:4:5:6":          "a:2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:ffff:ffff:1": "a:2001:db8:1:2::/64",
		"fe80::1%eth0":                  "a:fe80::/64",
	} {
		if got := addressKey(netip.MustParseAddr(in)); got != want {
			t.Errorf("addressKey(%s) = %q, want %q", in, got, want)
		}
	}
	if addressKey(netip.Addr{}) != "" {
		t.Error("zero address has a key")
	}
	if usernameKey(" Aaron ") != usernameKey("aaron") || usernameKey("a") == usernameKey("b") {
		t.Error("usernameKey folding")
	}
	long := string(make([]byte, 100_000))
	if len(usernameKey(long)) > 100 {
		t.Error("a long username makes a long key")
	}
}

func TestLimiterFull(t *testing.T) {
	l, clock := testLimiter()
	l.max = 6

	// A locked entry, a pending one, and stale and fresh unlocked ones.
	for range 5 {
		fail(t, l, "u:locked", "", 5)
	}
	_, ok := l.begin("u:pending", "", 5, lockout)
	if !ok {
		t.Fatal("refused")
	}
	fail(t, l, "u:old", "", 5)
	clock.Advance(time.Minute)
	fail(t, l, "u:new1", "", 5)
	fail(t, l, "u:new2", "", 5)
	fail(t, l, "u:new3", "", 5)
	if len(l.m) != 6 {
		t.Fatalf("%d entries", len(l.m))
	}
	// Full: the oldest unlocked entry goes, never the locked or pending one.
	fail(t, l, "u:newest", "", 5)
	if l.m["u:old"] != nil || l.m["u:locked"] == nil || l.m["u:pending"] == nil || l.m["u:newest"] == nil {
		t.Errorf("wrong eviction: %v", keysOf(l))
	}
	// Past the lockout, stale entries are swept.
	clock.Advance(2 * lockout)
	fail(t, l, "u:later", "", 5)
	if l.m["u:new1"] != nil || l.m["u:pending"] == nil {
		t.Errorf("sweep: %v", keysOf(l))
	}

	// With nothing that can be evicted, a new key is refused (fail closed).
	l2, _ := testLimiter()
	l2.max = 2
	for _, k := range []string{"u:a", "u:b"} {
		for range 5 {
			fail(t, l2, k, "", 5)
		}
	}
	if _, ok := l2.begin("u:c", "", 5, lockout); ok {
		t.Error("a new key was admitted to a map full of locks")
	}
	if _, ok := l2.begin("u:a", "", 5, lockout); ok {
		t.Error("a locked key was admitted")
	}
	if len(l2.m) != 2 {
		t.Errorf("a lock was evicted: %v", keysOf(l2))
	}
}

func keysOf(l *limiter) []string {
	var out []string
	for k := range l.m {
		out = append(out, k)
	}
	return out
}
