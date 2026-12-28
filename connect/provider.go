// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/navigation"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
)

const (
	maxBody      = 16 << 10
	maxCodes     = 1024
	cookieMaxAge = int(FlowLifetime / time.Second)
	// fieldDecision and fieldPassword are the approval form's own fields.
	fieldDecision = "decision"
	fieldPassword = "current_password"
)

// ErrConfig reports a Config that is missing something required.
var ErrConfig = errors.New("connect: incomplete configuration")

// Problem is an error whose text is written for the member, such as a wrong
// password or too many keys. Any other error is logged and hidden.
type Problem string

func (p Problem) Error() string { return string(p) }

// Member is the signed-in member.
type Member struct {
	ID   int64
	Name string
}

// Prompt is what the approval page asks and says besides the scopes.
type Prompt struct {
	// Password asks for the member's current password, under the same rule
	// as making a key by hand.
	Password bool
	// Notice is a consequence worth knowing, such as a key being replaced.
	Notice string
	// Blocked says why this member cannot allow a connection now; the page
	// then offers no approval. LinkURL and LinkLabel may lead to the fix.
	Blocked, LinkURL, LinkLabel string
}

// Config connects a Provider to its app.
type Config struct {
	// App is the app's suite ID, such as "tidings". Required.
	App string
	// Scopes says what the key will allow, in the app's own words. Required.
	Scopes []apiscope.Scope
	// Member returns the signed-in member. A pending or suspended account is
	// not signed in. Required.
	Member func(*http.Request) (Member, bool)
	// CSRF returns the name and value of the app's session form field, and
	// CheckCSRF checks a posted one. Required.
	CSRF      func(*http.Request) (name, value string)
	CheckCSRF func(*http.Request) bool
	// Prompt says what the page should ask; nil asks for nothing.
	Prompt func(*http.Request, Member) (Prompt, error)
	// Confirm checks the approval form under the app's rule for making a
	// key: the current password, with the app's own limit on guesses. It
	// receives the password field and returns a Problem to show. Required.
	Confirm func(r *http.Request, m Member, password string) error
	// Mint makes a read-only key named label for a member who approved, and
	// returns the username and the whole key. It refuses an account that may
	// no longer sign in. Required.
	Mint func(ctx context.Context, member int64, label string) (username, key string, err error)
	// Stamp returns a value that changes whenever the app revokes the
	// member's keys, such as a digest of the password hash. A code approved
	// under another stamp makes no key, so a password reset also ends an
	// approval in progress, even one made by another process. Required.
	Stamp func(ctx context.Context, member int64) (string, error)
	// End deletes the key it is given, and succeeds when there is none.
	// Required.
	End func(ctx context.Context, key string) error
	// SignIn is the app's root-relative sign-in path. Required.
	SignIn string
	// Cookie is the app's short name, as in join.PagesConfig. Required.
	Cookie string
	// Secure reports whether to mark the cookie Secure for a request.
	Secure func(*http.Request) bool
	// PlainHTTP says where connections may go without HTTPS, from
	// [ParsePlainHTTP].
	PlainHTTP PlainHTTP
	// Page is how the pages look.
	Page Page
	// Log records server errors; nil means slog.Default.
	Log *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

func (c Config) complete() bool {
	required := c.Member != nil && c.CSRF != nil && c.CheckCSRF != nil && c.Confirm != nil && c.Mint != nil && c.Stamp != nil && c.End != nil
	return required && suite.App{ID: c.App}.Name() != "" && len(c.Scopes) > 0 && navigation.Local(c.SignIn) != nil &&
		c.Cookie != "" && strings.Trim(c.Cookie, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// Provider serves an app's side of connections. The app routes [Path] and
// everything under it here, ahead of its own session and CSRF checks: the
// approval page makes both itself, and TokenPath and EndPath have no session.
// It is safe for concurrent use.
type Provider struct {
	cfg   Config
	mu    sync.Mutex
	codes map[string]approval
}

type approval struct {
	member  int64
	stamp   string
	request Request
	expires time.Time
}

// NewProvider checks cfg.
func NewProvider(cfg Config) (*Provider, error) {
	if !cfg.complete() {
		return nil, ErrConfig
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Provider{cfg: cfg, codes: map[string]approval{}}, nil
}

// Handles reports whether r is for this provider.
func (p *Provider) Handles(r *http.Request) bool {
	return r.URL.Path == Path || strings.HasPrefix(r.URL.Path, Path+"/")
}

func (p *Provider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	// The address carries the state, so no other site may learn it. The form
	// still names its origin, which no-referrer would hide.
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	post := r.Method == http.MethodPost
	allow := "POST"
	switch r.URL.Path {
	case Path:
		allow = "GET, HEAD, POST"
		if get {
			p.ask(w, r)
			return
		}
		if post {
			p.decide(w, r)
			return
		}
	case AboutPath:
		allow = "GET, HEAD"
		if get {
			writeJSON(w, http.StatusOK, about{App: p.cfg.App, Connect: Version})
			return
		}
	case TokenPath:
		if post {
			p.trade(w, r)
			return
		}
	case EndPath:
		if post {
			p.end(w, r)
			return
		}
	default:
		http.NotFound(w, r)
		return
	}
	h.Set("Allow", allow)
	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

// ask shows the approval page.
func (p *Provider) ask(w http.ResponseWriter, r *http.Request) {
	// A sign-in form sent by htmx would put this page inside its own, whose
	// policy blocks the way back, so htmx is told to open it instead.
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", Path+"?"+r.URL.Query().Encode())
		return
	}
	request, err := p.cfg.PlainHTTP.ParseRequest(r.URL.Query())
	if err != nil {
		p.malformed(w, r, r.URL.Query())
		return
	}
	member, ok := p.cfg.Member(r)
	if ok {
		p.forget(w, r)
		p.approval(w, r, http.StatusOK, request, member, "")
		return
	}
	p.remember(w, r, request)
	http.Redirect(w, r, p.cfg.SignIn, http.StatusSeeOther)
}

// malformed answers a request that did not parse. One from a home network
// gets the reason and the setting instead.
func (p *Provider) malformed(w http.ResponseWriter, r *http.Request, values url.Values) {
	if advice := homeAdviceFor(p.cfg.App, values.Get("from")); advice != "" && len(values["from"]) == 1 {
		p.unencrypted(w, r, advice)
		return
	}
	p.message(w, r, http.StatusBadRequest, "This link is not complete", "Go back to the app you came from and press Connect again.")
}

func (p *Provider) unencrypted(w http.ResponseWriter, r *http.Request, advice string) {
	p.message(w, r, http.StatusBadRequest, "This connection is not encrypted",
		"Open both apps over HTTPS and press Connect again. If they are only used on your home network, whoever runs "+p.name()+
			" can allow plain HTTP there with "+advice+".")
}

// exposed reports whether others on the network could read this approval or
// the way back to the reader.
func (p *Provider) exposed(r *http.Request, request Request) bool {
	plainReader := strings.HasPrefix(request.From, "http://") && !ThisMachine.Allows(strings.TrimPrefix(request.From, "http://"))
	plainApp := !p.secure(r) && p.cfg.PlainHTTP.Allows(r.Host) && !ThisMachine.Allows(r.Host)
	return plainReader || plainApp
}

// cookieName holds the request while the member signs in.
func (p *Provider) cookieName(r *http.Request) string {
	if p.secure(r) {
		return "__Host-" + p.cfg.Cookie + "_connect"
	}
	return p.cfg.Cookie + "_connect"
}

func (p *Provider) secure(r *http.Request) bool { return p.cfg.Secure != nil && p.cfg.Secure(r) }

func (p *Provider) setCookie(w http.ResponseWriter, r *http.Request, value string, age int) {
	// #nosec G124 -- Secure follows the app's HTTPS setting; HTTP loopback demos stay usable.
	http.SetCookie(w, &http.Cookie{Name: p.cookieName(r), Value: value, Path: "/", MaxAge: age,
		HttpOnly: true, Secure: p.secure(r), SameSite: http.SameSiteLaxMode})
}

func (p *Provider) remember(w http.ResponseWriter, r *http.Request, request Request) {
	p.setCookie(w, r, url.QueryEscape(request.Values().Encode()), cookieMaxAge)
}

func (p *Provider) forget(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(p.cookieName(r)); err == nil {
		p.setCookie(w, r, "", -1)
	}
}

// AfterSignIn returns where a completed sign-in should go: back to the
// approval page when the member was on the way to one, and otherwise to
// fallback. The app calls it wherever a sign-in finishes, second factors
// included. The cookie only reopens the approval page, which checks it again.
func (p *Provider) AfterSignIn(r *http.Request, fallback string) string {
	c, err := r.Cookie(p.cookieName(r))
	if err != nil || len(c.Value) > 2048 {
		return fallback
	}
	raw, err := url.QueryUnescape(c.Value)
	if err != nil {
		return fallback
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return fallback
	}
	request, err := p.cfg.PlainHTTP.ParseRequest(values)
	if err != nil {
		return fallback
	}
	return Path + "?" + request.Values().Encode()
}

func (p *Provider) prompt(r *http.Request, m Member) (Prompt, error) {
	if p.cfg.Prompt == nil {
		return Prompt{}, nil
	}
	return p.cfg.Prompt(r, m)
}

func (p *Provider) approval(w http.ResponseWriter, r *http.Request, status int, request Request, m Member, problem string) {
	prompt, err := p.prompt(r, m)
	if err != nil {
		p.failed(w, r, "prepare the approval page", err)
		return
	}
	name, value := p.cfg.CSRF(r)
	p.write(w, r, status, request.From, approvalView{
		App: p.name(), Reader: suite.App{ID: request.Reader}.Name(), Host: strings.TrimPrefix(request.From, "https://"),
		Member: m.Name, Scopes: p.cfg.Scopes, Prompt: prompt, Problem: problem, Action: Path,
		CSRFName: name, CSRF: value, Request: request, Decision: fieldDecision, Password: fieldPassword, Exposed: p.exposed(r, request),
	})
}

func (p *Provider) name() string { return suite.App{ID: p.cfg.App}.Name() }

// decide handles the approval form.
func (p *Provider) decide(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		p.message(w, r, http.StatusRequestEntityTooLarge, "The form could not be read", "Go back to the app you came from and press Connect again.")
		return
	}
	request, err := p.cfg.PlainHTTP.ParseRequest(r.PostForm)
	if err != nil {
		p.malformed(w, r, r.PostForm)
		return
	}
	member, ok := p.cfg.Member(r)
	if !ok {
		p.remember(w, r, request)
		http.Redirect(w, r, p.cfg.SignIn, http.StatusSeeOther)
		return
	}
	if !p.cfg.CheckCSRF(r) {
		p.approval(w, r, http.StatusForbidden, request, member, "This page has expired. Try again.")
		return
	}
	at, err := p.cfg.PlainHTTP.Origin(r.Header.Get("Origin"))
	if err != nil {
		if advice := homeAdviceFor(p.cfg.App, r.Header.Get("Origin")); advice != "" {
			p.unencrypted(w, r, advice)
			return
		}
		p.message(w, r, http.StatusBadRequest, "Your browser did not say where this page is", "Open "+p.name()+" over HTTPS and press Connect again.")
		return
	}
	switch r.PostForm.Get(fieldDecision) {
	case "cancel":
		// #nosec G710 -- the member chose it, and the page named this checked origin; the path is fixed.
		http.Redirect(w, r, request.returnTo(at, url.Values{"error": {Denied}}), http.StatusSeeOther)
	case "allow":
		p.allow(w, r, at, request, member)
	default:
		p.approval(w, r, http.StatusBadRequest, request, member, "Choose Allow or Cancel.")
	}
}

func (p *Provider) allow(w http.ResponseWriter, r *http.Request, at string, request Request, m Member) {
	// The stamp is read before the password is checked, so a change after the
	// check always shows.
	stamp, err := p.cfg.Stamp(r.Context(), m.ID)
	if err != nil {
		p.failed(w, r, "read the member's stamp", err)
		return
	}
	prompt, err := p.prompt(r, m)
	if err == nil && prompt.Blocked != "" {
		p.approval(w, r, http.StatusForbidden, request, m, "")
		return
	}
	if err == nil {
		err = p.cfg.Confirm(r, m, r.PostForm.Get(fieldPassword))
	}
	var problem Problem
	if errors.As(err, &problem) {
		p.approval(w, r, http.StatusUnprocessableEntity, request, m, problem.Error())
		return
	}
	if err != nil {
		p.failed(w, r, "confirm the member", err)
		return
	}
	code, ok := p.issue(m.ID, stamp, request)
	if !ok {
		p.message(w, r, http.StatusServiceUnavailable, "Too many connections are waiting", "Try again in a few minutes.")
		return
	}
	// #nosec G710 -- the member allowed exactly this checked origin; the path is fixed.
	http.Redirect(w, r, request.returnTo(at, url.Values{"code": {code}}), http.StatusSeeOther)
}

// issue stores a code, by digest, for one member and request. A member's
// earlier unused code stops working, so one member cannot fill the table.
func (p *Provider) issue(member int64, stamp string, request Request) (string, bool) {
	now := p.cfg.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for digest, a := range p.codes {
		if a.member == member || !now.Before(a.expires) {
			delete(p.codes, digest)
		}
	}
	if len(p.codes) >= maxCodes {
		return "", false
	}
	code := newSecret()
	p.codes[token.Hash(code)] = approval{member: member, stamp: stamp, request: request, expires: now.Add(CodeLifetime)}
	return code, true
}

// take removes and returns the approval for a code. A code works once: a
// wrong verifier spends it too.
func (p *Provider) take(code string) (approval, bool) {
	digest := token.Hash(code)
	p.mu.Lock()
	defer p.mu.Unlock()
	a, ok := p.codes[digest]
	delete(p.codes, digest)
	return a, ok && p.cfg.Now().Before(a.expires)
}

type about struct {
	App     string `json:"app"`
	Connect int    `json:"connect"`
}

type tradeRequest struct {
	Code     string `json:"code"`
	Verifier string `json:"verifier"`
	From     string `json:"from"`
}

type tradeReply struct {
	App      string `json:"app"`
	Username string `json:"username"`
	Key      string `json:"key"`
}

type refusal struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func (p *Provider) trade(w http.ResponseWriter, r *http.Request) {
	invalid := refusal{"invalid_grant", "That approval has expired or was already used. Connect again."}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, refusal{"invalid_request", "Send JSON."})
		return
	}
	var body tradeRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || !secret(body.Code) || !secret(body.Verifier) {
		writeJSON(w, http.StatusBadRequest, refusal{"invalid_request", "Send a code, a verifier and the address the approval returned to."})
		return
	}
	a, ok := p.take(body.Code)
	if !ok || body.From != a.request.From || subtle.ConstantTimeCompare([]byte(challenge(body.Verifier)), []byte(a.request.Challenge)) != 1 {
		writeJSON(w, http.StatusBadRequest, invalid)
		return
	}
	username, key, err := p.mint(r.Context(), a)
	var problem Problem
	switch {
	case errors.Is(err, errStale):
		writeJSON(w, http.StatusBadRequest, invalid)
	case errors.As(err, &problem):
		writeJSON(w, http.StatusConflict, refusal{"refused", problem.Error()})
	case err != nil:
		p.cfg.Log.Error("connect: make a key", "app", p.cfg.App, "error", err)
		writeJSON(w, http.StatusInternalServerError, refusal{"server_error", "Something went wrong. Try again later."})
	default:
		writeJSON(w, http.StatusOK, tradeReply{App: p.cfg.App, Username: username, Key: key})
	}
}

// errStale reports an approval from before the member's keys were revoked.
var errStale = errors.New("connect: the member's credentials changed after approval")

// mint makes the key for an approval whose stamp still holds. It looks again
// afterwards, in case the keys were revoked just before this one was made.
func (p *Provider) mint(ctx context.Context, a approval) (username, key string, err error) {
	if err := p.fresh(ctx, a); err != nil {
		return "", "", err
	}
	username, key, err = p.cfg.Mint(ctx, a.member, Label(a.request))
	if err != nil {
		return "", "", err
	}
	if err := p.fresh(ctx, a); err != nil {
		return "", "", errors.Join(err, p.cfg.End(context.WithoutCancel(ctx), key))
	}
	return username, key, nil
}

func (p *Provider) fresh(ctx context.Context, a approval) error {
	stamp, err := p.cfg.Stamp(ctx, a.member)
	if err == nil && !token.Equal(stamp, a.stamp) {
		return errStale
	}
	return err
}

// Label names a connection's key where the member manages keys, such as
// "Overlook (home.example.org)", within the 60 characters every app allows.
func Label(request Request) string {
	const limit = 60
	host := request.From
	if u, err := url.Parse(request.From); err == nil && u.Host != "" {
		host = u.Host
	}
	name := suite.App{ID: request.Reader}.Name()
	if room := limit - len(name) - len(" ()"); len(host) > room {
		host = host[:room-3] + "..."
	}
	return name + " (" + host + ")"
}

// end lets whoever holds a key give it up.
func (p *Provider) end(w http.ResponseWriter, r *http.Request) {
	key, err := apiscope.Bearer{}.Token(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, refusal{"invalid_token", "Send the key to end."})
		return
	}
	if err := p.cfg.End(r.Context(), key); err != nil {
		p.cfg.Log.Error("connect: end a key", "app", p.cfg.App, "error", err)
		writeJSON(w, http.StatusInternalServerError, refusal{"server_error", "Something went wrong. Try again later."})
		return
	}
	// The same answer for a key that never existed, so nothing is learned.
	w.WriteHeader(http.StatusNoContent)
}

func (p *Provider) failed(w http.ResponseWriter, r *http.Request, what string, err error) {
	p.cfg.Log.Error("connect: "+what, "app", p.cfg.App, "error", err)
	p.message(w, r, http.StatusInternalServerError, "Something went wrong", "Please try again later.")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client went away; nothing to do
}

type approvalView struct {
	App, Reader, Host, Member string
	Scopes                    []apiscope.Scope
	Prompt                    Prompt
	Problem, Action           string
	CSRFName, CSRF            string
	Request                   Request
	Decision, Password        string
	// Exposed warns that others on the network could read the connection.
	Exposed bool
	// Title and Message make a page without a form.
	Title, Message string
}
