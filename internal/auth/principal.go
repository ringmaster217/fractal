package auth

import (
	"context"
	"slices"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Plane says which family of credentials a request authenticated with. The
// planes are disjoint (spec section 2.2): a credential of one is refused on
// the endpoints of another.
type Plane int

const (
	PlaneUser     Plane = iota + 1 // access tokens and API keys
	PlaneWorker                    // worker tokens
	PlaneDelivery                  // delivery tokens, for one item
)

func (p Plane) String() string {
	switch p {
	case PlaneUser:
		return "user"
	case PlaneWorker:
		return "worker"
	case PlaneDelivery:
		return "delivery"
	}
	return "unknown"
}

// Principal is who a request is from.
type Principal struct {
	Plane       Plane
	UserID      string // user plane, and delivery (the session's user)
	SessionID   string // set for access tokens; empty for API keys
	APIKeyID    string // API keys
	WorkerID    string // worker plane
	ItemID      string // delivery tokens
	Role        fractalv1.Role
	Permissions []fractalv1.Permission // resolved live on every request
	LibraryIDs  []string               // empty = all
	// APIKeyPermissions is the stored list of an API key; nil means everything
	// its user holds. Permissions is its intersection with the user's.
	APIKeyPermissions []fractalv1.Permission
}

// Has reports whether the principal holds every one of perms.
func (p *Principal) Has(perms ...fractalv1.Permission) bool {
	for _, want := range perms {
		if !slices.Contains(p.Permissions, want) {
			return false
		}
	}
	return true
}

type principalKey struct{}

// NewContext returns ctx carrying p.
func NewContext(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// FromContext returns the caller of a request that went through the auth
// middleware, or nil.
func FromContext(ctx context.Context) *Principal {
	p, _ := ctx.Value(principalKey{}).(*Principal)
	return p
}
