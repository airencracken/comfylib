// SPDX-License-Identifier: AGPL-3.0-or-later

// Package connecttest checks that an app serves connect.Provider correctly:
// ahead of its own session checks, under its own rule for making keys, and
// with keys its API really accepts.
package connecttest

import (
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/connect"
)

// Reader is the address the checks ask from.
const Reader = "https://home.example.org"

// App is a running app under test.
type App struct {
	// ID is the app's suite ID.
	ID string
	// URL is the running server's address, on loopback.
	URL string
	// Member is a client signed in as a member, with a cookie jar.
	Member *http.Client
	// Username is the member's name as the app reports it, and Password
	// their current password.
	Username, Password string
	// ReadPath is an API route a read-only key may read.
	ReadPath string
	// SignIn is the app's sign-in path.
	SignIn string
	// ChangePassword gives the member a new password the way a reset does.
	// It runs last, and Member may be signed out by it.
	ChangePassword func(t *testing.T)
}

func noRedirect(c *http.Client) *http.Client {
	out := http.Client{}
	if c != nil {
		out = *c
	}
	out.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &out
}

type page struct {
	status           int
	location, policy string
	body             string
}

func do(t testing.TB, c *http.Client, method, target string, form url.Values, bearer string) page {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if u, err := url.Parse(target); err == nil {
			request.Header.Set("Origin", u.Scheme+"://"+u.Host)
		}
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := c.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }() // read-only
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	return page{response.StatusCode, response.Header.Get("Location"), response.Header.Get("Content-Security-Policy"), string(body)}
}

var hidden = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

func fields(body string) url.Values {
	values := url.Values{}
	for _, m := range hidden.FindAllStringSubmatch(body, -1) {
		values.Set(m[1], html.UnescapeString(m[2]))
	}
	return values
}

func with(form url.Values, pairs ...string) url.Values {
	out := url.Values{}
	for k, v := range form {
		out[k] = v
	}
	for pair := range slices.Chunk(pairs, 2) {
		out.Set(pair[0], pair[1])
	}
	return out
}

// Check runs the whole contract. It leaves no key behind.
func Check(t *testing.T, app App) {
	t.Helper()
	c := &check{app: app, member: noRedirect(app.Member), stranger: noRedirect(nil), flows: &connect.Flows{}}
	t.Run("about", c.about)
	t.Run("signed out", c.signedOut)
	t.Run("refusals", c.refusals)
	t.Run("cancel", c.cancel)
	t.Run("stolen code", c.stolenCode)
	t.Run("connection", c.connection)
	t.Run("password reset", c.passwordReset)
}

type check struct {
	app              App
	member, stranger *http.Client
	flows            *connect.Flows
	client           connect.Client
}

func (c *check) begin(t *testing.T) string {
	t.Helper()
	target, err := c.flows.Begin("me", "overlook", c.app.ID, c.app.URL, Reader)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

// form opens the approval page as the member and returns its fields.
func (c *check) form(t *testing.T) url.Values {
	t.Helper()
	asked := do(t, c.member, http.MethodGet, c.begin(t), nil, "")
	if asked.status != http.StatusOK || !strings.Contains(asked.body, "home.example.org") {
		t.Fatalf("approval page: %d\n%s", asked.status, asked.body)
	}
	if !strings.Contains(asked.policy, "form-action 'self' "+Reader) || strings.Contains(asked.policy, "script-src") {
		t.Fatalf("approval page policy %q", asked.policy)
	}
	return fields(asked.body)
}

func (c *check) decide(t *testing.T, client *http.Client, form url.Values) page {
	t.Helper()
	return do(t, client, http.MethodPost, c.app.URL+connect.Path, form, "")
}

func (c *check) about(t *testing.T) {
	if id, err := c.client.About(t.Context(), c.app.URL); err != nil || id != c.app.ID {
		t.Fatalf("%q, %v; want %s", id, err, c.app.ID)
	}
}

func (c *check) signedOut(t *testing.T) {
	if got := do(t, c.stranger, http.MethodGet, c.begin(t), nil, ""); got.status != http.StatusSeeOther || got.location != c.app.SignIn {
		t.Errorf("page: %d to %q, want a redirect to %s", got.status, got.location, c.app.SignIn)
	}
	form := with(c.form(t), "decision", "allow", "current_password", c.app.Password)
	if got := c.decide(t, c.stranger, form); got.status != http.StatusSeeOther || strings.HasPrefix(got.location, Reader) {
		t.Errorf("approval: %d to %q", got.status, got.location)
	}
}

func (c *check) refusals(t *testing.T) {
	form := c.form(t)
	refused := map[string]url.Values{
		"no password":    with(form, "decision", "allow"),
		"wrong password": with(form, "decision", "allow", "current_password", "definitely not it"),
	}
	for name := range form {
		if !requestField(name) {
			refused["a wrong form token"] = with(form, "decision", "allow", "current_password", c.app.Password, name, "0000")
		}
	}
	if len(refused) != 3 {
		t.Fatal("the approval form carries no form token")
	}
	for name, attempt := range refused {
		if got := c.decide(t, c.member, attempt); got.status < 400 || got.status >= 500 || got.location != "" {
			t.Errorf("%s: %d to %q, want a refusal", name, got.status, got.location)
		}
	}
}

func (c *check) cancel(t *testing.T) {
	got := c.decide(t, c.member, with(c.form(t), "decision", "cancel"))
	if !strings.HasPrefix(got.location, Reader+connect.ReturnPath+"?") || !strings.Contains(got.location, connect.Denied) {
		t.Errorf("went to %q", got.location)
	}
}

func (c *check) approve(t *testing.T) (connect.Flow, string) {
	t.Helper()
	got := c.decide(t, c.member, with(c.form(t), "decision", "allow", "current_password", c.app.Password))
	back, err := url.Parse(got.location)
	if err != nil || got.status != http.StatusSeeOther || !strings.HasPrefix(got.location, Reader+connect.ReturnPath+"?") {
		t.Fatalf("approval: %d to %q\n%s", got.status, got.location, got.body)
	}
	flow, code, err := c.flows.Return("me", back.Query())
	if err != nil {
		t.Fatal(err)
	}
	return flow, code
}

func (c *check) stolenCode(t *testing.T) {
	flow, code := c.approve(t)
	flow.From = "https://elsewhere.example"
	if _, err := c.client.Exchange(t.Context(), flow, code); err == nil {
		t.Error("a code worked for another address")
	}
}

func (c *check) passwordReset(t *testing.T) {
	if c.app.ChangePassword == nil {
		t.Fatal("App.ChangePassword is required")
	}
	flow, code := c.approve(t)
	c.app.ChangePassword(t)
	if _, err := c.client.Exchange(t.Context(), flow, code); err == nil {
		t.Error("a code approved before a password reset still makes a key")
	}
}

func (c *check) connection(t *testing.T) {
	flow, code := c.approve(t)
	access, err := c.client.Exchange(t.Context(), flow, code)
	if err != nil {
		t.Fatalf("exchange: %v", err)
	}
	if access.Username != c.app.Username {
		t.Errorf("connected as %q, want %q", access.Username, c.app.Username)
	}
	if _, err := c.client.Exchange(t.Context(), flow, code); err == nil {
		t.Error("a code worked twice")
	}
	c.reads(t, access.Key, http.StatusOK)
	c.reads(t, "", http.StatusUnauthorized)
	for range 2 { // ending an ended key succeeds too
		if err := c.client.End(t.Context(), c.app.URL, access.Key); err != nil {
			t.Errorf("end: %v", err)
		}
		c.reads(t, access.Key, http.StatusUnauthorized)
	}
}

func (c *check) reads(t *testing.T, key string, want int) {
	t.Helper()
	if got := do(t, c.stranger, http.MethodGet, c.app.URL+c.app.ReadPath, nil, key); got.status != want {
		t.Errorf("%s with key %t: %d, want %d\n%s", c.app.ReadPath, key != "", got.status, want, got.body)
	}
}

func requestField(name string) bool {
	return name == "reader" || name == "from" || name == "state" || name == "challenge"
}

// HomeReader is a reader on a home network, over plain HTTP.
const HomeReader = "http://192.168.1.20:8086"

// CheckHome checks that app follows its [connect.HomeSetting]: a reader over
// plain HTTP on the home network gets the approval page, with a warning, only
// when allowed is set. Its sign-in page must also let a browser name its
// origin, or no form works over plain HTTP. It needs the app's ID, URL,
// Member and SignIn.
func CheckHome(t *testing.T, app App, allowed bool) {
	t.Helper()
	target, err := (&connect.Flows{PlainHTTP: connect.HomeNetwork}).Begin("somebody", "overlook", app.ID, app.URL, HomeReader)
	if err != nil {
		t.Fatal(err)
	}
	got := do(t, noRedirect(app.Member), http.MethodGet, target, nil, "")
	offers, warns := strings.Contains(got.body, `value="allow"`), strings.Contains(got.body, "Not encrypted.")
	if allowed && (got.status != http.StatusOK || !offers || !warns) {
		t.Errorf("a home reader was allowed, but the page gave %d, offers %v, warns %v", got.status, offers, warns)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, app.URL+app.SignIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := noRedirect(nil).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close() // nothing was read
	if policy := response.Header.Get("Referrer-Policy"); policy == "" || strings.Contains(policy, "no-referrer") {
		t.Errorf("the sign-in page's Referrer-Policy is %q, which hides a form's origin", policy)
	}
	names := strings.Contains(got.body, connect.HomeSetting(app.ID))
	if !allowed && (got.status != http.StatusBadRequest || offers || !names) {
		t.Errorf("a home reader was not allowed, but the page gave %d, offers %v, names the setting %v", got.status, offers, names)
	}
}
