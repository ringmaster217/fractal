package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestPageSize(t *testing.T) {
	for requested, want := range map[int32]int{0: 50, 1: 1, 1000: 1000, 1001: 1000, -1: 0} {
		got, err := PageSize(requested)
		if got != want || (err != nil) != (requested < 0) {
			t.Errorf("PageSize(%d) = %d, %v", requested, got, err)
		}
	}
}

func TestPageToken(t *testing.T) {
	type cursor struct{ Title, ID string }
	request := func(target string) string {
		token, err := EncodePageToken(httptest.NewRequestWithContext(t.Context(), "GET", target, nil), cursor{"Alien", "m_1"})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	decode := func(target, token string) (cursor, error) {
		got := cursor{ID: "untouched"}
		err := DecodePageToken(httptest.NewRequestWithContext(t.Context(), "GET", target, nil), token, &got)
		return got, err
	}
	token := request("/v1/movies?filter=a&orderBy=b&pageSize=2")

	got, err := decode("/v1/movies?orderBy=b&filter=a&pageSize=9&view=FULL&fields=x&includeUserState=false&pageToken=z", token)
	if err != nil || got != (cursor{"Alien", "m_1"}) {
		t.Errorf("decode: %v, %v", got, err)
	}
	if got, err := decode("/v1/movies", ""); err != nil || got.ID != "untouched" {
		t.Errorf("empty token: %v, %v", got, err)
	}
	for _, target := range []string{
		"/v1/movies?filter=a", "/v1/movies?filter=z&orderBy=b", "/v1/tvShows?filter=a&orderBy=b",
	} {
		if _, err := decode(target, token); err == nil || apierr.From(err).Code != code.Code_INVALID_ARGUMENT {
			t.Errorf("%s: %v", target, err)
		}
	}
	var wrong int
	if err := DecodePageToken(httptest.NewRequestWithContext(t.Context(), "GET", "/v1/movies?filter=a&orderBy=b", nil), token, &wrong); err == nil {
		t.Error("decoded into the wrong type")
	}
	if _, err := EncodePageToken(httptest.NewRequestWithContext(t.Context(), "GET", "/v1/movies", nil), func() {}); err == nil {
		t.Error("encoded a func")
	}
}

func TestETag(t *testing.T) {
	tag := NewETag("m_1", "1")
	if len(tag) != 22 || tag != NewETag("m_1", "1") || tag == NewETag("m_1", "2") || NewETag("ab", "c") == NewETag("a", "bc") {
		t.Errorf("etag %q", tag)
	}
	if CheckETag(tag, "") != nil || CheckETag(tag, tag) != nil {
		t.Error("current or absent etag refused")
	}
	err := CheckETag(tag, "old")
	if err == nil || apierr.From(err).Code != code.Code_ABORTED || apierr.From(err).HTTPStatus() != 409 {
		t.Errorf("stale: %v", err)
	}
}

const uuid = "1b4e28ba-2fa1-11d2-883f-0016d3cca427"

// replayCall runs Replay for a fan-out request, which has both request_id and
// validate_only.
func replayCall(ctx context.Context, c *ReplayCache, scope string, req *fractalv1.TranscodeTvShowRequest, fn func() error) (string, error) {
	resp, err := Replay(ctx, c, scope, req, func() (*fractalv1.Operation, error) {
		if err := fn(); err != nil {
			return nil, err
		}
		return &fractalv1.Operation{Id: req.Id}, nil
	})
	return resp.GetId(), err
}

func show(id, requestID string) *fractalv1.TranscodeTvShowRequest {
	return &fractalv1.TranscodeTvShowRequest{Id: id, RequestId: requestID}
}

func counting(n *atomic.Int32) func() error {
	return func() error { n.Add(1); return nil }
}

func TestReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		c := NewReplayCache(12*time.Hour, 100)
		var calls atomic.Int32
		expect := func(scope string, req *fractalv1.TranscodeTvShowRequest, total int32) {
			t.Helper()
			got, err := replayCall(ctx, c, scope, req, counting(&calls))
			if err != nil || got != req.Id || calls.Load() != total {
				t.Errorf("%s %v: %q, %v, %d calls, want %d", scope, req, got, err, calls.Load(), total)
			}
		}
		expect("u_1", show("a", uuid), 1)
		expect("u_1", show("a", uuid), 1)
		expect("u_1", show("a", strings.ToUpper(uuid)), 1)
		expect("u_2", show("a", uuid), 2) // another caller

		if _, err := replayCall(ctx, c, "u_1", show("b", uuid), counting(&calls)); err == nil ||
			apierr.From(err).Code != code.Code_INVALID_ARGUMENT {
			t.Errorf("reused for another request: %v", err)
		}
		// The same ID on another method is another key.
		if _, err := Replay(ctx, c, "u_1", &fractalv1.CreateUserRequest{RequestId: uuid}, func() (*fractalv1.User, error) {
			return &fractalv1.User{}, nil
		}); err != nil {
			t.Errorf("other message: %v", err)
		}

		// Never remembered: no ID, a dry run, or no field for one.
		expect("u_1", show("a", ""), 3)
		expect("u_1", show("a", ""), 4)
		dry := show("c", uuid)
		dry.ValidateOnly = true
		expect("u_3", dry, 5)
		expect("u_3", dry, 6)
		for range 2 {
			if _, err := Replay(ctx, c, "", &fractalv1.ScanLibraryRequest{}, func() (*fractalv1.Operation, error) {
				calls.Add(1)
				return &fractalv1.Operation{}, nil
			}); err != nil {
				t.Error(err)
			}
		}
		if calls.Load() != 8 {
			t.Errorf("%d calls", calls.Load())
		}

		for _, bad := range []string{"x", "1b4e28ba2fa111d2883f0016d3cca427", uuid + "0", "{" + uuid + "}"} {
			if _, err := replayCall(ctx, c, "u_1", show("a", bad), counting(&calls)); err == nil || apierr.From(err).HTTPStatus() != 400 {
				t.Errorf("%q: %v", bad, err)
			}
		}
		if _, err := replayCall(ctx, c, "", show("a", uuid), counting(&calls)); err == nil || apierr.From(err).Code != code.Code_INTERNAL {
			t.Errorf("no scope: %v", err)
		}

		// Kept for the whole TTL and no longer.
		time.Sleep(12*time.Hour - time.Second)
		expect("u_1", show("a", uuid), 8)
		time.Sleep(time.Second)
		expect("u_1", show("a", uuid), 9)
		expect("u_1", show("a", uuid), 9)
	})
}

func TestReplayReturnsCopies(t *testing.T) {
	c := NewReplayCache(time.Hour, 10)
	get := func() *fractalv1.Operation {
		op, err := Replay(t.Context(), c, "u_1", show("a", uuid), func() (*fractalv1.Operation, error) {
			return &fractalv1.Operation{Id: "kept"}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return op
	}
	get().Id = "changed"
	second := get()
	second.Id = "changed"
	if got := get().Id; got != "kept" {
		t.Errorf("id = %q", got)
	}
}

func TestReplayEviction(t *testing.T) {
	c := NewReplayCache(time.Hour, 2)
	var calls atomic.Int32
	call := func(scope string, total int32) {
		t.Helper()
		if _, err := replayCall(t.Context(), c, scope, show("a", uuid), counting(&calls)); err != nil || calls.Load() != total {
			t.Errorf("%s: %v, %d calls, want %d", scope, err, calls.Load(), total)
		}
	}
	call("u_1", 1)
	call("u_2", 2)
	call("u_3", 3) // drops u_1
	call("u_2", 3)
	call("u_3", 3)
	call("u_1", 4)
	if len(c.entries) != 2 || len(c.done) != 2 {
		t.Errorf("%d entries, %d done", len(c.entries), len(c.done))
	}
}

func TestReplayConcurrent(t *testing.T) {
	// How the first call ends, and how many calls that leads to.
	for name, tt := range map[string]struct {
		end   func() error
		calls int32
	}{
		"success": {func() error { return nil }, 1},
		"error":   {func() error { return errors.New("no") }, 2},
		"panic":   {func() error { panic("no") }, 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := NewReplayCache(time.Hour, 10)
				var calls atomic.Int32
				release := make(chan struct{})
				run := func(first bool) (err error) {
					defer func() {
						if p := recover(); p != nil {
							err = errors.New("panicked")
						}
					}()
					_, err = replayCall(t.Context(), c, "u_1", show("a", uuid), func() error {
						calls.Add(1)
						if first {
							<-release
							return tt.end()
						}
						return nil
					})
					return err
				}
				results := make(chan error, 4)
				go func() { results <- run(true) }()
				synctest.Wait()
				for range 3 {
					go func() { results <- run(false) }()
				}
				synctest.Wait()
				if calls.Load() != 1 {
					t.Errorf("%d calls while in flight", calls.Load())
				}
				// A different request with the same ID does not wait.
				if _, err := replayCall(t.Context(), c, "u_1", show("b", uuid), counting(&calls)); err == nil {
					t.Error("different request accepted")
				}
				// A waiter gives up with its context.
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				if _, err := replayCall(ctx, c, "u_1", show("a", uuid), counting(&calls)); !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("waiter: %v", err)
				}

				close(release)
				failed := 0
				for range 4 {
					if <-results != nil {
						failed++
					}
				}
				wantFailed := 0
				if tt.calls > 1 {
					wantFailed = 1 // only the first
				}
				if calls.Load() != tt.calls || failed != wantFailed {
					t.Errorf("%d calls, %d failed", calls.Load(), failed)
				}
			})
		})
	}
}
