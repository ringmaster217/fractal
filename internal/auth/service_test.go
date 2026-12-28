package auth

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

func newTestService(t *testing.T, opts Options) (*Service, *fakeClock) {
	t.Helper()
	clock := newClock()
	if opts.Now == nil {
		opts.Now = clock.Now
	}
	if opts.Hash == (HashParams{}) {
		opts.Hash = cheap
	}
	return New(storetest.Open(t), opts), clock
}

func TestSettingsFill(t *testing.T) {
	zero := &fractalv1.AuthSettings{}
	negative := &fractalv1.AuthSettings{
		AccessTokenLifetime:     durationpb.New(-time.Second),
		RefreshTokenLifetime:    durationpb.New(0),
		DeliveryTokenLifetime:   durationpb.New(-time.Hour),
		WorkerTokenLifetime:     durationpb.New(0),
		MinPasswordLength:       -1,
		MaxFailedSignInAttempts: -3,
		SignInLockoutDuration:   durationpb.New(-time.Minute),
	}
	partial := &fractalv1.AuthSettings{
		AccessTokenLifetime: durationpb.New(10 * time.Minute),
		MinPasswordLength:   12,
		AllowApiKeys:        true,
	}
	for name, in := range map[string]*fractalv1.AuthSettings{"nil": nil, "zero": zero, "negative": negative} {
		s, _ := newTestService(t, Options{Settings: func(context.Context) (*fractalv1.AuthSettings, error) { return in, nil }})
		got, err := s.settings(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		want := DefaultSettings()
		want.AllowApiKeys = false // a bool is taken as it is
		if in == nil {
			want.AllowApiKeys = true
		}
		if !protoEqual(got, want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
	s, _ := newTestService(t, Options{Settings: func(context.Context) (*fractalv1.AuthSettings, error) { return partial, nil }})
	got, _ := s.settings(t.Context())
	if got.AccessTokenLifetime.AsDuration() != 10*time.Minute || got.MinPasswordLength != 12 ||
		got.RefreshTokenLifetime.AsDuration() != 720*time.Hour || got.MaxFailedSignInAttempts != 5 {
		t.Errorf("partial: %v", got)
	}
	// The input is not changed.
	if partial.RefreshTokenLifetime != nil {
		t.Error("settings func result was modified")
	}

	s, _ = newTestService(t, Options{Settings: func(context.Context) (*fractalv1.AuthSettings, error) { return nil, errors.New("down") }})
	if _, err := s.settings(t.Context()); err == nil {
		t.Error("settings error swallowed")
	}
}

func protoEqual(a, b *fractalv1.AuthSettings) bool {
	return a.AllowApiKeys == b.AllowApiKeys && a.MinPasswordLength == b.MinPasswordLength &&
		a.MaxFailedSignInAttempts == b.MaxFailedSignInAttempts &&
		a.AccessTokenLifetime.AsDuration() == b.AccessTokenLifetime.AsDuration() &&
		a.RefreshTokenLifetime.AsDuration() == b.RefreshTokenLifetime.AsDuration() &&
		a.DeliveryTokenLifetime.AsDuration() == b.DeliveryTokenLifetime.AsDuration() &&
		a.WorkerTokenLifetime.AsDuration() == b.WorkerTokenLifetime.AsDuration() &&
		a.SignInLockoutDuration.AsDuration() == b.SignInLockoutDuration.AsDuration()
}

// While attempts are in flight they count toward the limit, so parallel guesses
// cannot get more than the allowed number of password checks.
func TestSignInConcurrentLimit(t *testing.T) {
	s, _ := newTestService(t, Options{})
	client := Client{IP: netip.MustParseAddr("192.0.2.1")}
	if _, err := s.Setup(t.Context(), SetupInput{Username: "aaron", Password: "correct horse"}, client); err != nil {
		t.Fatal(err)
	}
	var verifications atomic.Int32
	s.onVerify = func() { verifications.Add(1) }

	const n, attempts = 5, 15
	var wg sync.WaitGroup
	errs := make([]error, attempts)
	start := make(chan struct{})
	for i := range attempts {
		wg.Go(func() {
			<-start
			// A different address each time, so that only the username limits.
			c := Client{IP: netip.AddrFrom4([4]byte{192, 0, 2, byte(10 + i)})}
			_, errs[i] = s.SignIn(t.Context(), "aaron", "wrong guess", c)
		})
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if e := apierr.From(err); err == nil || e.Message != errBadCredentials().Message || e.Code != errBadCredentials().Code {
			t.Errorf("attempt %d: %v", i, err)
		}
	}
	if got := verifications.Load(); got > n {
		t.Errorf("%d password checks for %d parallel guesses, want at most %d", got, attempts, n)
	}
	// Locked now: the right password gets the same error, with no check.
	before := verifications.Load()
	_, err := s.SignIn(t.Context(), "aaron", "correct horse", client)
	if e := apierr.From(err); err == nil || e.Message != errBadCredentials().Message {
		t.Errorf("locked sign-in: %v", err)
	}
	if verifications.Load() != before {
		t.Error("a locked-out attempt was hashed")
	}
}

func TestSignInContextCancelledReleasesReservation(t *testing.T) {
	s, _ := newTestService(t, Options{})
	if _, err := s.Setup(t.Context(), SetupInput{Username: "aaron", Password: "correct horse"}, Client{}); err != nil {
		t.Fatal(err)
	}
	// Fill every hashing slot, so that a sign-in waits for one.
	var releases []func()
	for range cap(s.hasher.slots) {
		release, err := s.hasher.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	for range 10 { // more than the threshold
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := s.SignIn(ctx, "aaron", "x", Client{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled sign-in: %v", err)
		}
	}
	for _, r := range releases {
		r()
	}
	if _, err := s.SignIn(t.Context(), "aaron", "correct horse", Client{}); err != nil {
		t.Errorf("cancelled attempts used up the allowance: %v", err)
	}
}
