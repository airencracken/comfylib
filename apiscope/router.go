// SPDX-License-Identifier: AGPL-3.0-or-later

package apiscope

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

type grantKey struct{}

// WithGrant records the grant of the key that authenticated a request. An
// app's authentication middleware calls it after verifying the key; nothing
// else should.
func WithGrant(ctx context.Context, g Grant) context.Context {
	return context.WithValue(ctx, grantKey{}, g)
}

// GrantFrom returns the grant recorded by WithGrant, or the zero Grant when
// the request was not authenticated with a key.
func GrantFrom(ctx context.Context) Grant {
	g, _ := ctx.Value(grantKey{}).(Grant)
	return g
}

// Route is one API route and the scope it requires.
type Route struct {
	Method string
	Path   string
	Scope  string
}

// Pattern returns the route in http.ServeMux form, "METHOD /path".
func (r Route) Pattern() string { return r.Method + " " + r.Path }

// Refusal describes a request the router turned away. The router has already
// set WWW-Authenticate and Cache-Control when it is passed to Router.Refuse.
type Refusal struct {
	// Status is 401 or 403.
	Status int
	// Code is the RFC 6750 error code: "", "invalid_token" or
	// "insufficient_scope".
	Code string
	// Scope is the scope the route needs, set for insufficient_scope.
	Scope string
	// Message explains the refusal in plain language.
	Message string
}

// Router serves an app's API routes, each behind the one scope it declares.
//
// Set, Prefix and Realm must be set before the first Handle. The router is
// mounted at Prefix in the app's mux and only ever dispatches to routes
// registered on it, so an API path nobody declared a scope for gets 404 or
// 405 rather than a handler.
type Router struct {
	// Set is the app's declared scopes.
	Set *Set
	// Prefix is the path every route lives under, such as "/api/v1/".
	Prefix string
	// Realm names the app in the WWW-Authenticate challenge.
	Realm string
	// Bearer tells a missing token from a malformed or rejected one, so the
	// challenge can say error="invalid_token". It should match how the app
	// reads tokens; the zero value reads Authorization: Bearer only.
	Bearer Bearer
	// Refuse writes the body of a refusal, for apps whose API answers in
	// JSON. Nil writes Message as plain text.
	Refuse func(w http.ResponseWriter, r *http.Request, refusal Refusal)

	mu     sync.Mutex
	mux    *http.ServeMux
	routes []Route
}

// Handle registers handler for pattern, which must name a method and a path
// under Prefix, such as "GET /api/v1/files/{id}". scope must be declared in
// Set. A route cannot be registered without a scope; mistakes panic, the
// same way http.ServeMux treats an invalid pattern.
func (rt *Router) Handle(pattern, scope string, handler http.Handler) {
	route := rt.route(pattern, scope)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.mux == nil {
		rt.mux = http.NewServeMux()
	}
	rt.mux.Handle(route.Pattern(), rt.Require(scope, handler))
	rt.routes = append(rt.routes, route)
}

// HandleFunc is Handle for a handler function.
func (rt *Router) HandleFunc(pattern, scope string, handler http.HandlerFunc) {
	rt.Handle(pattern, scope, handler)
}

func (rt *Router) route(pattern, scope string) Route {
	if rt.Set == nil || !strings.HasPrefix(rt.Prefix, "/") || !strings.HasSuffix(rt.Prefix, "/") {
		panic("apiscope: set Router.Set and a Prefix such as /api/v1/ before Handle")
	}
	method, path, ok := strings.Cut(pattern, " ")
	if !ok || !validMethod(method) || !strings.HasPrefix(path, rt.Prefix) || strings.ContainsAny(path, " \t") {
		panic(fmt.Sprintf("apiscope: route %q must be \"METHOD %s...\"", pattern, rt.Prefix))
	}
	return Route{Method: method, Path: path, Scope: scope}
}

func validMethod(method string) bool {
	if method == "" {
		return false
	}
	for i := 0; i < len(method); i++ {
		if method[i] < 'A' || method[i] > 'Z' {
			return false
		}
	}
	return true
}

// Routes returns every registered route in registration order.
func (rt *Router) Routes() []Route {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]Route(nil), rt.routes...)
}

// ServeHTTP dispatches to the registered route matching the request.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt.mu.Lock()
	mux := rt.mux
	rt.mu.Unlock()
	if mux == nil {
		http.NotFound(w, r)
		return
	}
	mux.ServeHTTP(w, r)
}

// Require wraps next so it runs only for a request whose key holds scope.
// Routes registered with Handle already use it; call it directly only for
// key-authenticated paths outside the router, such as media downloads.
func (rt *Router) Require(scope string, next http.Handler) http.Handler {
	if rt.Set == nil {
		panic("apiscope: Router.Set is required")
	}
	if _, ok := rt.Set.Lookup(scope); !ok {
		panic(fmt.Sprintf("apiscope: scope %q is not declared", scope))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		grant := GrantFrom(r.Context())
		if !grant.Valid() || grant.set != rt.Set {
			rt.unauthorized(w, r)
			return
		}
		if !grant.Has(scope) {
			rt.insufficient(w, r, scope)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (rt *Router) unauthorized(w http.ResponseWriter, r *http.Request) {
	refusal := Refusal{
		Status:  http.StatusUnauthorized,
		Message: "This needs an API key. Send it as Authorization: Bearer <key>.",
	}
	if rt.Bearer.Presented(r) {
		refusal.Code = "invalid_token"
		refusal.Message = "That API key was not recognised. It may have been revoked or have expired."
	}
	rt.refuse(w, r, refusal)
}

func (rt *Router) insufficient(w http.ResponseWriter, r *http.Request, scope string) {
	declared, _ := rt.Set.Lookup(scope)
	rt.refuse(w, r, Refusal{
		Status: http.StatusForbidden,
		Code:   "insufficient_scope",
		Scope:  scope,
		Message: fmt.Sprintf("This API key does not allow that. It needs the %q permission (scope %q); create a key that includes it.",
			declared.Label, scope),
	})
}

func (rt *Router) refuse(w http.ResponseWriter, r *http.Request, refusal Refusal) {
	w.Header().Set("WWW-Authenticate", Challenge(rt.Realm, refusal.Code, refusal.Scope))
	w.Header().Set("Cache-Control", "no-store")
	if rt.Refuse != nil {
		rt.Refuse(w, r, refusal)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(refusal.Status)
	_, _ = w.Write([]byte(refusal.Message + "\n"))
}

// Challenge formats an RFC 6750 WWW-Authenticate value. code and scope are
// optional; realm is always included.
func Challenge(realm, code, scope string) string {
	var b strings.Builder
	b.WriteString(`Bearer realm=`)
	b.WriteString(quote(realm))
	if code != "" {
		b.WriteString(`, error=`)
		b.WriteString(quote(code))
	}
	if scope != "" {
		b.WriteString(`, scope=`)
		b.WriteString(quote(scope))
	}
	return b.String()
}

// quote renders an RFC 9110 quoted-string, dropping characters that may not
// appear in one so a realm can never split the header.
func quote(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\t' || (c >= 0x20 && c < 0x7f):
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}
