// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// PlainHTTP says how far a connection may go without HTTPS. HTTPS is always
// allowed. The zero value is [ThisMachine], the safe one. Values are only
// made by [ParsePlainHTTP].
type PlainHTTP struct{ home *homeRules }

type homeRules struct {
	names  []string
	ranges []netip.Prefix
}

var (
	// ThisMachine allows plain HTTP only on loopback, where nobody can listen.
	ThisMachine = PlainHTTP{}
	// HomeNetwork also allows it to a private IP address, such as
	// 192.168.1.20, for whoever runs the app and accepts that others on that
	// network could read passwords and keys. [ParsePlainHTTP] can add names
	// and other addresses; no name is allowed unlisted, because nothing shows
	// where a name leads.
	HomeNetwork = PlainHTTP{&homeRules{}}
)

// AtHome reports whether p allows more than this machine.
func (p PlainHTTP) AtHome() bool { return p.home != nil }

// HomeSetting is the environment variable that allows plain HTTP at home for
// an app, such as TIDINGS_HOME_HTTP.
func HomeSetting(app string) string { return strings.ToUpper(app) + "_HOME_HTTP" }

// notNames are what somebody might write for yes or no. As names they would
// quietly turn the setting on.
var notNames = []string{"true", "false", "yes", "no", "on", "off", "y", "n", "t", "f", "enabled", "disabled", "enable", "disable", "none", "null"}

// ParsePlainHTTP reads the value of an app's [HomeSetting]. "false" or nothing
// allows only this machine, and "true" also private IP addresses. A list
// separated by commas, such as "nas.local, 100.64.0.0/10", allows private
// addresses too, and what it lists: exact names, IP addresses and ranges. Anything
// else is an error, so a typing mistake never decides.
func ParsePlainHTTP(app, value string) (PlainHTTP, error) {
	switch value {
	case "", "false":
		return ThisMachine, nil
	case "true":
		return HomeNetwork, nil
	}
	rules := &homeRules{}
	for entry := range strings.SplitSeq(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "true" {
			continue // private addresses, which every list includes
		}
		entry = strings.ToLower(entry)
		if prefix, ok := homeRange(entry); ok {
			rules.ranges = append(rules.ranges, prefix)
		} else if homeName(entry) {
			rules.names = append(rules.names, entry)
		} else {
			return ThisMachine, errors.New(HomeSetting(app) + " must be true or false, or list names, IP addresses and ranges such as nas.local,100.64.0.0/10")
		}
	}
	return PlainHTTP{rules}, nil
}

// homeRange reads an address or a range. One wide enough to cover much of the
// internet is refused.
func homeRange(entry string) (netip.Prefix, bool) {
	prefix, err := netip.ParsePrefix(entry)
	if err != nil {
		ip, err := netip.ParseAddr(entry)
		if err != nil || ip.Zone() != "" || ip.IsUnspecified() {
			return netip.Prefix{}, false
		}
		ip = ip.Unmap()
		return netip.PrefixFrom(ip, ip.BitLen()), true
	}
	least := 8
	if prefix.Addr().Is6() {
		least = 32
	}
	return prefix.Masked(), prefix.Bits() >= least && !prefix.Addr().Is4In6() && !prefix.Masked().Addr().IsUnspecified()
}

// homeName accepts a DNS name. A last label that starts with a digit is
// refused: programs read forms such as 3232235777 and 0xc0a80101 as addresses.
func homeName(name string) bool {
	if strings.Contains(name, ":") {
		return false
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	last := labels[len(labels)-1]
	return plainHost(name) && (last[0] < '0' || last[0] > '9') && !slices.Contains(notNames, name)
}

// Allows reports whether plain HTTP may be used with host, which may carry a
// port as in a request's Host.
func (p PlainHTTP) Allows(host string) bool {
	host = bareHost(host)
	if ip, err := netip.ParseAddr(host); err == nil {
		return p.AllowsIP(ip)
	}
	return host == "localhost" || p.AtHome() && slices.Contains(p.home.names, host)
}

// bareHost drops a port and brackets, and lowers the case.
func bareHost(host string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	return strings.ToLower(host)
}

// AllowsIP is [PlainHTTP.Allows] for an address, such as a visitor's.
func (p PlainHTTP) AllowsIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.Zone() != "" {
		return false
	}
	return ip.IsLoopback() || p.AtHome() && (ip.IsPrivate() || slices.ContainsFunc(p.home.ranges, func(r netip.Prefix) bool { return r.Contains(ip) }))
}

// homeSuffixes end the names home networks use. They never belong to a site
// on the internet.
var homeSuffixes = []string{".local", ".lan", ".home", ".internal", ".localdomain", ".home.arpa"}

// HomeAdvice says how to allow plain HTTP to host, for whoever runs app, or
// returns "" when host does not look like one on a home network: a page must
// never suggest trusting an address somebody else chose.
func HomeAdvice(app, host string) string {
	host = bareHost(host)
	if ip, err := netip.ParseAddr(host); err == nil {
		switch {
		case HomeNetwork.AllowsIP(ip):
			return HomeSetting(app) + "=true"
		case sharedRange.Contains(ip.Unmap()):
			return HomeSetting(app) + "=" + host
		}
		return ""
	}
	if homeName(host) && (!strings.Contains(host, ".") || slices.ContainsFunc(homeSuffixes, func(s string) bool { return strings.HasSuffix(host, s) })) {
		return HomeSetting(app) + "=" + host
	}
	return ""
}

// sharedRange is what Tailscale and similar private networks use.
var sharedRange = netip.MustParsePrefix("100.64.0.0/10")

// homeAdviceFor is [HomeAdvice] for an origin over plain HTTP.
func homeAdviceFor(app, origin string) string {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return ""
	}
	return HomeAdvice(app, u.Host)
}
