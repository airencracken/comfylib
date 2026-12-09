// SPDX-License-Identifier: AGPL-3.0-or-later

// Package apiscopetest checks, from an app's own route-table tests, that every
// API route declares a scope and enforces exactly that scope through the
// app's real middleware.
package apiscopetest

import (
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/apiscope"
)

// ProbeValue fills every wildcard when a route is probed. Apps should never
// have a record with this identifier, so a probe that gets past the scope
// check finds nothing to change.
const ProbeValue = "apiscope-probe"

// Probe sends method and path through the app's real handler, authenticated
// with a key holding grant, or with no key at all when grant is the zero
// Grant, and returns the response. Apps usually create a real key with the
// grant's String() as its stored scopes.
//
// An app that cannot issue a key holding no scopes at all, because its store
// refuses one, returns nil for an empty grant and that probe is skipped. Nil
// for any other grant is a failure.
type Probe func(t testing.TB, method, path string, grant apiscope.Grant) *http.Response

var wildcard = regexp.MustCompile(`\{[^}/]*\}`)

// Path turns a route's pattern path into a concrete path, filling wildcards
// with ProbeValue and dropping a trailing {$}.
func Path(route apiscope.Route) string {
	path := strings.TrimSuffix(route.Path, "{$}")
	return wildcard.ReplaceAllString(path, ProbeValue)
}

// Coverage probes every route on router and fails t unless each one:
// refuses a request with no key with 401 and a Bearer challenge; refuses a
// key with no scopes, and a key with every scope but its own, with 403
// error="insufficient_scope" naming its scope; and lets a key with only its
// scope past the scope check.
func Coverage(t testing.TB, router *apiscope.Router, probe Probe) {
	t.Helper()
	routes := router.Routes()
	if len(routes) == 0 {
		t.Fatal("apiscopetest: the router has no routes")
	}
	for _, route := range routes {
		path := Path(route)
		name := route.Method + " " + path
		check(t, probe, route.Method, path, apiscope.Grant{}, func(res *http.Response) { expectUnauthorized(t, name, res) })
		for _, grant := range []apiscope.Grant{router.Set.None(), router.Set.All().Without(route.Scope)} {
			check(t, probe, route.Method, path, grant, func(res *http.Response) {
				if res == nil && grant.Empty() {
					return
				}
				expectInsufficient(t, name, route.Scope, res)
			})
		}
		check(t, probe, route.Method, path, router.Set.MustGrant(route.Scope), func(res *http.Response) { expectAllowed(t, name, res) })
	}
}

// Declared fails t for every pattern under router.Prefix that the router
// does not serve. Apps pass every pattern they register on their own mux, so
// an API route added there, outside the router and without a scope, fails
// the build.
func Declared(t testing.TB, router *apiscope.Router, patterns []string) {
	t.Helper()
	known := map[string]bool{}
	for _, route := range router.Routes() {
		known[route.Pattern()] = true
	}
	var missing []string
	for _, pattern := range patterns {
		_, path, ok := strings.Cut(pattern, " ")
		if !ok {
			path = pattern
		}
		if strings.HasPrefix(path, router.Prefix) && !known[pattern] {
			missing = append(missing, pattern)
		}
	}
	sort.Strings(missing)
	for _, pattern := range missing {
		t.Errorf("apiscopetest: %s is under %s but has no declared scope; register it on the scoped router", pattern, router.Prefix)
	}
}

// drain reads the start of a body for a failure message; Coverage closes it.
func drain(res *http.Response) string {
	if res == nil || res.Body == nil {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	return string(body)
}

// check sends one probe, hands the response to expect and closes its body.
func check(t testing.TB, probe Probe, method, path string, grant apiscope.Grant, expect func(*http.Response)) {
	t.Helper()
	res := probe(t, method, path, grant)
	if res != nil && res.Body != nil {
		defer func() { _ = res.Body.Close() }()
	}
	expect(res)
}

func expectUnauthorized(t testing.TB, name string, res *http.Response) {
	t.Helper()
	if res == nil {
		t.Errorf("%s with no key: no response", name)
		return
	}
	body := drain(res)
	challenged := res.StatusCode == http.StatusUnauthorized && strings.HasPrefix(res.Header.Get("WWW-Authenticate"), "Bearer ")
	if !challenged {
		t.Errorf("%s with no key: got %d %q, want 401 with a Bearer challenge\n%s",
			name, res.StatusCode, res.Header.Get("WWW-Authenticate"), body)
	}
}

func expectInsufficient(t testing.TB, name, scope string, res *http.Response) {
	t.Helper()
	if res == nil {
		t.Errorf("%s without scope %s: no response", name, scope)
		return
	}
	body := drain(res)
	challenge := res.Header.Get("WWW-Authenticate")
	refused := res.StatusCode == http.StatusForbidden &&
		strings.Contains(challenge, `error="insufficient_scope"`) &&
		strings.Contains(challenge, `scope="`+scope+`"`)
	if !refused {
		t.Errorf("%s without scope %s: got %d %q, want 403 insufficient_scope for %q\n%s",
			name, scope, res.StatusCode, challenge, scope, body)
	}
}

func expectAllowed(t testing.TB, name string, res *http.Response) {
	t.Helper()
	if res == nil {
		t.Errorf("%s with its scope: no response", name)
		return
	}
	body := drain(res)
	challenge := res.Header.Get("WWW-Authenticate")
	if res.StatusCode == http.StatusUnauthorized ||
		(res.StatusCode == http.StatusForbidden && strings.Contains(challenge, "insufficient_scope")) {
		t.Errorf("%s with its scope: refused with %d %q\n%s", name, res.StatusCode, challenge, body)
	}
}
