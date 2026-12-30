package events

import (
	"crypto/rand"
	"crypto/sha256"
	"strings"
	"time"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
)

// TicketLifetime is how long a ticket can be used (spec section 11.2).
const TicketLifetime = time.Minute

const (
	ticketPrefix = "et_"
	// maxTickets is how many unused tickets one user may hold.
	maxTickets = 50
)

type ticket struct {
	principal *auth.Principal
	expires   time.Time
}

// CreateTicket makes a single-use credential for one upgrade, which stands for
// p. Only its hash is kept.
func (h *Hub) CreateTicket(p *auth.Principal) (string, time.Time, error) {
	secret := ticketPrefix + strings.ToLower(rand.Text())
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	held := 0
	for hash, t := range h.tickets {
		switch {
		case !now.Before(t.expires):
			delete(h.tickets, hash)
		case t.principal.UserID == p.UserID:
			held++
		}
	}
	if held >= maxTickets {
		return "", time.Time{}, apierr.ResourceExhausted("too many unused event tickets")
	}
	expires := now.Add(TicketLifetime)
	h.tickets[hashTicket(secret)] = ticket{p, expires}
	return secret, expires, nil
}

// RedeemTicket returns who a ticket stands for and uses it up. A ticket that is
// unknown, used or expired is UNAUTHENTICATED.
func (h *Hub) RedeemTicket(secret string) (*auth.Principal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	hash := hashTicket(secret)
	t, ok := h.tickets[hash]
	delete(h.tickets, hash)
	if !ok || !h.now().Before(t.expires) {
		return nil, apierr.Unauthenticated("the ticket is invalid, expired or already used")
	}
	return t.principal, nil
}

func hashTicket(s string) [sha256.Size]byte { return sha256.Sum256([]byte(s)) }
