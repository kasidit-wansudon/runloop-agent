package connector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const maxBody = 1 << 20 // bytes read from an answer

// ErrPrivateAddress is returned when a web tool is sent to an address that is
// not on the public internet.
var ErrPrivateAddress = errors.New("address is in a private network (start with --allow-private-network to permit it)")

type hostsKey struct{}

// WithAllowedHosts limits the web tools to these hosts. ".example.com" also
// permits every subdomain. An empty list permits every public host.
func WithAllowedHosts(ctx context.Context, hosts []string) context.Context {
	return context.WithValue(ctx, hostsKey{}, hosts)
}

func checkHost(ctx context.Context, u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("scheme %q is not supported, use http or https", u.Scheme)
	}
	hosts, _ := ctx.Value(hostsKey{}).([]string)
	if len(hosts) == 0 {
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, h := range hosts {
		h = strings.ToLower(h)
		if name == strings.TrimPrefix(h, ".") || (strings.HasPrefix(h, ".") && strings.HasSuffix(name, h)) {
			return nil
		}
	}
	return fmt.Errorf("host %q is not in allowed_hosts of this agent", name)
}

// newWebClient returns the client for addresses that the model chooses. The
// address is checked when the connection is made, after name resolution, so a
// public name that points to a private address is refused as well.
func newWebClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return err
			}
			if !publicAddress(ap.Addr()) {
				return ErrPrivateAddress
			}
			return nil
		}
	}
	// No client of this package has a timeout of its own: the context of the
	// call carries the limits of the agent.
	return &http.Client{
		// No proxy: a proxy would make the connection, and the check above
		// would only see the address of the proxy.
		Transport: &http.Transport{DialContext: dialer.DialContext, TLSHandshakeTimeout: 10 * time.Second, ForceAttemptHTTP2: true},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("more than 5 redirects")
			}
			return checkHost(req.Context(), req.URL)
		},
	}
}

var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier NAT, also used by VPNs
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // IPv4 inside IPv6
	netip.MustParsePrefix("2002::/16"),
}

func publicAddress(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// send checks the address, sends the request and reads the answer.
func send(client *http.Client, req *http.Request) (*http.Response, string, error) {
	if err := checkHost(req.Context(), req.URL); err != nil {
		return nil, "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, "", fmt.Errorf("read answer: %w", err)
	}
	return resp, string(body), nil
}
