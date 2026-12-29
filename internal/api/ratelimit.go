package api

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
)

// The limit of the filesystem methods, per user (spec section 7.9.1).
const (
	filesystemBurst     = 60
	filesystemPerSecond = 10
)

// RateLimiter is a token bucket per user.
type RateLimiter struct {
	burst, perSecond float64
	now              func() time.Time

	mu      sync.Mutex
	buckets map[string]*tokens
}

type tokens struct {
	n    float64
	last time.Time
}

// NewRateLimiter allows each user burst requests at once, refilled at
// perSecond. A nil now is time.Now.
func NewRateLimiter(burst int, perSecond float64, now func() time.Time) *RateLimiter {
	if now == nil {
		now = time.Now
	}
	return &RateLimiter{burst: float64(burst), perSecond: perSecond, now: now, buckets: map[string]*tokens{}}
}

// take uses a token of key, or says how long until there is one.
func (l *RateLimiter) take(key string) (wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	b := l.buckets[key]
	if b == nil {
		b = &tokens{n: l.burst, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.n = min(l.burst, b.n+elapsed.Seconds()*l.perSecond)
	}
	b.last = now
	if b.n < 1 {
		return time.Duration((1 - b.n) / l.perSecond * float64(time.Second)), false
	}
	b.n--
	return 0, true
}

// RateLimit refuses a user who is out of tokens with RESOURCE_EXHAUSTED and a
// Retry-After. It goes inside Require, so that only a caller who may use the
// method is counted; an API key counts as its user.
func RateLimit(l *RateLimiter) Middleware {
	return func(next HandlerFunc) HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			if wait, ok := l.take(auth.FromContext(r.Context()).UserID); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
				return apierr.ResourceExhausted("too many filesystem requests; try again shortly")
			}
			return next(w, r)
		}
	}
}
