// SPDX-License-Identifier: AGPL-3.0-or-later

// Package csp builds Content-Security-Policy headers per response. An app
// parses its strict base policy once, and a handler that needs one more
// source, such as a podcast page loading audio from the publisher, adds it to
// a copy for that response only.
package csp

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Header is the response header a Policy is sent in.
const Header = "Content-Security-Policy"

var (
	// ErrPolicy reports a base policy that cannot be parsed.
	ErrPolicy = errors.New("csp: malformed policy")
	// ErrDirective reports a directive With does not extend.
	ErrDirective = errors.New("csp: this directive cannot be extended")
	// ErrSource reports a source that is unsafe or malformed for the directive.
	ErrSource = errors.New("csp: unsafe or malformed source")
)

// Policy is an immutable, parsed Content-Security-Policy. The zero value is
// an empty policy. Policies are safe for concurrent use.
type Policy struct {
	directives []directive
}

type directive struct {
	name    string
	sources []string
}

// Parse reads a policy such as "default-src 'none'; img-src 'self'".
// Directive names are lowercased. Empty directives between semicolons are
// skipped. A repeated directive, a name that is not letters and hyphens, or
// a value with a comma, control character or non-ASCII byte returns
// ErrPolicy: browsers ignore a repeated directive, so a policy with one does
// not say what it seems to.
func Parse(policy string) (Policy, error) {
	var p Policy
	seen := map[string]bool{}
	for _, part := range strings.Split(policy, ";") {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		name := strings.ToLower(fields[0])
		if !directiveName(name) || seen[name] {
			return Policy{}, ErrPolicy
		}
		seen[name] = true
		for _, field := range fields[1:] {
			if !token(field) {
				return Policy{}, ErrPolicy
			}
		}
		p.directives = append(p.directives, directive{name: name, sources: fields[1:]})
	}
	return p, nil
}

// MustParse is Parse for a constant base policy; it panics on error.
func MustParse(policy string) Policy {
	p, err := Parse(policy)
	if err != nil {
		panic(err)
	}
	return p
}

// String formats the policy for the header, directives in their original
// order separated by "; ".
func (p Policy) String() string {
	parts := make([]string, 0, len(p.directives))
	for _, d := range p.directives {
		parts = append(parts, strings.Join(append([]string{d.name}, d.sources...), " "))
	}
	return strings.Join(parts, "; ")
}

// Set sets the Content-Security-Policy header to p.
func (p Policy) Set(h http.Header) { h.Set(Header, p.String()) }

// Sources returns a copy of the sources listed for a directive, and whether
// the directive is present.
func (p Policy) Sources(name string) ([]string, bool) {
	for _, d := range p.directives {
		if d.name == strings.ToLower(name) {
			return append([]string(nil), d.sources...), true
		}
	}
	return nil, false
}

// fallbacks lists, for each fetch directive, the directives a browser falls
// back to when it is missing (CSP Level 3, section 6.8.3).
var fallbacks = map[string][]string{
	"script-src-elem": {"script-src", "default-src"},
	"script-src-attr": {"script-src", "default-src"},
	"script-src":      {"default-src"},
	"style-src-elem":  {"style-src", "default-src"},
	"style-src-attr":  {"style-src", "default-src"},
	"style-src":       {"default-src"},
	"worker-src":      {"child-src", "script-src", "default-src"},
	"frame-src":       {"child-src", "default-src"},
	"child-src":       {"default-src"},
	"connect-src":     {"default-src"},
	"font-src":        {"default-src"},
	"img-src":         {"default-src"},
	"manifest-src":    {"default-src"},
	"media-src":       {"default-src"},
	"object-src":      {"default-src"},
}

// unrestricted are the non-fetch directives that take a source list and
// allow everything when missing.
var unrestricted = map[string]bool{"base-uri": true, "form-action": true, "frame-ancestors": true}

// With returns a copy of p that also allows sources for one directive. p is
// unchanged, so a shared base policy is never modified.
//
// With only ever widens what the policy allows, by exactly the given sources:
//
//   - When the directive is missing, it starts from the sources the browser
//     would have used in its place, the nearest fallback such as default-src,
//     so nothing the base policy allowed is lost.
//   - 'none' is removed when a source is added, since it cannot be combined.
//   - A source already listed is not repeated.
//
// The directive must be a fetch directive (such as media-src or img-src), or
// base-uri, form-action or frame-ancestors; others return ErrDirective.
// Adding to one of the last three when it is missing would restrict it, so
// that also returns ErrDirective.
//
// Each source must be one of:
//
//   - 'self';
//   - a scheme source: https:, wss:, or for img-src, media-src and font-src
//     also data: and blob:, or http: and ws: (plain transport is allowed only
//     by name, so its use is deliberate);
//   - a host source with an http, https, ws or wss scheme, a lowercase ASCII
//     host or IP literal, and an optional port, without path or wildcard,
//     such as https://cdn.example.com or http://198.51.100.7:8080 (Origin
//     builds one from a URL);
//   - for script and style directives, a nonce ('nonce-...') or hash
//     ('sha256-...', 'sha384-...', 'sha512-...') of base64 characters.
//
// Everything else returns ErrSource: 'unsafe-inline', 'unsafe-eval',
// 'unsafe-hashes', 'wasm-unsafe-eval', 'strict-dynamic', wildcards, report
// keywords, and anything with spaces, semicolons, commas, quotes or control
// characters that could end the directive and start another.
func (p Policy) With(name string, sources ...string) (Policy, error) {
	name = strings.ToLower(name)
	if _, fetch := fallbacks[name]; !fetch && !unrestricted[name] {
		return Policy{}, ErrDirective
	}
	for _, source := range sources {
		if !allowedSource(name, source) {
			return Policy{}, ErrSource
		}
	}
	out := Policy{directives: make([]directive, 0, len(p.directives)+1)}
	index := -1
	for i, d := range p.directives {
		out.directives = append(out.directives, directive{name: d.name, sources: append([]string(nil), d.sources...)})
		if d.name == name {
			index = i
		}
	}
	if index < 0 {
		start, ok := p.inherited(name)
		if !ok {
			// Nothing restricts the directive now, so adding sources
			// would narrow it instead of widening it.
			return Policy{}, ErrDirective
		}
		out.directives = append(out.directives, directive{name: name, sources: start})
		index = len(out.directives) - 1
	}
	out.directives[index].sources = widen(out.directives[index].sources, sources)
	return out, nil
}

// inherited returns the sources a missing fetch directive takes from its
// nearest fallback, and false when no fallback is set.
func (p Policy) inherited(name string) ([]string, bool) {
	for _, candidate := range fallbacks[name] {
		if sources, ok := p.Sources(candidate); ok {
			return sources, true
		}
	}
	return nil, false
}

// widen adds sources to current, dropping 'none' and repeats.
func widen(current, sources []string) []string {
	if len(sources) > 0 {
		current = slices.DeleteFunc(current, func(s string) bool { return strings.EqualFold(s, "'none'") })
	}
	for _, source := range sources {
		if !containsFold(current, source) {
			current = append(current, source)
		}
	}
	if len(current) == 0 {
		return []string{"'none'"}
	}
	return current
}

// MustWith is With for sources fixed in code; it panics on error.
func (p Policy) MustWith(name string, sources ...string) Policy {
	out, err := p.With(name, sources...)
	if err != nil {
		panic(err)
	}
	return out
}

// Origin returns the host source for an absolute http, https, ws or wss URL:
// its scheme, host and any port, such as "http://audio.example.com". It
// returns ErrSource for anything else, including URLs with credentials or a
// host With would refuse.
func Origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil {
		return "", ErrSource
	}
	source := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	if !hostSource(source) {
		return "", ErrSource
	}
	return source, nil
}

func containsFold(values []string, value string) bool {
	for _, v := range values {
		if strings.EqualFold(v, value) {
			return true
		}
	}
	return false
}

func directiveName(name string) bool {
	if name == "" || name[0] == '-' {
		return false
	}
	for i := 0; i < len(name); i++ {
		if (name[i] < 'a' || name[i] > 'z') && name[i] != '-' {
			return false
		}
	}
	return true
}

// token reports whether a base policy value is printable ASCII without the
// separators that would split a header.
func token(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] <= ' ' || value[i] >= 0x7f || value[i] == ';' || value[i] == ',' {
			return false
		}
	}
	return value != ""
}

func allowedSource(directive, source string) bool {
	switch {
	case source == "'self'":
		return true
	case source == "https:" || source == "wss:" || source == "http:" || source == "ws:":
		return true
	case source == "data:" || source == "blob:":
		return directive == "img-src" || directive == "media-src" || directive == "font-src"
	case strings.HasPrefix(source, "'"):
		return quotedBase64(source) &&
			(strings.HasPrefix(directive, "script-src") || strings.HasPrefix(directive, "style-src"))
	}
	return hostSource(source)
}

// hostSource reports whether source is scheme://host[:port] with a plain
// lowercase host and nothing else.
func hostSource(source string) bool {
	scheme, rest, ok := strings.Cut(source, "://")
	if !ok || (scheme != "http" && scheme != "https" && scheme != "ws" && scheme != "wss") {
		return false
	}
	host, ok := withoutPort(rest)
	if !ok {
		return false
	}
	if inner, bracketed := strings.CutPrefix(host, "["); bracketed {
		inner, closed := strings.CutSuffix(inner, "]")
		return closed && strings.Contains(inner, ":") && only(inner, digits+"abcdef:.")
	}
	return plainHost(host)
}

// withoutPort strips a ":port" of one to five digits from host[:port], and
// reports false for any other port.
func withoutPort(rest string) (string, bool) {
	i := strings.LastIndex(rest, ":")
	if i <= strings.LastIndex(rest, "]") {
		return rest, true
	}
	port := rest[i+1:]
	return rest[:i], port != "" && len(port) <= 5 && only(port, digits)
}

// plainHost reports whether host is a lowercase ASCII name or IPv4 address.
func plainHost(host string) bool {
	return host != "" && len(host) <= 253 && host[0] != '.' && host[0] != '-' && !strings.Contains(host, "..") &&
		only(host, lower+digits+"-._")
}

const (
	digits = "0123456789"
	lower  = "abcdefghijklmnopqrstuvwxyz"
	upper  = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
)

// only reports whether every byte of s is in set. It is true for "".
func only(s, set string) bool { return strings.Trim(s, set) == "" }

// quotedBase64 reports whether source is a nonce or hash source: a known
// prefix, base64 characters and a closing quote.
func quotedBase64(source string) bool {
	for _, prefix := range []string{"'nonce-", "'sha256-", "'sha384-", "'sha512-"} {
		if body, ok := strings.CutPrefix(source, prefix); ok {
			body, closed := strings.CutSuffix(body, "'")
			return closed && body != "" && only(body, upper+lower+digits+"+/-_=")
		}
	}
	return false
}
