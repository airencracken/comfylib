// SPDX-License-Identifier: AGPL-3.0-or-later

package publicweb

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"time"
)

// ErrNoAddress reports a name that resolved to no addresses.
var ErrNoAddress = errors.New("the website's name did not resolve to any address")

// Resolver looks up a host's addresses. *net.Resolver satisfies it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Dialer connects only to public addresses on ports 80 and 443. It resolves
// the name itself, refuses the connection if any resolved address is not
// public, and then dials the checked addresses directly, so a second DNS
// answer cannot rebind the connection to a private network. Use DialContext
// as an http.Transport's DialContext; redirects then go through it too.
//
// Refusing when any address is private, rather than skipping that address,
// is deliberate: a name that mixes public and private answers is either
// misconfigured or hostile.
//
// Do not combine Dialer with a proxy: the proxy would make the connection
// and the address checks would apply to the proxy instead.
type Dialer struct {
	// Resolver looks up names. Nil means net.DefaultResolver.
	Resolver Resolver
	// Timeout bounds each connection attempt. Zero means 10 seconds.
	Timeout time.Duration

	public func(netip.Addr) bool // tests replace PublicAddr to reach loopback servers
}

// DialContext resolves and checks address, a host and port, then connects to
// the first checked address that answers. Only tcp, tcp4 and tcp6 are
// supported.
func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, errors.New("publicweb: only TCP connections are supported")
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, ErrInvalid
	}
	if port != "80" && port != "443" {
		return nil, ErrPort
	}
	return d.dial(ctx, network, host, port)
}

// dial resolves and checks host, then connects to port on a checked address.
func (d *Dialer) dial(ctx context.Context, network, host, port string) (net.Conn, error) {
	public := d.public
	if public == nil {
		public = PublicAddr
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		if err := CheckHost(host); err != nil {
			return nil, err
		}
		resolver := d.Resolver
		if resolver == nil {
			resolver = net.DefaultResolver
		}
		lookup := map[string]string{"tcp": "ip", "tcp4": "ip4", "tcp6": "ip6"}[network]
		var lookupErr error
		if ips, lookupErr = resolver.LookupNetIP(ctx, lookup, host); lookupErr != nil {
			return nil, lookupErr
		}
	}
	if len(ips) == 0 {
		return nil, ErrNoAddress
	}
	for _, ip := range ips {
		if ip.Zone() != "" || !public(ip) {
			return nil, ErrPrivate
		}
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := net.Dialer{Timeout: timeout}
	var last error
	for _, ip := range ips {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		last = err
	}
	return nil, last
}

// CheckRedirect returns an http.Client CheckRedirect function that follows
// at most limit redirects, each to an address Parse accepts.
func CheckRedirect(limit int) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) > limit {
			return errors.New("publicweb: too many redirects")
		}
		_, err := Parse(req.URL.String())
		return err
	}
}
