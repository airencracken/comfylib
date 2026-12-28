// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/quick"
	"time"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/ui"
)

var t0 = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

const reader = "https://home.example.org"

type clock struct{ at atomic.Int64 }

func newClock() *clock                { c := &clock{}; c.at.Store(t0.UnixNano()); return c }
func (c *clock) now() time.Time       { return time.Unix(0, c.at.Load()) }
func (c *clock) add(by time.Duration) { c.at.Add(int64(by)) }

func testConfig(c *clock) Config {
	return Config{
		App: "tidings", Scopes: []apiscope.Scope{{Name: "read", Label: "Read", Description: "See <your> shelves."}},
		Member: func(r *http.Request) (Member, bool) {
			id := int64(len(r.Header.Get("X-Member")))
			return Member{ID: id, Name: "alex<b>"}, id > 0
		},
		CSRF:      func(*http.Request) (string, string) { return "csrf", "good" },
		CheckCSRF: func(r *http.Request) bool { return r.PostFormValue("csrf") == "good" },
		Confirm: func(_ *http.Request, _ Member, password string) error {
			if password != "secret" {
				return Problem("That is not your password.")
			}
			return nil
		},
		Mint:   func(_ context.Context, _ int64, label string) (string, string, error) { return "alex", testKey, nil },
		Stamp:  func(context.Context, int64) (string, error) { return "one", nil },
		End:    func(context.Context, string) error { return nil },
		SignIn: "/login", Cookie: "tidings", Now: c.now, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Page: Page{Stylesheets: []string{"/static/a.css", "https://evil.example/x.css"}},
	}
}

var testKey = "tds_" + strings.Repeat("a", 64)

func provider(t testing.TB, change func(*Config)) (*Provider, *clock) {
	t.Helper()
	c := newClock()
	cfg := testConfig(c)
	if change != nil {
		change(&cfg)
	}
	p, err := NewProvider(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p, c
}

func testRequest() (Request, string) {
	verifier := newSecret()
	return Request{Reader: "overlook", From: reader, State: newSecret(), Challenge: challenge(verifier)}, verifier
}

func serve(p http.Handler, method, target string, body io.Reader, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, body)
	for pair := range slices.Chunk(headers, 2) {
		r.Header.Set(pair[0], pair[1])
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func post(p http.Handler, member string, form url.Values) *httptest.ResponseRecorder {
	return serve(p, http.MethodPost, Path, strings.NewReader(form.Encode()), "Content-Type", "application/x-www-form-urlencoded", "X-Member", member, "Origin", "https://News.Example:443")
}

func allowForm(q Request) url.Values {
	form := q.Values()
	form.Set("csrf", "good")
	form.Set(fieldDecision, "allow")
	form.Set(fieldPassword, "secret")
	return form
}

// approve returns the code from a successful approval.
func approve(t testing.TB, p *Provider, member string, q Request) string {
	t.Helper()
	w := post(p, member, allowForm(q))
	back, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusSeeOther || back.Host != "home.example.org" || back.Path != ReturnPath || back.Query().Get("state") != q.State || back.Query().Get("iss") != "https://news.example" {
		t.Fatalf("approval: %d %q %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	return back.Query().Get("code")
}

func trade(p *Provider, code, verifier, from string) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(tradeRequest{code, verifier, from})
	return serve(p, http.MethodPost, TokenPath, strings.NewReader(string(raw)), "Content-Type", "application/json")
}

func TestApprovalPageSaysWhoAndWhat(t *testing.T) {
	p, _ := provider(t, func(c *Config) {
		c.Prompt = func(*http.Request, Member) (Prompt, error) {
			return Prompt{Password: true, Notice: "Replaces your token."}, nil
		}
	})
	q, _ := testRequest()
	w := serve(p, http.MethodGet, Path+"?"+q.Values().Encode(), nil, "X-Member", "a")
	body := w.Body.String()
	for _, want := range []string{"Connect Tidings to Overlook", "<strong>home.example.org</strong>", "<strong>alex&lt;b&gt;</strong>", "See &lt;your&gt; shelves.", "Replaces your token.",
		`name="current_password" type="password"`, `value="allow"`, `value="cancel" formnovalidate`, `href="/static/a.css"`} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if strings.Contains(body, "evil.example") || strings.Contains(body, "<script") {
		t.Error("page carries something foreign")
	}
	policy := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(policy, "form-action 'self' https://home.example.org") || strings.Contains(policy, "script-src") || !strings.Contains(policy, "frame-ancestors 'none'") {
		t.Errorf("policy %q", policy)
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "same-origin" {
		t.Errorf("headers %v", w.Header())
	}
}

func TestMalformedRequestsNeverRedirect(t *testing.T) {
	p, _ := provider(t, nil)
	good, _ := testRequest()
	bad := map[string]func(url.Values){
		"no state":           func(v url.Values) { v.Del("state") },
		"short state":        func(v url.Values) { v.Set("state", "abc") },
		"repeated from":      func(v url.Values) { v.Add("from", "https://evil.example") },
		"plain http":         func(v url.Values) { v.Set("from", "http://home.example.org") },
		"path":               func(v url.Values) { v.Set("from", reader+"/evil") },
		"credentials":        func(v url.Values) { v.Set("from", "https://a@evil.example") },
		"script":             func(v url.Values) { v.Set("from", "javascript:alert(1)") },
		"policy injection":   func(v url.Values) { v.Set("from", "https://a.example;script-src") },
		"header injection":   func(v url.Values) { v.Set("from", "https://a.example\r\nX: y") },
		"unknown reader":     func(v url.Values) { v.Set("reader", "imvault") },
		"plain challenge":    func(v url.Values) { v.Set("challenge", "") },
		"padded challenge":   func(v url.Values) { v.Set("challenge", v.Get("challenge")+"=") },
		"loopback lookalike": func(v url.Values) { v.Set("from", "http://localhost.evil.example") },
	}
	for name, change := range bad {
		values := good.Values()
		change(values)
		get := serve(p, http.MethodGet, Path+"?"+values.Encode(), nil, "X-Member", "a")
		form := allowForm(good)
		for k := range good.Values() {
			form[k] = values[k]
		}
		for _, w := range []*httptest.ResponseRecorder{get, post(p, "a", form)} {
			if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
				t.Errorf("%s: %d to %q", name, w.Code, w.Header().Get("Location"))
			}
		}
	}
	if len(p.codes) != 0 {
		t.Error("a malformed request made a code")
	}
}

func TestSignInReturnsToTheApprovalPage(t *testing.T) {
	for _, secure := range []bool{false, true} {
		p, _ := provider(t, func(c *Config) { c.Secure = func(*http.Request) bool { return secure } })
		q, _ := testRequest()
		w := serve(p, http.MethodGet, Path+"?"+q.Values().Encode(), nil)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
			t.Fatalf("signed out: %d %q", w.Code, w.Header().Get("Location"))
		}
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Secure != secure || !cookies[0].HttpOnly || strings.HasPrefix(cookies[0].Name, "__Host-") != secure {
			t.Fatalf("cookies %v", cookies)
		}
		r := httptest.NewRequest(http.MethodPost, "/login", nil)
		if got := p.AfterSignIn(r, "/home"); got != "/home" {
			t.Errorf("without a request, sign-in went to %q", got)
		}
		r.AddCookie(cookies[0])
		if got := p.AfterSignIn(r, "/home"); got != Path+"?"+q.Values().Encode() {
			t.Errorf("sign-in went to %q", got)
		}
	}
	p, _ := provider(t, nil)
	for _, value := range []string{"%", "a=%zz", url.QueryEscape("from=https://evil.example"), strings.Repeat("a", 3000)} {
		r := httptest.NewRequest(http.MethodPost, "/login", nil)
		r.Header.Set("Cookie", "tidings_connect="+value)
		if got := p.AfterSignIn(r, "/home"); got != "/home" {
			t.Errorf("cookie %.20q led to %q", value, got)
		}
	}
	// The cookie is cleared once the page is reached.
	q, _ := testRequest()
	w := serve(p, http.MethodGet, Path+"?"+q.Values().Encode(), nil, "X-Member", "a", "Cookie", "tidings_connect=x")
	if c := w.Result().Cookies(); len(c) != 1 || c[0].MaxAge != -1 {
		t.Errorf("the cookie stays: %v", c)
	}
}

func TestApprovalNeedsMemberTokenAndConfirmation(t *testing.T) {
	blocked := false
	p, _ := provider(t, func(c *Config) {
		c.Prompt = func(*http.Request, Member) (Prompt, error) {
			if blocked {
				return Prompt{Password: true, Blocked: "You have 10 keys.", LinkURL: "/keys", LinkLabel: "Manage keys"}, nil
			}
			return Prompt{Password: true}, nil
		}
	})
	q, _ := testRequest()
	for name, test := range map[string]struct {
		field, value, member string
		status               int
	}{
		"signed out":     {"", "", "", http.StatusSeeOther},
		"form token":     {"csrf", "bad", "a", http.StatusForbidden},
		"password":       {fieldPassword, "guess", "a", http.StatusUnprocessableEntity},
		"no decision":    {fieldDecision, "", "a", http.StatusBadRequest},
		"other decision": {fieldDecision, "yes", "a", http.StatusBadRequest},
	} {
		form := allowForm(q)
		if test.field != "" {
			form.Set(test.field, test.value)
		}
		w := post(p, test.member, form)
		if w.Code != test.status || strings.HasPrefix(w.Header().Get("Location"), reader) || len(p.codes) != 0 {
			t.Errorf("%s: %d to %q, %d codes", name, w.Code, w.Header().Get("Location"), len(p.codes))
		}
	}
	blocked = true
	w := post(p, "a", allowForm(q))
	if w.Code != http.StatusForbidden || len(p.codes) != 0 || strings.Contains(w.Body.String(), `value="allow"`) || !strings.Contains(w.Body.String(), `<a href="/keys">Manage keys</a>`) {
		t.Errorf("blocked: %d %s", w.Code, w.Body)
	}
	form := allowForm(q)
	form.Set(fieldDecision, "cancel")
	form.Del(fieldPassword)
	if w := post(p, "a", form); w.Header().Get("Location") != reader+ReturnPath+"?error=access_denied&iss=https%3A%2F%2Fnews.example&state="+q.State {
		t.Errorf("cancel went to %q", w.Header().Get("Location"))
	}
	for _, at := range []string{"", "null", "http://news.example"} {
		w := serve(p, http.MethodPost, Path, strings.NewReader(allowForm(q).Encode()), "Content-Type", "application/x-www-form-urlencoded", "X-Member", "a", "Origin", at)
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("from origin %q: %d", at, w.Code)
		}
	}
	huge := allowForm(q)
	huge.Set("x", strings.Repeat("a", maxBody))
	if w := post(p, "a", huge); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("huge form: %d", w.Code)
	}
}

func TestCodesWorkOnceForTheRightHolder(t *testing.T) {
	var minted []int64
	var labels []string
	p, c := provider(t, func(cfg *Config) {
		cfg.Mint = func(_ context.Context, member int64, label string) (string, string, error) {
			minted, labels = append(minted, member), append(labels, label)
			return "alex", testKey, nil
		}
	})
	q, verifier := testRequest()
	for name, try := range map[string]func(string) *httptest.ResponseRecorder{
		"another verifier": func(code string) *httptest.ResponseRecorder { return trade(p, code, newSecret(), reader) },
		"another address":  func(code string) *httptest.ResponseRecorder { return trade(p, code, verifier, "https://evil.example") },
		"too late": func(code string) *httptest.ResponseRecorder {
			c.add(CodeLifetime)
			return trade(p, code, verifier, reader)
		},
	} {
		code := approve(t, p, "aa", q)
		if w := try(code); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_grant") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if w := trade(p, code, verifier, reader); w.Code != http.StatusBadRequest {
			t.Errorf("%s: the spent code still works", name)
		}
	}
	if len(minted) != 0 {
		t.Fatalf("a refused trade made %d keys", len(minted))
	}
	first := approve(t, p, "aa", q)
	code := approve(t, p, "aa", q)
	if w := trade(p, first, verifier, reader); w.Code != http.StatusBadRequest {
		t.Error("a replaced code still works")
	}
	c.add(CodeLifetime - time.Nanosecond)
	w := trade(p, code, verifier, reader)
	var got tradeReply
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got != (tradeReply{"tidings", "alex", testKey}) {
		t.Fatalf("trade: %d %s", w.Code, w.Body)
	}
	if len(minted) != 1 || minted[0] != 2 || labels[0] != "Overlook (home.example.org)" {
		t.Errorf("minted for %v as %v", minted, labels)
	}
	if strings.Contains(w.Header().Get("Cache-Control"), "public") || w.Header().Get("Cache-Control") != "no-store" {
		t.Error("the key may be cached")
	}
}

func TestConcurrentTradesMakeOneKey(t *testing.T) {
	var minted atomic.Int64
	p, _ := provider(t, func(c *Config) {
		c.Mint = func(context.Context, int64, string) (string, string, error) {
			minted.Add(1)
			return "alex", testKey, nil
		}
	})
	q, verifier := testRequest()
	code := approve(t, p, "a", q)
	var group sync.WaitGroup
	for range 32 {
		group.Go(func() { trade(p, code, verifier, reader) })
	}
	group.Wait()
	if minted.Load() != 1 {
		t.Fatalf("made %d keys", minted.Load())
	}
}

func TestWaitingCodesAreBounded(t *testing.T) {
	p, c := provider(t, nil)
	q, _ := testRequest()
	for member := range int64(maxCodes) {
		if _, ok := p.issue(member, "", q); !ok {
			t.Fatalf("refused member %d", member)
		}
	}
	if w := post(p, strings.Repeat("a", maxCodes+1), allowForm(q)); w.Code != http.StatusServiceUnavailable {
		t.Errorf("full table: %d", w.Code)
	}
	if _, ok := p.issue(3, "", q); !ok || len(p.codes) != maxCodes {
		t.Error("a member could not replace their own code")
	}
	c.add(CodeLifetime)
	if _, ok := p.issue(maxCodes+1, "", q); !ok || len(p.codes) != 1 {
		t.Errorf("expired codes stay: %d", len(p.codes))
	}
}

func TestTradeRefusals(t *testing.T) {
	fail := error(Problem("You have 10 keys."))
	p, _ := provider(t, func(c *Config) {
		c.Mint = func(context.Context, int64, string) (string, string, error) { return "", "", fail }
		c.End = func(context.Context, string) error { return errors.New("disk /secret/path") }
	})
	q, verifier := testRequest()
	if w := trade(p, approve(t, p, "a", q), verifier, reader); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "You have 10 keys.") {
		t.Errorf("problem: %d %s", w.Code, w.Body)
	}
	fail = errors.New("disk /secret/path")
	for _, w := range []*httptest.ResponseRecorder{
		trade(p, approve(t, p, "a", q), verifier, reader),
		serve(p, http.MethodPost, EndPath, nil, "Authorization", "Bearer "+testKey),
	} {
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("failure: %d %s", w.Code, w.Body)
		}
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"form":     serve(p, http.MethodPost, TokenPath, strings.NewReader("code=a"), "Content-Type", "application/x-www-form-urlencoded"),
		"garbage":  serve(p, http.MethodPost, TokenPath, strings.NewReader("{"), "Content-Type", "application/json"),
		"unknown":  serve(p, http.MethodPost, TokenPath, strings.NewReader(`{"scope":"write"}`), "Content-Type", "application/json"),
		"no codes": trade(p, "", "", ""),
		"huge":     serve(p, http.MethodPost, TokenPath, strings.NewReader(`{"code":"`+strings.Repeat("a", maxJSON)+`"}`), "Content-Type", "application/json"),
		"no key":   serve(p, http.MethodPost, EndPath, nil),
	} {
		if w.Code < 400 || w.Code >= 500 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
}

func TestAPasswordResetEndsAWaitingApproval(t *testing.T) {
	var stamp atomic.Value
	stamp.Store("before")
	var made, ended atomic.Int32
	during := func() {}
	p, _ := provider(t, func(cfg *Config) {
		cfg.Stamp = func(context.Context, int64) (string, error) { return stamp.Load().(string), nil }
		cfg.Mint = func(context.Context, int64, string) (string, string, error) {
			made.Add(1)
			during()
			return "alex", testKey, nil
		}
		cfg.End = func(_ context.Context, key string) error {
			if key == testKey {
				ended.Add(1)
			}
			return nil
		}
	})
	q, verifier := testRequest()
	code := approve(t, p, "a", q)
	stamp.Store("after")
	if w := trade(p, code, verifier, reader); w.Code != http.StatusBadRequest || made.Load() != 0 || strings.Contains(w.Body.String(), testKey) {
		t.Errorf("reset before the exchange: %d, %d keys", w.Code, made.Load())
	}
	// A reset while the key is being made.
	during = func() { stamp.Store("later") }
	q, verifier = testRequest()
	code = approve(t, p, "a", q)
	if w := trade(p, code, verifier, reader); w.Code != http.StatusBadRequest || ended.Load() != 1 || strings.Contains(w.Body.String(), testKey) {
		t.Errorf("reset during the exchange: %d, %d ended", w.Code, ended.Load())
	}
	during = func() {}
	q, verifier = testRequest()
	if w := trade(p, approve(t, p, "a", q), verifier, reader); w.Code != http.StatusOK {
		t.Errorf("after the reset: %d", w.Code)
	}
}

func TestStampFailuresMakeNoKey(t *testing.T) {
	broken := false
	p, _ := provider(t, func(cfg *Config) {
		cfg.Stamp = func(context.Context, int64) (string, error) {
			if broken {
				return "", errors.New("disk full")
			}
			return "", nil
		}
		cfg.Mint = func(context.Context, int64, string) (string, string, error) {
			t.Error("made a key")
			return "", "", nil
		}
	})
	q, verifier := testRequest()
	code := approve(t, p, "a", q)
	broken = true
	if w := trade(p, code, verifier, reader); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "disk") {
		t.Errorf("exchange: %d %s", w.Code, w.Body)
	}
	if w := post(p, "a", allowForm(q)); w.Code != http.StatusInternalServerError {
		t.Errorf("approval: %d", w.Code)
	}
}

func TestHTMXOpensTheApprovalPage(t *testing.T) {
	p, _ := provider(t, nil)
	q, _ := testRequest()
	target := Path + "?" + q.Values().Encode()
	w := serve(p, http.MethodGet, target, nil, "X-Member", "a", "HX-Request", "true")
	if w.Code != http.StatusOK || w.Header().Get("HX-Redirect") != target || w.Body.Len() != 0 {
		t.Errorf("%d to %q", w.Code, w.Header().Get("HX-Redirect"))
	}
}

func TestRoutesAndMethods(t *testing.T) {
	p, _ := provider(t, nil)
	for path, allow := range map[string]string{Path: "GET, HEAD, POST", AboutPath: "GET, HEAD", TokenPath: "POST", EndPath: "POST"} {
		if w := serve(p, http.MethodDelete, path, nil); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != allow {
			t.Errorf("DELETE %s: %d %q", path, w.Code, w.Header().Get("Allow"))
		}
	}
	for path, want := range map[string]bool{Path: true, TokenPath: true, "/connected": false, "/": false} {
		if got := p.Handles(httptest.NewRequest(http.MethodGet, path, nil)); got != want {
			t.Errorf("handles %s: %v", path, got)
		}
	}
	if w := serve(p, http.MethodGet, Path+"/other", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown path: %d", w.Code)
	}
	if w := serve(p, http.MethodGet, AboutPath, nil); w.Body.String() != "{\"app\":\"tidings\",\"connect\":1}\n" {
		t.Errorf("about: %s", w.Body)
	}
}

func TestNewProviderNeedsEverything(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"app": func(c *Config) { c.App = "other" }, "scopes": func(c *Config) { c.Scopes = nil }, "member": func(c *Config) { c.Member = nil },
		"csrf": func(c *Config) { c.CSRF = nil }, "check": func(c *Config) { c.CheckCSRF = nil }, "confirm": func(c *Config) { c.Confirm = nil },
		"mint": func(c *Config) { c.Mint = nil }, "end": func(c *Config) { c.End = nil }, "sign-in": func(c *Config) { c.SignIn = "https://x.example/" }, "cookie": func(c *Config) { c.Cookie = "a b" },
	} {
		cfg := testConfig(newClock())
		change(&cfg)
		if _, err := NewProvider(cfg); !errors.Is(err, ErrConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFlowsBelongToWhoStartedThem(t *testing.T) {
	c := newClock()
	f := &Flows{Now: c.now}
	begin := func(owner string) url.Values {
		t.Helper()
		target, err := f.Begin(owner, "overlook", "tidings", "https://news.example/reader/", reader)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(target)
		if u.Host != "news.example" || u.Path != "/reader/connect" {
			t.Fatalf("sent to %s", target)
		}
		return url.Values{"state": {u.Query().Get("state")}, "code": {newSecret()}, "iss": {"https://news.example"}}
	}
	back := begin("alex")
	if _, _, err := f.Return("sam", back); !errors.Is(err, ErrFlow) {
		t.Error("another member finished the connection")
	}
	flow, code, err := f.Return("alex", back)
	if err != nil || code != back.Get("code") || flow.Base != "https://news.example/reader" || flow.From != reader || flow.App != "tidings" {
		t.Fatalf("return: %+v %v", flow, err)
	}
	if _, _, err := f.Return("alex", back); !errors.Is(err, ErrFlow) {
		t.Error("a return worked twice")
	}
	for _, iss := range [][]string{nil, {"https://evil.example"}, {"http://news.example"}, {"https://news.example", "https://news.example"}} {
		mixed := begin("alex")
		mixed["iss"] = iss
		if _, _, err := f.Return("alex", mixed); !errors.Is(err, ErrFlow) {
			t.Errorf("approved at %v: %v", iss, err)
		}
	}
	denied := begin("alex")
	denied.Set("error", Denied)
	if _, _, err := f.Return("alex", denied); !errors.Is(err, ErrDenied) {
		t.Errorf("denied: %v", err)
	}
	old := begin("alex")
	begin("alex")
	if _, _, err := f.Return("alex", old); !errors.Is(err, ErrFlow) {
		t.Error("a replaced connection still works")
	}
	late := begin("alex")
	c.add(FlowLifetime)
	if _, _, err := f.Return("alex", late); !errors.Is(err, ErrFlow) {
		t.Error("an expired connection works")
	}
	for _, bad := range []url.Values{{}, {"state": {"x"}}, {"state": {newSecret()}, "code": {newSecret()}}} {
		if _, _, err := f.Return("alex", bad); !errors.Is(err, ErrFlow) {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestBeginRefusesUnsafeAddresses(t *testing.T) {
	f := &Flows{}
	for _, bad := range [][4]string{
		{"", "tidings", "https://a.example", reader}, {"me", "other", "https://a.example", reader},
		{"me", "tidings", "http://a.example", reader}, {"me", "tidings", "https://a.example?x=1", reader},
		{"me", "tidings", "https://a.example", "http://home.example.org"}, {"me", "tidings", "https://a.example", reader + "/path"},
	} {
		if _, err := f.Begin(bad[0], "overlook", bad[1], bad[2], bad[3]); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	for i := range maxFlows {
		if _, err := f.Begin(strings.Repeat("a", i+1), "overlook", "tidings", "https://a.example", reader); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.Begin("b", "overlook", "tidings", "https://a.example", reader); !errors.Is(err, ErrBusy) {
		t.Errorf("full: %v", err)
	}
}

func TestClientRefusesUnusableReplies(t *testing.T) {
	var status int
	var media, body, location string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.Header().Set("Content-Type", media)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	flow := Flow{App: "tidings", Base: server.URL, From: reader}
	for name, test := range map[string]struct {
		status      int
		media, body string
		want        error
	}{
		"another app":  {200, "application/json", `{"app":"imvault","key":"` + testKey + `"}`, ErrUnsupported},
		"no key":       {200, "application/json", `{"app":"tidings"}`, ErrUnsupported},
		"strange key":  {200, "application/json", `{"app":"tidings","key":"` + strings.Repeat("a", 40) + `\r\nX: y"}`, ErrUnsupported},
		"a web page":   {200, "text/html", `<html>`, ErrUnsupported},
		"a failure":    {500, "application/json", `{"message":"secret"}`, ErrUnavailable},
		"too much":     {200, "application/json", `{"app":"tidings","key":"` + testKey + `","x":"` + strings.Repeat("a", maxJSON) + `"}`, ErrUnsupported},
		"own words":    {409, "application/json", `{"message":"You have\n10 keys."}`, Problem("You have 10 keys.")},
		"empty refuse": {404, "text/plain", `no`, ErrUnavailable},
	} {
		status, media, body, location = test.status, test.media, test.body, ""
		if _, err := (Client{}).Exchange(t.Context(), flow, newSecret()); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	leaked := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = true
		w.WriteHeader(http.StatusNoContent)
	}))
	defer elsewhere.Close()
	status, media, body, location = 307, "application/json", "{}", elsewhere.URL
	if err := (Client{}).End(t.Context(), server.URL, testKey); !errors.Is(err, ErrUnavailable) || leaked {
		t.Errorf("redirect: %v, followed %v", err, leaked)
	}
	status, body, location = 200, `{"app":"nope","connect":1}`, ""
	if _, err := (Client{}).About(t.Context(), server.URL); !errors.Is(err, ErrUnsupported) {
		t.Errorf("about: %v", err)
	}
	server.Close()
	if _, err := (Client{}).About(t.Context(), server.URL); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "127.0.0.1") {
		t.Errorf("gone: %v", err)
	}
	if _, err := (Client{}).About(t.Context(), "http://10.0.0.1"); !errors.Is(err, ErrRequest) {
		t.Errorf("plain http: %v", err)
	}
}

func TestOriginProperties(t *testing.T) {
	for raw, want := range map[string]string{"https://A.Example": "https://a.example", "http://127.0.0.1:8086": "http://127.0.0.1:8086", "http://[::1]:81": "http://[::1]:81", "http://localhost": "http://localhost", "https://a.example/": "https://a.example", "https://a.example:443": "https://a.example", "http://localhost:80": "http://localhost"} {
		if got, err := ThisMachine.Origin(raw); err != nil || got != want {
			t.Errorf("%s: %q %v", raw, got, err)
		}
	}
	for _, raw := range []string{"", "a.example", "//a.example", "https://", "https://a.example:0", "https://a.example:99999", "https://a.example:", "https://a.example/x", "https://a.example#", "https://a.example?", "http://[::1%25eth0]", "http://10.0.0.1", "ftp://a.example", "https://ex\u00e4mple.org", `https://a.example\@b`, "https:a.example"} {
		if got, err := ThisMachine.Origin(raw); err == nil {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
	// A challenge matches its own verifier and no other.
	if err := quick.Check(func(a, b string) bool { return (challenge(a) == challenge(b)) == (a == b) && secret(challenge(a)) }, nil); err != nil {
		t.Error(err)
	}
}

func FuzzOrigin(f *testing.F) {
	f.Add("https://a.example")
	f.Add("http://localhost:1/;x")
	f.Fuzz(func(t *testing.T, raw string) {
		got, err := ThisMachine.Origin(raw)
		if err != nil {
			return
		}
		again, err := ThisMachine.Origin(got)
		if err != nil || again != got || strings.ContainsAny(got, " ;,'\"<>\r\n?#@") || strings.Count(got, "/") != 2 {
			t.Fatalf("%q gave %q", raw, got)
		}
	})
}

func TestLabelsFit(t *testing.T) {
	label := Label(Request{Reader: "overlook", From: "https://" + strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + ".example"})
	if len(label) != 60 || !strings.HasPrefix(label, "Overlook (aaa") || !strings.HasSuffix(label, "...)") {
		t.Errorf("%q (%d)", label, len(label))
	}
}

func TestEveryConnectClassIsStyled(t *testing.T) {
	data, err := fs.ReadFile(ui.Assets(), "components.css")
	if err != nil {
		t.Fatal(err)
	}
	var markup strings.Builder
	view := pageView{approvalView: approvalView{Problem: "p", Prompt: Prompt{Notice: "n", Blocked: "b"}}}
	if err := pageTemplate.Execute(&markup, view); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, attr := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(markup.String(), -1) {
		for _, class := range strings.Fields(attr[1]) {
			if strings.HasPrefix(class, "comfy-connect") {
				found++
				if !strings.Contains(string(data), "."+class) {
					t.Errorf("%s has no style", class)
				}
			}
		}
	}
	if found < 6 {
		t.Errorf("found only %d classes", found)
	}
}
