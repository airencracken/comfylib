// SPDX-License-Identifier: AGPL-3.0-or-later

// Package publicweb validates addresses on the public web before a server
// fetches them on a member's behalf, such as a feed, a podcast episode or a
// link preview. It refuses addresses that point into the server's own network
// by name or by IP literal, and Dialer refuses names that resolve there, so a
// hostile DNS answer cannot redirect a fetch to a private service.
package publicweb

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"unicode/utf8"
)

// MaxLength is the longest address Parse accepts, in bytes.
const MaxLength = 2048

// Errors name what is wrong in words a member can act on.
var (
	ErrTooLong     = errors.New("the web address is too long")
	ErrInvalid     = errors.New("use an HTTP or HTTPS web address, such as https://example.com/feed")
	ErrCredentials = errors.New("use a web address without a username or password")
	ErrPort        = errors.New("only web ports 80 and 443 are supported")
	ErrHost        = errors.New("use the address of a public website, not a local or internal name")
	ErrPrivate     = errors.New("use the address of a public website, not a private or local network address")
)

// Parse validates raw as a public web address and returns it normalized:
// surrounding spaces trimmed, the scheme and host lowercased, the fragment
// dropped and an empty path written as "/". It refuses:
//
//   - anything over MaxLength bytes, invalid UTF-8, and control characters,
//     whitespace or backslashes inside the address (ErrTooLong, ErrInvalid);
//   - schemes other than http and https, and opaque or relative forms
//     (ErrInvalid);
//   - a username or password (ErrCredentials);
//   - ports other than 80 and 443 (ErrPort);
//   - host names that cannot be public: localhost and its subdomains, names
//     ending in .local, .internal, .localdomain or .home.arpa, the reserved
//     .test, .example, .invalid and .onion, names with no dot, non-ASCII
//     names (use the punycode form) and numeric forms such as "2130706433"
//     or "0x7f.1" that some resolvers read as IP addresses (ErrHost);
//   - IP literals that are not public unicast addresses (ErrPrivate); see
//     PublicAddr.
//
// Parse does not resolve names. Fetch through Dialer as well, so a public
// name that resolves to a private address is refused when connecting.
func Parse(raw string) (*url.URL, error) {
	if len(raw) > MaxLength {
		return nil, ErrTooLong
	}
	raw = strings.TrimSpace(raw)
	if !utf8.ValidString(raw) || strings.IndexFunc(raw, unwanted) >= 0 {
		return nil, ErrInvalid
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, ErrInvalid
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.Host == "" {
		return nil, ErrInvalid
	}
	if err := checkAuthority(u); err != nil {
		return nil, err
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment, u.RawFragment = "", ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// checkAuthority checks the user, port and host of a parsed address.
func checkAuthority(u *url.URL) error {
	if u.User != nil {
		return ErrCredentials
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" || strings.HasSuffix(u.Host, ":") {
		return ErrPort
	}
	return CheckHost(u.Hostname())
}

// String is Parse returning the normalized address as a string, the form
// Tidings stores.
func String(raw string) (string, error) {
	u, err := Parse(raw)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func unwanted(r rune) bool {
	return r <= ' ' || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == '\\' || r == '\u00a0' ||
		r == '\u2028' || r == '\u2029' || r == '\ufeff'
}

// blockedSuffixes are names that never reach the public internet: special-use
// names (RFC 6761, RFC 6762, RFC 8375) and suffixes in common private use.
var blockedSuffixes = []string{"localhost", "local", "internal", "localdomain", "home.arpa", "test", "example",
	"invalid", "onion"}

// CheckHost reports whether host, a host name or IP literal without port or
// brackets, could be a public website. It returns ErrHost or ErrPrivate when
// it cannot. A trailing dot is ignored.
func CheckHost(host string) error {
	if host == "" {
		return ErrHost
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Zone() != "" || !PublicAddr(ip) {
			return ErrPrivate
		}
		return nil
	}
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if len(name) > 253 || !strings.Contains(name, ".") {
		return ErrHost
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if !validLabel(label) {
			return ErrHost
		}
	}
	// A final label of digits, or a hexadecimal number, is how inet_aton
	// style resolvers spell IPv4 ("127.1", "0x7f.0.0.1"). No real top-level
	// domain looks like that.
	if last := labels[len(labels)-1]; numeric(last) {
		return ErrHost
	}
	for _, suffix := range blockedSuffixes {
		if name == suffix || strings.HasSuffix(name, "."+suffix) {
			return ErrHost
		}
	}
	return nil
}

func validLabel(label string) bool {
	return label != "" && len(label) <= 63 && label[0] != '-' && label[len(label)-1] != '-' &&
		strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") == ""
}

func numeric(label string) bool {
	if hex, ok := strings.CutPrefix(label, "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}
	return strings.Trim(label, "0123456789") == ""
}

// blockedPrefixes are public-looking ranges that are reserved, shared,
// documentation, benchmarking or translation space, any of which can reach
// a private network.
var blockedPrefixes = func() []netip.Prefix {
	var prefixes []netip.Prefix
	for _, prefix := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20", "64:ff9b::/96", "64:ff9b:1::/48",
	} {
		prefixes = append(prefixes, netip.MustParsePrefix(prefix))
	}
	return prefixes
}()

var globalIPv6 = netip.MustParsePrefix("2000::/3")

// PublicAddr reports whether ip is a public unicast address. Loopback,
// private, link-local, multicast, unspecified, carrier-grade NAT, documentation,
// benchmarking, 6to4, Teredo and NAT64 ranges are not; nor is IPv6 outside
// the 2000::/3 global unicast block. IPv4-mapped IPv6 addresses are judged as
// IPv4.
func PublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	if ip.Is6() && !globalIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
