// SPDX-License-Identifier: AGPL-3.0-or-later

package jointest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
)

// Route is one API route CheckRoutes calls.
type Route struct {
	Method, Path string
}

// RoutesSetup describes an app's routes to CheckRoutes.
type RoutesSetup struct {
	// Handler is the app's real handler, such as its whole mux, with the
	// Pages mounted. Required.
	Handler http.Handler
	// Requests and Pages are the app's own. Required.
	Requests *join.Requests
	Pages    *join.Pages
	// Open puts the app in a mode that accepts requests, such as setting
	// the sign-up mode to requests. Required.
	Open func(t *testing.T)
	// SignIn signs in through the app's real sign-in route and returns
	// every cookie the response set, with no redirect followed. Required.
	SignIn func(t *testing.T, username, password string) []*http.Cookie
	// MemberRoutes are GET paths a signed-in member sees content on, such
	// as "/" or "/gallery". The first must answer 200 to a member. Required.
	MemberRoutes []string
	// APIRoutes are routes that take an API credential. Each must answer a
	// pending account 401 or 403.
	APIRoutes []Route
	// APICredential arranges the strongest credential the app's API
	// accepts for an account, bypassing the app's pages (for example by
	// inserting an API key row), and returns what adds it to a request.
	// Required when APIRoutes is not empty.
	APICredential func(t *testing.T, id int64) func(*http.Request)
	// Owner is an owner's account id, used to approve requests. Required.
	Owner int64
	// Privileged reports whether an account is an owner or administrator.
	// Required.
	Privileged func(t *testing.T, id int64) bool
	// Advance moves the clock Requests uses forward by d. Required.
	Advance func(t *testing.T, d time.Duration)
	// Forbidden are strings that must appear on no page a requester sees:
	// private data such as members' names or the household's content.
	Forbidden []string
}

// browser is a minimal cookie-keeping client for the checks.
type browser struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]*http.Cookie
}

type response struct {
	status   int
	location string
	body     string
}

func newBrowser(t *testing.T, h http.Handler) *browser {
	return &browser{t: t, h: h, cookies: map[string]*http.Cookie{}}
}

func (b *browser) keep(cookies []*http.Cookie) {
	for _, c := range cookies {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
			continue
		}
		b.cookies[c.Name] = c
	}
}

func (b *browser) do(method, path string, form url.Values, decorate func(*http.Request)) response {
	b.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, "http://join.test"+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Origin", "http://join.test")
	}
	for _, c := range b.cookies {
		req.Header.Add("Cookie", c.Name+"="+c.Value)
	}
	if decorate != nil {
		decorate(req)
	}
	rec := httptest.NewRecorder()
	b.h.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }() // a recorder body cannot fail to close
	data, err := io.ReadAll(res.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	b.keep(res.Cookies())
	return response{status: res.StatusCode, location: res.Header.Get("Location"), body: string(data)}
}

var hiddenCSRF = regexp.MustCompile(`name="` + join.CSRFField + `" value="([^"]+)"`)

func csrfFrom(t *testing.T, body string) string {
	t.Helper()
	m := hiddenCSRF.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no %s field on the page:\n%s", join.CSRFField, body)
	}
	return m[1]
}

func (s RoutesSetup) forbidden(t *testing.T, name string, r response) {
	t.Helper()
	for _, secret := range s.Forbidden {
		if secret != "" && strings.Contains(r.body, secret) {
			t.Errorf("%s: the page contains the private string %q", name, secret)
		}
	}
}

// request submits the form as a new browser and returns it holding the
// waiting ticket, and the new request.
func (s RoutesSetup) request(t *testing.T, username string) (*browser, join.Request) {
	t.Helper()
	b := newBrowser(t, s.Handler)
	form := b.do(http.MethodGet, s.Pages.Prefix(), nil, nil)
	if form.status != http.StatusOK || !strings.Contains(form.body, `name="username"`) {
		t.Fatalf("GET %s = %d without the form", s.Pages.Prefix(), form.status)
	}
	s.forbidden(t, "request form", form)
	sent := b.do(http.MethodPost, s.Pages.Prefix(), url.Values{
		join.CSRFField: {csrfFrom(t, form.body)}, "username": {username},
		"password": {Password}, "confirm": {Password}, "message": {"Hi, it's " + username},
	}, nil)
	if sent.status != http.StatusSeeOther || sent.location != s.Pages.WaitingPath() {
		t.Fatalf("POST %s = %d to %q, want 303 to %s:\n%s", s.Pages.Prefix(), sent.status, sent.location, s.Pages.WaitingPath(), sent.body)
	}
	for _, r := range s.list(t) {
		if r.Username == username {
			return b, r
		}
	}
	t.Fatalf("the request from %s is not in the queue", username)
	return nil, join.Request{}
}

func (s RoutesSetup) list(t *testing.T) []join.Request {
	t.Helper()
	list, err := s.Requests.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// pendingRefused checks that a browser holding a pending account's
// credentials sees only the waiting page on member routes, and refusals on
// API routes.
func (s RoutesSetup) pendingRefused(t *testing.T, name string, b *browser) {
	t.Helper()
	for _, path := range s.MemberRoutes {
		r := b.do(http.MethodGet, path, nil, nil)
		if r.status != http.StatusSeeOther || r.location != s.Pages.WaitingPath() {
			t.Errorf("%s: GET %s = %d to %q, want 303 to the waiting page", name, path, r.status, r.location)
		}
	}
	for _, route := range s.APIRoutes {
		if r := b.do(route.Method, route.Path, nil, nil); r.status != http.StatusUnauthorized && r.status != http.StatusForbidden {
			t.Errorf("%s: %s %s = %d, want 401 or 403", name, route.Method, route.Path, r.status)
		}
	}
}

// noMemberAccess checks that a browser has no member access and is not sent
// to the waiting page either.
func (s RoutesSetup) noMemberAccess(t *testing.T, name string, b *browser) {
	t.Helper()
	for _, path := range s.MemberRoutes {
		r := b.do(http.MethodGet, path, nil, nil)
		if r.status == http.StatusOK || r.location == s.Pages.WaitingPath() {
			t.Errorf("%s: GET %s = %d to %q, want the app's signed-out answer", name, path, r.status, r.location)
		}
	}
}

func (s RoutesSetup) signIn(t *testing.T, username string) *browser {
	t.Helper()
	b := newBrowser(t, s.Handler)
	b.keep(s.SignIn(t, username, Password))
	return b
}

// CheckRoutes proves an app's routes keep the join promises: the form
// refuses posts without its CSRF token; a pending account, whether it just
// asked or signed in later, sees only the waiting page on every member
// route and is refused by every API route even with a credential planted
// for it; withdrawing needs the waiting page's token; an approved account
// is an ordinary member who signs in; declined and expired accounts are
// gone and their usernames free; and a replayed decision changes nothing.
func CheckRoutes(t *testing.T, s RoutesSetup) {
	t.Helper()
	if s.Handler == nil || s.Requests == nil || s.Pages == nil || s.Open == nil || s.SignIn == nil || len(s.MemberRoutes) == 0 ||
		s.Privileged == nil || s.Advance == nil || s.Owner <= 0 || (len(s.APIRoutes) > 0 && s.APICredential == nil) {
		t.Fatal("jointest: RoutesSetup is missing a required field")
	}
	s.Open(t)
	t.Run("the form needs its token", func(t *testing.T) { s.checkCSRF(t) })
	t.Run("a pending account sees only the waiting page", func(t *testing.T) { s.checkPending(t) })
	t.Run("withdrawing needs the waiting page's token", func(t *testing.T) { s.checkWithdraw(t) })
	t.Run("approve makes an ordinary member", func(t *testing.T) { s.checkApprove(t) })
	t.Run("decline deletes", func(t *testing.T) { s.checkDecline(t) })
	t.Run("expiry deletes", func(t *testing.T) { s.checkExpiry(t) })
}

func (s RoutesSetup) checkCSRF(t *testing.T) {
	before := len(s.list(t))
	b := newBrowser(t, s.Handler)
	form := b.do(http.MethodGet, s.Pages.Prefix(), nil, nil)
	values := url.Values{"username": {"csrfless1"}, "password": {Password}, "confirm": {Password}}
	if r := b.do(http.MethodPost, s.Pages.Prefix(), values, nil); r.status != http.StatusForbidden {
		t.Errorf("a post without the token = %d, want 403", r.status)
	}
	values.Set(join.CSRFField, csrfFrom(t, form.body))
	stranger := newBrowser(t, s.Handler)
	if r := stranger.do(http.MethodPost, s.Pages.Prefix(), values, nil); r.status != http.StatusForbidden {
		t.Errorf("a post with another browser's token = %d, want 403", r.status)
	}
	if after := len(s.list(t)); after != before {
		t.Fatalf("refused posts made %d requests", after-before)
	}
}

func (s RoutesSetup) checkPending(t *testing.T) {
	b, r := s.request(t, "joiner1")
	page := b.do(http.MethodGet, s.Pages.WaitingPath(), nil, nil)
	if page.status != http.StatusOK || !strings.Contains(page.body, "waiting for an owner to approve it") {
		t.Fatalf("the waiting page = %d:\n%s", page.status, page.body)
	}
	s.forbidden(t, "waiting page", page)
	s.pendingRefused(t, "just asked", b)
	s.pendingRefused(t, "signed in", s.signIn(t, "joiner1"))
	if len(s.APIRoutes) > 0 {
		credential := s.APICredential(t, r.ID)
		bare := newBrowser(t, s.Handler)
		for _, route := range s.APIRoutes {
			if res := bare.do(route.Method, route.Path, nil, credential); res.status != http.StatusUnauthorized && res.status != http.StatusForbidden {
				t.Errorf("a pending account's API credential: %s %s = %d, want 401 or 403", route.Method, route.Path, res.status)
			}
		}
	}
}

func (s RoutesSetup) checkWithdraw(t *testing.T) {
	b, r := s.request(t, "joiner2")
	page := b.do(http.MethodGet, s.Pages.WaitingPath(), nil, nil)
	withdraw := s.Pages.Prefix() + "/withdraw"
	if res := b.do(http.MethodPost, withdraw, url.Values{}, nil); res.status != http.StatusForbidden {
		t.Errorf("withdrawing without the token = %d, want 403", res.status)
	}
	if got, err := s.Requests.Lookup(context.Background(), r.ID); err != nil || got.State != join.Pending {
		t.Fatalf("a refused withdrawal changed the request: %+v, %v", got, err)
	}
	if res := b.do(http.MethodPost, withdraw, url.Values{join.CSRFField: {csrfFrom(t, page.body)}}, nil); res.status != http.StatusOK {
		t.Fatalf("withdrawing = %d", res.status)
	}
	if _, err := s.Requests.Lookup(context.Background(), r.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("a withdrawn request must be deleted, got %v", err)
	}
	s.noMemberAccess(t, "withdrawn", s.signIn(t, "joiner2"))
}

func (s RoutesSetup) checkApprove(t *testing.T) {
	b, r := s.request(t, "joiner3")
	if err := s.Requests.Approve(context.Background(), r.Key(), s.Owner); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if s.Privileged(t, r.ID) {
		t.Fatal("an approved account must never be an owner or administrator")
	}
	if got, err := s.Requests.Lookup(context.Background(), r.ID); err != nil || !got.JoinedByRequest() || got.Approver != s.Owner || got.Message != r.Message {
		t.Fatalf("the approved account must keep its record: %+v, %v", got, err)
	}
	if page := b.do(http.MethodGet, s.Pages.WaitingPath(), nil, nil); !strings.Contains(page.body, "approved") {
		t.Errorf("the waiting page after approval does not say so:\n%s", page.body)
	}
	member := s.signIn(t, "joiner3")
	if res := member.do(http.MethodGet, s.MemberRoutes[0], nil, nil); res.status != http.StatusOK {
		t.Fatalf("an approved member: GET %s = %d to %q, want 200", s.MemberRoutes[0], res.status, res.location)
	}
	if err := s.Requests.Decide(context.Background(), join.Decision{Key: r.Key(), Action: join.Decline}, s.Owner); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("declining an approved member = %v, want ErrNotFound", err)
	}
	if res := s.signIn(t, "joiner3").do(http.MethodGet, s.MemberRoutes[0], nil, nil); res.status != http.StatusOK {
		t.Fatal("a decline replayed on an approved member removed the member")
	}
}

func (s RoutesSetup) checkDecline(t *testing.T) {
	stale, r := s.request(t, "joiner4")
	if err := s.Requests.Decline(context.Background(), r.Key()); err != nil {
		t.Fatalf("Decline: %v", err)
	}
	if _, err := s.Requests.Lookup(context.Background(), r.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("a declined account must be deleted, got %v", err)
	}
	s.noMemberAccess(t, "declined", s.signIn(t, "joiner4"))
	for _, action := range []join.Action{join.Approve, join.Decline} {
		if err := s.Requests.Decide(context.Background(), join.Decision{Key: r.Key(), Action: action}, s.Owner); !errors.Is(err, join.ErrNotFound) {
			t.Fatalf("a replayed %s on a declined request = %v, want ErrNotFound", action, err)
		}
	}
	// The username is free again, and the new request may well take the
	// declined one's id in the same second. Nothing made for the declined
	// request may act on it.
	_, again := s.request(t, "joiner4")
	if again.Nonce == r.Nonce {
		t.Fatal("a new request reused the declined request's nonce")
	}
	if page := stale.do(http.MethodGet, s.Pages.WaitingPath(), nil, nil); strings.Contains(page.body, "waiting for an owner") {
		t.Error("the declined request's ticket opened the new request")
	}
	s.noMemberAccess(t, "declined request's ticket", stale)
	for _, action := range []join.Action{join.Approve, join.Decline} {
		if err := s.Requests.Decide(context.Background(), join.Decision{Key: join.Key{ID: again.ID, Nonce: r.Nonce}, Action: action}, s.Owner); !errors.Is(err, join.ErrNotFound) {
			t.Fatalf("a %s with the declined request's nonce = %v, want ErrNotFound", action, err)
		}
	}
	if got, err := s.Requests.Lookup(context.Background(), again.ID); err != nil || got.State != join.Pending || got.Nonce != again.Nonce {
		t.Fatalf("a stale decision changed the new request: %+v, %v", got, err)
	}
	if err := s.Requests.Decline(context.Background(), again.Key()); err != nil {
		t.Fatal(err)
	}
}

func (s RoutesSetup) checkExpiry(t *testing.T) {
	b, r := s.request(t, "joiner5")
	s.Advance(t, join.Lifetime)
	if err := s.Requests.Approve(context.Background(), r.Key(), s.Owner); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("approving an expired request = %v, want ErrNotFound", err)
	}
	s.noMemberAccess(t, "expired before the sweep", b)
	n, err := s.Requests.Expire(context.Background())
	if err != nil || n < 1 {
		t.Fatalf("Expire = %d, %v; want at least the one request", n, err)
	}
	if _, err := s.Requests.Lookup(context.Background(), r.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("an expired account must be deleted, got %v", err)
	}
	s.noMemberAccess(t, "expired", s.signIn(t, "joiner5"))
	if left := s.list(t); len(left) != 0 {
		t.Fatalf("%d requests still listed after expiry", len(left))
	}
}
