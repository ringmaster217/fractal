package api

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// registerEvents registers CreateEventTicket (#205) and SubscribeEvents (#206).
func registerEvents(rt *Router, opts Options) {
	hub := opts.Events

	rt.Handle("POST", "/v1/events:createTicket", Authenticated(opts.Auth)(Unary(WholeBody,
		func(r *http.Request, _ *emptypb.Empty) (*fractalv1.CreateEventTicketResponse, error) {
			ticket, expires, err := hub.CreateTicket(auth.FromContext(r.Context()))
			if err != nil {
				return nil, err
			}
			return &fractalv1.CreateEventTicketResponse{Ticket: ticket, ExpireTime: timestamppb.New(expires)}, nil
		})))

	// The caller is named by a ticket or by a bearer token, so there is no
	// middleware.
	rt.Handle("GET", "/v1/events:subscribe", func(w http.ResponseWriter, r *http.Request) error {
		query, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			return apierr.InvalidArgument("malformed query string")
		}
		var subscribe events.ServeOptions
		ticket := ""
		for name, values := range query {
			switch name {
			case "topics":
				for _, v := range values {
					for _, t := range strings.Split(v, ",") {
						if t != "" {
							subscribe.Topics = append(subscribe.Topics, t)
						}
					}
				}
			case "lastSequence":
				n, err := strconv.ParseInt(values[0], 10, 64)
				if err != nil || n < 0 || len(values) != 1 {
					return apierr.InvalidField(name, "must be a sequence number")
				}
				subscribe.LastSequence = &n
			case "ticket":
				if len(values) != 1 || values[0] == "" {
					return apierr.InvalidField(name, "must be one ticket")
				}
				ticket = values[0]
			default:
				return apierr.InvalidField(name, "unknown query parameter")
			}
		}
		p, err := subscriber(r, opts, ticket)
		if err != nil {
			return err
		}
		return hub.Serve(w, r, p, subscribe)
	})
}

// subscriber is who a subscription is for. A ticket stands for the credential
// that asked for it, which must still be good.
func subscriber(r *http.Request, opts Options, ticket string) (*auth.Principal, error) {
	if ticket != "" {
		p, err := opts.Events.RedeemTicket(ticket)
		if err != nil {
			return nil, err
		}
		return opts.Auth.Revalidate(r.Context(), p)
	}
	p, err := opts.Auth.Authenticate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		return nil, err
	}
	if p.Plane != auth.PlaneUser {
		return nil, apierr.PermissionDenied("this credential cannot be used here")
	}
	return p, nil
}
