package subtitles

// Fetching a subtitle named by sourceUri. The server's own network is out of
// bounds, so that an upload cannot be used to look around it.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"syscall"
	"time"
)

const (
	fetchTimeout = 30 * time.Second
	maxRedirects = 5
)

var (
	errAddress = errors.New("the address is private, loopback or link-local")
	// shared is carrier-grade NAT, which is no more public than the private
	// ranges; some clouds answer on it.
	shared = netip.MustParsePrefix("100.64.0.0/10")
	// These carry IPv4 addresses, which could be any of the above: NAT64,
	// Teredo and 6to4.
	carriers = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"),
	}
)

// Public reports whether an address is on the internet at large.
func Public(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsValid() && a.IsGlobalUnicast() && !a.IsPrivate() && !shared.Contains(a) &&
		!slices.ContainsFunc(carriers, func(p netip.Prefix) bool { return p.Contains(a) }) && (!a.Is4() || a.As4()[0] != 0)
}

// httpClient dials only the addresses that allow says. The check is made on
// the address actually dialled, so that it holds through redirects and through
// a name that resolves differently the second time.
func httpClient(allow func(netip.Addr) bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: fetchTimeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil || !allow(ap.Addr()) {
				return errAddress
			}
			return nil
		},
	}
	return &http.Client{
		Timeout: fetchTimeout,
		// No proxy: it would do the dialling, unchecked.
		Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			return checkScheme(r.URL)
		},
	}
}

func checkScheme(u *url.URL) error {
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be an http or https URL")
	}
	return nil
}

// fetch downloads at most limit bytes. Its errors say what was wrong with the
// URL, for the caller to see.
func fetch(ctx context.Context, client *http.Client, uri string, limit int) ([]byte, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return nil, errors.New("is not a URL")
	}
	if err := checkScheme(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("is not a URL")
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errAddress) {
			return nil, errAddress
		}
		return nil, errors.New("could not be fetched")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("answered " + resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, errors.New("could not be read to the end")
	}
	if len(data) > limit {
		return nil, errors.New("is too large")
	}
	return data, nil
}
