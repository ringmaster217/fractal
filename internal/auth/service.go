package auth

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Options configures a Service.
type Options struct {
	Log *slog.Logger     // nil discards
	Now func() time.Time // nil = time.Now; tests inject a clock
	// Settings returns the current AuthSettings. Nil means DefaultSettings.
	// Whatever it returns, a value that is not positive is replaced by its
	// default.
	Settings func(context.Context) (*fractalv1.AuthSettings, error)
	Hash     HashParams // zero = DefaultHashParams
}

// Service is sign-in, sessions and token checking.
type Service struct {
	db         *store.DB
	log        *slog.Logger
	nowFn      func() time.Time
	settingsFn func(context.Context) (*fractalv1.AuthSettings, error)
	params     HashParams
	hasher     *hasher
	limiter    *limiter

	dummy func() (string, error)
	key   atomic.Pointer[[]byte]

	mu        sync.RWMutex
	verifiers map[string]Verifier
	watchers  []func(userID string)

	// onVerify is called each time a password hash is checked. Tests count it.
	onVerify func()
}

// New returns a Service on db.
func New(db *store.DB, opts Options) *Service {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Service{
		db:         db,
		log:        log,
		nowFn:      opts.Now,
		settingsFn: opts.Settings,
		params:     opts.Hash,
		hasher:     newHasher(min(4, max(1, runtime.NumCPU()))),
		verifiers:  map[string]Verifier{},
	}
	if s.nowFn == nil {
		s.nowFn = time.Now
	}
	if s.params == (HashParams{}) {
		s.params = DefaultHashParams
	}
	s.limiter = newLimiter(s.now, log)
	// Hashed once, with the current parameters, so that an unknown username
	// costs what a known one does.
	s.dummy = sync.OnceValues(func() (string, error) { return HashPassword("not a password", s.params) })
	return s
}

// now is the time of the clock, truncated to the microseconds the database
// keeps, so that a stored time compares equal to the one that was embedded in a
// token.
func (s *Service) now() time.Time { return s.nowFn().Truncate(time.Microsecond) }

// The AuthSettings defaults (spec section 7.6).
const (
	defaultAccessLifetime   = time.Hour
	defaultRefreshLifetime  = 30 * 24 * time.Hour
	defaultDeliveryLifetime = 8 * time.Hour
	defaultWorkerLifetime   = time.Hour
	defaultMinPassword      = 8
	defaultMaxFailures      = 5
	defaultLockout          = 15 * time.Minute
)

// DefaultSettings are the AuthSettings of a new server.
func DefaultSettings() *fractalv1.AuthSettings {
	return &fractalv1.AuthSettings{
		AccessTokenLifetime:     durationpb.New(defaultAccessLifetime),
		RefreshTokenLifetime:    durationpb.New(defaultRefreshLifetime),
		DeliveryTokenLifetime:   durationpb.New(defaultDeliveryLifetime),
		WorkerTokenLifetime:     durationpb.New(defaultWorkerLifetime),
		MinPasswordLength:       defaultMinPassword,
		MaxFailedSignInAttempts: defaultMaxFailures,
		SignInLockoutDuration:   durationpb.New(defaultLockout),
		AllowApiKeys:            true,
	}
}

// settings returns the current AuthSettings in which every duration and count
// that is unset or not positive has been replaced by its default. Proto3 cannot
// tell unset from zero, so zero must never switch lockout or the password
// minimum off.
func (s *Service) settings(ctx context.Context) (*fractalv1.AuthSettings, error) {
	if s.settingsFn == nil {
		return DefaultSettings(), nil
	}
	in, err := s.settingsFn(ctx)
	if err != nil {
		return nil, internal(err)
	}
	return FillSettings(in), nil
}

// FillSettings returns a copy of in in which every duration and count that is
// unset or not positive has been replaced by its default. A nil in gives the
// defaults. The input is not modified.
func FillSettings(in *fractalv1.AuthSettings) *fractalv1.AuthSettings {
	out := DefaultSettings()
	if in == nil {
		return out
	}
	for _, d := range []struct{ in, out **durationpb.Duration }{
		{&in.AccessTokenLifetime, &out.AccessTokenLifetime},
		{&in.RefreshTokenLifetime, &out.RefreshTokenLifetime},
		{&in.DeliveryTokenLifetime, &out.DeliveryTokenLifetime},
		{&in.WorkerTokenLifetime, &out.WorkerTokenLifetime},
		{&in.SignInLockoutDuration, &out.SignInLockoutDuration},
	} {
		if *d.in != nil && (*d.in).AsDuration() > 0 {
			*d.out = durationpb.New((*d.in).AsDuration())
		}
	}
	if in.MinPasswordLength > 0 {
		out.MinPasswordLength = in.MinPasswordLength
	}
	if in.MaxFailedSignInAttempts > 0 {
		out.MaxFailedSignInAttempts = in.MaxFailedSignInAttempts
	}
	out.AllowApiKeys = in.AllowApiKeys
	return out
}

// AllowAPIKeys reports AuthSettings.allow_api_keys.
func (s *Service) AllowAPIKeys(ctx context.Context) (bool, error) {
	st, err := s.settings(ctx)
	if err != nil {
		return false, err
	}
	return st.AllowApiKeys, nil
}

// hash hashes a password under the concurrency limit.
func (s *Service) hash(ctx context.Context, pw string) (string, error) {
	release, err := s.hasher.acquire(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	return HashPassword(pw, s.params)
}

// verify checks pw against encoded under the concurrency limit.
func (s *Service) verify(ctx context.Context, encoded, pw string) (ok, rehash bool, err error) {
	release, err := s.hasher.acquire(ctx)
	if err != nil {
		return false, false, err
	}
	defer release()
	if s.onVerify != nil {
		s.onVerify()
	}
	return VerifyPassword(encoded, pw, s.params)
}

// internal makes a server fault of err. A cancelled or timed-out request stays
// as it is, for apierr.From to report as such.
func internal(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apierr.Internal(err)
}
