// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/ratelimit"
)

type site struct {
	*fixture
	pages *join.Pages
	jar   map[string]*http.Cookie
}

func newSite(t *testing.T, edit ...func(*join.PagesConfig)) *site {
	t.Helper()
	f := newFixture(t)
	cfg := join.PagesConfig{Prefix: "/join", SignIn: "/login", Cookie: "testapp", Site: "The Millers",
		RateKey: func(*http.Request) string { return "client" },
		Limiter: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 100, Interval: time.Hour}),
		Page:    join.Page{Stylesheets: []string{"/static/app.css", "https://evil.example/x.css"}}}
	for _, e := range edit {
		e(&cfg)
	}
	pages, err := f.requests.Pages(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &site{fixture: f, pages: pages, jar: map[string]*http.Cookie{}}
}

type answer struct {
	status  int
	header  http.Header
	body    string
	cookies []*http.Cookie
}

func (s *site) do(t *testing.T, method, path string, form url.Values) answer {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, "http://site.test"+path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for _, c := range s.jar {
		req.Header.Add("Cookie", c.Name+"="+c.Value)
	}
	rec := httptest.NewRecorder()
	s.pages.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }() // a recorder body cannot fail to close
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range res.Cookies() {
		if c.MaxAge < 0 {
			delete(s.jar, c.Name)
		} else {
			s.jar[c.Name] = c
		}
	}
	return answer{status: res.StatusCode, header: res.Header, body: string(data), cookies: res.Cookies()}
}

var csrfField = regexp.MustCompile(`name="comfy_join_csrf" value="([^"]+)"`)

func token(t *testing.T, body string) string {
	t.Helper()
	m := csrfField.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no CSRF field in:\n%s", body)
	}
	return m[1]
}

func (s *site) ask(t *testing.T, name string) answer {
	t.Helper()
	form := s.do(t, http.MethodGet, "/join", nil)
	return s.do(t, http.MethodPost, "/join", url.Values{join.CSRFField: {token(t, form.body)}, "username": {name},
		"password": {goodPassword}, "confirm": {goodPassword}, "message": {"I'm the cousin"}})
}

func TestPagesConfigIsChecked(t *testing.T) {
	f := newFixture(t)
	good := func() join.PagesConfig {
		return join.PagesConfig{Prefix: "/join", SignIn: "/login", Cookie: "app", RateKey: func(*http.Request) string { return "" }}
	}
	if _, err := f.requests.Pages(good()); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*join.PagesConfig){
		"no prefix":       func(c *join.PagesConfig) { c.Prefix = "" },
		"root prefix":     func(c *join.PagesConfig) { c.Prefix = "/" },
		"trailing slash":  func(c *join.PagesConfig) { c.Prefix = "/join/" },
		"relative prefix": func(c *join.PagesConfig) { c.Prefix = "join" },
		"query prefix":    func(c *join.PagesConfig) { c.Prefix = "/join?x=1" },
		"remote sign-in":  func(c *join.PagesConfig) { c.SignIn = "https://evil.example/login" },
		"bad cookie":      func(c *join.PagesConfig) { c.Cookie = "App Name" },
		"no rate key":     func(c *join.PagesConfig) { c.RateKey = nil },
	} {
		c := good()
		edit(&c)
		if _, err := f.requests.Pages(c); !errors.Is(err, join.ErrConfig) {
			t.Errorf("%s: Pages = %v, want ErrConfig", name, err)
		}
	}
}

func TestFormIsClosedOutsideRequestsMode(t *testing.T) {
	s := newSite(t)
	for _, mode := range []join.Mode{join.ModeOpen, join.ModeInviteOnly, join.ModeClosed} {
		s.setMode(mode)
		if a := s.do(t, http.MethodGet, "/join", nil); a.status != http.StatusNotFound || strings.Contains(a.body, `name="password"`) {
			t.Errorf("%s: GET /join = %d", mode, a.status)
		}
	}
	s.setMode(join.ModeRequests)
	form := s.do(t, http.MethodGet, "/join", nil)
	s.setMode(join.ModeClosed)
	a := s.do(t, http.MethodPost, "/join", url.Values{join.CSRFField: {token(t, form.body)}, "username": {"joiner"},
		"password": {goodPassword}, "confirm": {goodPassword}})
	if a.status != http.StatusNotFound {
		t.Fatalf("a post after closing = %d", a.status)
	}
}

func TestAskingSendsTheRequesterToTheWaitingPage(t *testing.T) {
	s := newSite(t)
	form := s.do(t, http.MethodGet, "/join", nil)
	if form.status != http.StatusOK || !strings.Contains(form.body, "The Millers") {
		t.Fatalf("GET /join = %d", form.status)
	}
	checkPageHeaders(t, form)
	if strings.Contains(form.body, "evil.example") || !strings.Contains(form.body, `href="/static/app.css"`) {
		t.Error("only local stylesheets may load")
	}
	formCookie := s.jar["testapp_join_form"]
	if formCookie == nil || !formCookie.HttpOnly || formCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("form cookie = %+v", formCookie)
	}
	a := s.do(t, http.MethodPost, "/join", url.Values{join.CSRFField: {token(t, form.body)}, "username": {"joiner"},
		"password": {goodPassword}, "confirm": {goodPassword}, "message": {"I'm the cousin"}})
	if a.status != http.StatusSeeOther || a.header.Get("Location") != "/join/waiting" {
		t.Fatalf("POST /join = %d to %q:\n%s", a.status, a.header.Get("Location"), a.body)
	}
	wait := s.jar["testapp_join_wait"]
	if wait == nil || !wait.HttpOnly || wait.SameSite != http.SameSiteStrictMode || wait.Path != "/" || wait.MaxAge != 86400 {
		t.Fatalf("waiting cookie = %+v", wait)
	}
	page := s.do(t, http.MethodGet, "/join/waiting", nil)
	for _, want := range []string{"waiting for an owner to approve it", "joiner", "I&#39;m the cousin", "Withdraw", "Sign out"} {
		if !strings.Contains(page.body, want) {
			t.Errorf("the waiting page lacks %q", want)
		}
	}
	checkPageHeaders(t, page)
	if head := s.do(t, http.MethodHead, "/join/waiting", nil); head.status != http.StatusOK || head.body != "" {
		t.Errorf("HEAD = %d with %d bytes", head.status, len(head.body))
	}
}

func checkPageHeaders(t *testing.T, a answer) {
	t.Helper()
	policy := a.header.Get("Content-Security-Policy")
	if !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "script-src") || !strings.Contains(policy, "frame-ancestors 'none'") ||
		!strings.Contains(policy, "form-action 'self'") {
		t.Errorf("Content-Security-Policy = %q", policy)
	}
	if a.header.Get("Cache-Control") != "no-store" || a.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", a.header)
	}
	if strings.Contains(strings.ToLower(a.body), "<script") {
		t.Error("the page has a script element")
	}
}

func TestSecureCookiesUseTheHostPrefix(t *testing.T) {
	s := newSite(t, func(c *join.PagesConfig) { c.Secure = true })
	s.ask(t, "joiner")
	for _, name := range []string{"__Host-testapp_join_form", "__Host-testapp_join_wait"} {
		if c := s.jar[name]; c == nil || !c.Secure || c.Path != "/" || c.Domain != "" {
			t.Errorf("cookie %s = %+v", name, c)
		}
	}
}

func TestFormRefusesPostsWithoutItsToken(t *testing.T) {
	s := newSite(t)
	form := s.do(t, http.MethodGet, "/join", nil)
	good := url.Values{"username": {"joiner"}, "password": {goodPassword}, "confirm": {goodPassword}}
	if a := s.do(t, http.MethodPost, "/join", good); a.status != http.StatusForbidden {
		t.Errorf("no token = %d", a.status)
	}
	good.Set(join.CSRFField, "0"+token(t, form.body)[1:])
	if a := s.do(t, http.MethodPost, "/join", good); a.status != http.StatusForbidden {
		t.Errorf("wrong token = %d", a.status)
	}
	good.Set(join.CSRFField, token(t, form.body))
	s.jar["testapp_join_form"] = jarCookie("testapp_join_form", strings.Repeat("a", 64))
	if a := s.do(t, http.MethodPost, "/join", good); a.status != http.StatusForbidden {
		t.Errorf("another browser's cookie = %d", a.status)
	}
	s.jar["testapp_join_form"] = jarCookie("testapp_join_form", "short")
	if a := s.do(t, http.MethodPost, "/join", good); a.status != http.StatusForbidden {
		t.Errorf("a malformed cookie = %d", a.status)
	}
	if n, _ := s.requests.Count(context.Background()); n != 0 {
		t.Fatalf("refused posts made %d requests", n)
	}
	// A malformed cookie is replaced on the next form.
	s.do(t, http.MethodGet, "/join", nil)
	if c := s.jar["testapp_join_form"]; c == nil || len(c.Value) != 64 {
		t.Fatal("the malformed cookie was kept")
	}
}

func TestFormShowsProblemsAndKeepsWhatWasTyped(t *testing.T) {
	s := newSite(t)
	form := s.do(t, http.MethodGet, "/join", nil)
	post := func(name, message string) answer {
		return s.do(t, http.MethodPost, "/join", url.Values{join.CSRFField: {token(t, form.body)}, "username": {name},
			"password": {goodPassword}, "confirm": {goodPassword}, "message": {message}})
	}
	a := post("alice", "<b>hello</b>")
	if a.status != http.StatusConflict || !strings.Contains(a.body, "That username is already taken.") || !strings.Contains(a.body, "&lt;b&gt;hello") {
		t.Fatalf("a taken username = %d:\n%s", a.status, a.body)
	}
	if a := post("bob\u202e", "x"); a.status != http.StatusBadRequest || strings.Contains(a.body, "\u202e") {
		t.Fatalf("a bidi username = %d", a.status)
	}
	if a := post("bob", strings.Repeat("x", 501)); a.status != http.StatusBadRequest || !strings.Contains(a.body, "500 characters") {
		t.Fatalf("a long message = %d", a.status)
	}
	big := url.Values{join.CSRFField: {token(t, form.body)}, "message": {strings.Repeat("x", 20<<10)}}
	if a := s.do(t, http.MethodPost, "/join", big); a.status != http.StatusRequestEntityTooLarge {
		t.Fatalf("an oversized body = %d", a.status)
	}
}

func TestPausedFormAndRateLimit(t *testing.T) {
	s := newSite(t, func(c *join.PagesConfig) {
		c.Limiter = ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 2, Interval: time.Hour})
	})
	s.ask(t, "one")
	s.jar = map[string]*http.Cookie{}
	s.ask(t, "two")
	s.jar = map[string]*http.Cookie{}
	a := s.ask(t, "three")
	if a.status != http.StatusTooManyRequests || !strings.Contains(a.body, "Too many requests") {
		t.Fatalf("a third request from one client = %d", a.status)
	}
	if n, _ := s.requests.Count(context.Background()); n != 2 {
		t.Fatalf("Count = %d", n)
	}

	p := newSite(t)
	early := p.do(t, http.MethodGet, "/join", nil)
	for i := range join.DefaultLimit {
		if _, err := p.requests.Submit(context.Background(), submission("joiner"+string(rune('a'+i%26))+string(rune('a'+i/26)))); err != nil {
			t.Fatal(err)
		}
	}
	form := p.do(t, http.MethodGet, "/join", nil)
	if form.status != http.StatusOK || !strings.Contains(form.body, "paused") || strings.Contains(form.body, `name="password"`) {
		t.Fatalf("the form at the cap = %d:\n%s", form.status, form.body)
	}
	late := p.do(t, http.MethodPost, "/join", url.Values{join.CSRFField: {token(t, early.body)}, "username": {"alice"},
		"password": {goodPassword}, "confirm": {goodPassword}})
	if a := late; a.status != http.StatusServiceUnavailable || strings.Contains(a.body, "taken") {
		t.Fatalf("a post at the cap = %d", a.status)
	}
}

func TestWaitingPageAfterEachAnswer(t *testing.T) {
	ctx := context.Background()
	s := newSite(t)
	s.ask(t, "joiner")
	list, _ := s.requests.List(ctx)
	if err := s.requests.Approve(ctx, list[0].Key()); err != nil {
		t.Fatal(err)
	}
	a := s.do(t, http.MethodGet, "/join/waiting", nil)
	if !strings.Contains(a.body, "approved") || s.jar["testapp_join_wait"] != nil {
		t.Fatalf("after approval the page = %q and the ticket is %v", a.body, s.jar["testapp_join_wait"])
	}

	d := newSite(t)
	d.ask(t, "joiner")
	list, _ = d.requests.List(ctx)
	if err := d.requests.Decline(ctx, list[0].Key()); err != nil {
		t.Fatal(err)
	}
	if a := d.do(t, http.MethodGet, "/join/waiting", nil); !strings.Contains(a.body, "no longer waiting") || d.jar["testapp_join_wait"] != nil {
		t.Fatalf("after declining the page = %q", a.body)
	}
	if a := d.do(t, http.MethodGet, "/join/waiting", nil); a.status != http.StatusSeeOther || a.header.Get("Location") != "/login" {
		t.Fatalf("without a ticket = %d to %q", a.status, a.header.Get("Location"))
	}

	e := newSite(t)
	e.ask(t, "joiner")
	e.advance(join.Lifetime)
	if a := e.do(t, http.MethodGet, "/join/waiting", nil); a.status != http.StatusSeeOther {
		t.Fatalf("an expired ticket must not open the page, got %d", a.status)
	}
}

func TestWaitingTicketIsBoundToItsRequest(t *testing.T) {
	ctx := context.Background()
	s := newSite(t)
	s.ask(t, "joiner")
	ticket := s.jar["testapp_join_wait"].Value
	list, _ := s.requests.List(ctx)
	if err := s.requests.Decline(ctx, list[0].Key()); err != nil {
		t.Fatal(err)
	}
	// A later request with a new key must not open for the old ticket.
	s.advance(time.Second)
	s.jar = map[string]*http.Cookie{}
	s.ask(t, "joiner")
	s.jar["testapp_join_wait"] = jarCookie("testapp_join_wait", ticket)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Add("Cookie", "testapp_join_wait="+ticket)
	if _, ok := s.pages.Pending(req); ok {
		t.Fatal("the old ticket opened the new request")
	}
	if a := s.do(t, http.MethodGet, "/join/waiting", nil); !strings.Contains(a.body, "no longer waiting") {
		t.Fatal("the old ticket showed a waiting request")
	}
	forged := strings.Repeat("A", join.TicketLength)
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Add("Cookie", "testapp_join_wait="+forged)
	if s.pages.RedirectPending(httptest.NewRecorder(), req) {
		t.Fatal("a forged ticket redirected")
	}
}

func TestWithdrawAndLeave(t *testing.T) {
	ctx := context.Background()
	s := newSite(t)
	s.ask(t, "joiner")
	page := s.do(t, http.MethodGet, "/join/waiting", nil)
	if a := s.do(t, http.MethodPost, "/join/withdraw", url.Values{join.CSRFField: {"forged"}}); a.status != http.StatusForbidden {
		t.Fatalf("withdraw with a forged token = %d", a.status)
	}
	if a := s.do(t, http.MethodPost, "/join/leave", url.Values{}); a.status != http.StatusForbidden {
		t.Fatalf("leave without a token = %d", a.status)
	}
	if n, _ := s.requests.Count(ctx); n != 1 {
		t.Fatal("a refused withdrawal deleted the request")
	}
	tok := token(t, page.body)
	if a := s.do(t, http.MethodPost, "/join/withdraw", url.Values{join.CSRFField: {tok}}); a.status != http.StatusOK || !strings.Contains(a.body, "withdrawn") {
		t.Fatalf("withdraw = %d", a.status)
	}
	if n, _ := s.requests.Count(ctx); n != 0 || s.jar["testapp_join_wait"] != nil {
		t.Fatal("the request or its ticket is still there")
	}
	if a := s.do(t, http.MethodPost, "/join/withdraw", url.Values{join.CSRFField: {tok}}); a.status != http.StatusSeeOther {
		t.Fatalf("a replayed withdrawal without a ticket = %d", a.status)
	}

	l := newSite(t)
	l.ask(t, "joiner")
	page = l.do(t, http.MethodGet, "/join/waiting", nil)
	a := l.do(t, http.MethodPost, "/join/leave", url.Values{join.CSRFField: {token(t, page.body)}})
	if a.status != http.StatusSeeOther || a.header.Get("Location") != "/login" || l.jar["testapp_join_wait"] != nil {
		t.Fatalf("leave = %d to %q", a.status, a.header.Get("Location"))
	}
	if n, _ := l.requests.Count(ctx); n != 1 {
		t.Fatal("signing out deleted the request")
	}
}

func TestSignedInSendsOnlyPendingAccountsToTheWaitingPage(t *testing.T) {
	s := newSite(t)
	r := s.submit(t, "joiner")
	rec := httptest.NewRecorder()
	if err := s.pages.SignedIn(rec, httptest.NewRequest(http.MethodPost, "/login", nil), r.ID); err != nil {
		t.Fatal(err)
	}
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/join/waiting" || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("SignedIn = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	for name, id := range map[string]int64{"member": s.member, "unknown": 999, "zero": 0} {
		rec := httptest.NewRecorder()
		if err := s.pages.SignedIn(rec, httptest.NewRequest(http.MethodPost, "/login", nil), id); !errors.Is(err, join.ErrNotFound) ||
			len(rec.Result().Cookies()) != 0 || rec.Header().Get("Location") != "" {
			t.Errorf("SignedIn(%s) = %v and wrote %d cookies", name, err, len(rec.Result().Cookies()))
		}
	}
	s.advance(join.Lifetime)
	if err := s.pages.SignedIn(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/login", nil), r.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("SignedIn for an expired request = %v", err)
	}
}

func TestRoutesAndMethods(t *testing.T) {
	s := newSite(t)
	for _, tc := range []struct {
		method, path string
		status       int
		allow        string
	}{
		{http.MethodPut, "/join", http.StatusMethodNotAllowed, "GET, HEAD, POST"},
		{http.MethodDelete, "/join/", http.StatusMethodNotAllowed, "GET, HEAD, POST"},
		{http.MethodPost, "/join/waiting", http.StatusMethodNotAllowed, "GET, HEAD"},
		{http.MethodGet, "/join/withdraw", http.StatusMethodNotAllowed, "POST"},
		{http.MethodGet, "/join/leave", http.StatusMethodNotAllowed, "POST"},
		{http.MethodGet, "/join/other", http.StatusNotFound, ""},
		{http.MethodGet, "/joinx", http.StatusNotFound, ""},
		{http.MethodGet, "/elsewhere", http.StatusNotFound, ""},
		{http.MethodGet, "/join/", http.StatusOK, ""},
	} {
		a := s.do(t, tc.method, tc.path, nil)
		if a.status != tc.status || a.header.Get("Allow") != tc.allow {
			t.Errorf("%s %s = %d (Allow %q), want %d (%q)", tc.method, tc.path, a.status, a.header.Get("Allow"), tc.status, tc.allow)
		}
	}
}

func TestLayoutWrapsThePages(t *testing.T) {
	var titles []string
	s := newSite(t, func(c *join.PagesConfig) {
		c.Layout = func(w http.ResponseWriter, _ *http.Request, status int, title string, content template.HTML) {
			titles = append(titles, title)
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "<app-shell>"+string(content)+"</app-shell>")
		}
	})
	a := s.do(t, http.MethodGet, "/join", nil)
	if !strings.HasPrefix(a.body, "<app-shell><section") || len(titles) != 1 || titles[0] != "Ask to join" || a.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Layout was not used: %q, %v", a.body, titles)
	}
}

func TestStoreFailuresAreServerErrors(t *testing.T) {
	s := newSite(t)
	s.requests, _ = join.New(join.Config{Store: failing{}, Mode: func(context.Context) (join.Mode, error) { return join.ModeRequests, nil },
		Hash: func(string) (string, error) { return "h", nil }, Username: func(string) error { return nil }, Secret: secret, Log: slog.New(slog.DiscardHandler)})
	pages, err := s.requests.Pages(join.PagesConfig{Prefix: "/join", SignIn: "/login", Cookie: "testapp", RateKey: func(*http.Request) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	s.pages = pages
	if a := s.do(t, http.MethodGet, "/join", nil); a.status != http.StatusInternalServerError || strings.Contains(a.body, "disk on fire") {
		t.Fatalf("a failing store = %d: %s", a.status, a.body)
	}
}

type failing struct{ join.Store }

func (failing) Count(context.Context, time.Time) (int, error) { return 0, errors.New("disk on fire") }

// pageMarkup returns the built-in page around a form, for the style check.
func pageMarkup(t *testing.T) string {
	t.Helper()
	s := newSite(t)
	return s.do(t, http.MethodGet, "/join", nil).body
}

// jarCookie is a cookie as the browser in these tests keeps it.
func jarCookie(name, value string) *http.Cookie {
	return &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode}
}
