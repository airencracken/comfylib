// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/csp"
	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/token"
	"github.com/airencracken/comfylib/ui"
)

// The request form's own CSRF field. The form has no session to derive a
// token from, so it carries a random cookie and a token derived from it.
const (
	CSRFField        = "comfy_join_csrf"
	formPurpose      = "comfy-join-form-v1"
	waitingPurpose   = "comfy-join-waiting-v1"
	maxBody          = 16 << 10
	formCookieMaxAge = 2 * 60 * 60
)

// pagePolicy allows the app's stylesheets and images and forms posting back
// to the app; no script, no frames.
var pagePolicy = csp.MustParse("default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")

// Page is how the built-in pages look when the app passes no Layout.
type Page struct {
	// Lang is the page language; blank means "en".
	Lang string
	// Stylesheets are root-relative paths, such as the app's stylesheet and
	// /static/comfyware/components.css. Anything else is left out.
	Stylesheets []string
	// Palette is the site palette, or blank for none.
	Palette ui.Palette
	// Times formats dates; the zero value uses UTC.
	Times displaytime.Formatter
}

// PagesConfig places the request form and waiting page in the app.
type PagesConfig struct {
	// Prefix is the root-relative path the pages live under, such as
	// "/join" or "/ask". The app routes Prefix and Prefix+"/" to Pages.
	// Required.
	Prefix string
	// SignIn is the app's root-relative sign-in path. Required.
	SignIn string
	// Cookie is the app's short name, such as "imvault", 1 to 32 of a to z,
	// 0 to 9 and hyphen; cookie names derive from it. Required.
	Cookie string
	// Secure marks cookies Secure and gives them the __Host- prefix. Set it
	// whenever the app is served over HTTPS.
	Secure bool
	// RateKey returns the client's key under the app's trusted-proxy
	// policy, such as clientip.NetworkKey of the client address. Required.
	RateKey func(*http.Request) string
	// Site names the app or household on the pages.
	Site string
	// UsernameHint describes the app's username rule on the form.
	UsernameHint string
	// Layout, when set, wraps each page's content in the app's own page
	// and writes it with status. The app's own headers then apply; Pages
	// still sets Cache-Control: no-store. Nil means a plain page in Page's
	// style under a strict, script-free policy.
	Layout func(w http.ResponseWriter, r *http.Request, status int, title string, content template.HTML)
	// Page is how the built-in pages look without a Layout.
	Page Page
	// From, when set, looks up the share link in the form's FieldLink. It
	// must check that the link works now and that its maker lets visitors
	// ask, and return ErrNotFound otherwise. Nil ignores the field.
	From func(ctx context.Context, link string) (Source, error)
}

// Pages serves the request form and the waiting page, and keeps the waiting
// ticket a pending account carries. It is safe for concurrent use.
type Pages struct {
	q   *Requests
	cfg PagesConfig

	// The per-visitor limiter for the owner's current hourly rate. A new
	// rate replaces it, which starts every visitor's hour afresh.
	mu      sync.Mutex
	perHour int
	window  *ratelimit.Window
}

// Pages checks cfg and returns the pages for these requests.
func (q *Requests) Pages(cfg PagesConfig) (*Pages, error) {
	prefix := local(cfg.Prefix)
	if prefix == "" || prefix != cfg.Prefix || prefix == "/" || strings.HasSuffix(prefix, "/") || strings.ContainsAny(prefix, "?#") ||
		local(cfg.SignIn) == "" || !ValidVia(cfg.Cookie) || cfg.RateKey == nil {
		return nil, ErrConfig
	}
	return &Pages{q: q, cfg: cfg}, nil
}

// Prefix is the path the pages live under.
func (p *Pages) Prefix() string { return p.cfg.Prefix }

// WaitingPath is where a pending account is sent.
func (p *Pages) WaitingPath() string { return p.cfg.Prefix + "/waiting" }

func (p *Pages) cookieName(kind string) string {
	name := p.cfg.Cookie + "_join_" + kind
	if p.cfg.Secure {
		return "__Host-" + name
	}
	return name
}

func (p *Pages) setCookie(w http.ResponseWriter, kind, value string, maxAge int) {
	// #nosec G124 -- Secure follows the app's HTTPS setting; HTTP loopback demos stay usable.
	http.SetCookie(w, &http.Cookie{Name: p.cookieName(kind), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: p.cfg.Secure, SameSite: http.SameSiteStrictMode})
}

// ServeHTTP answers the routes under Prefix:
//
//	GET  Prefix           the request form
//	POST Prefix           send a request
//	GET  Prefix/waiting   the waiting page
//	POST Prefix/withdraw  withdraw and delete the request
//	POST Prefix/leave     sign out of the waiting page
func (p *Pages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	rest, ok := strings.CutPrefix(r.URL.Path, p.cfg.Prefix)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if rest == "/" {
		rest = ""
	}
	handler, allowed := p.route(rest, r.Method)
	switch {
	case handler != nil:
		handler(w, r)
	case allowed == "":
		http.NotFound(w, r)
	default:
		w.Header().Set("Allow", allowed)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// route returns the handler for a path under Prefix and a method, or nil
// and the methods the path allows, which are blank for an unknown path.
func (p *Pages) route(rest, method string) (func(http.ResponseWriter, *http.Request), string) {
	get := method == http.MethodGet || method == http.MethodHead
	post := method == http.MethodPost
	switch rest {
	case "":
		if get {
			return p.form, ""
		}
		if post {
			return p.submit, ""
		}
	case "/waiting":
		if get {
			return p.waiting, ""
		}
	case "/withdraw":
		if post {
			return p.withdraw, ""
		}
	case "/leave":
		if post {
			return p.leave, ""
		}
	}
	return nil, allowedMethods[rest]
}

var allowedMethods = map[string]string{"": "GET, HEAD, POST", "/waiting": "GET, HEAD", "/withdraw": "POST", "/leave": "POST"}

func (p *Pages) write(w http.ResponseWriter, r *http.Request, status int, title string, content template.HTML) {
	if p.cfg.Layout != nil {
		p.cfg.Layout(w, r, status, title, content)
		return
	}
	var body bytes.Buffer
	if err := pageTemplate.Execute(&body, p.cfg.Page.view(title, content)); err != nil {
		status = http.StatusInternalServerError
		body.Reset()
		body.WriteString("Something went wrong")
	}
	h := w.Header()
	h.Set("Referrer-Policy", "same-origin")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(body.Len()))
	pagePolicy.Set(h)
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body.Bytes()) // the client went away; nothing to do
	}
}

func (p *Pages) failed(w http.ResponseWriter, r *http.Request, what string, err error) {
	p.q.cfg.Log.Error("join: "+what, "error", err)
	p.write(w, r, http.StatusInternalServerError, "Something went wrong",
		template.HTML(`<section class="comfy-join"><h1>Something went wrong</h1><p>Please try again later.</p></section>`))
}

const closedContent = template.HTML(`<section class="comfy-join"><h1>Not taking requests</h1><p>This site is not taking requests to join.</p></section>`)

// formToken returns the browser's form cookie, making one when it has none
// or a malformed one, and the CSRF token derived from it.
func (p *Pages) formToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(p.cookieName("form")); err == nil && validFormCookie(c.Value) {
		return token.SessionCSRF(c.Value, formPurpose)
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // crypto/rand.Read never fails
	value := hex.EncodeToString(raw)
	p.setCookie(w, "form", value, formCookieMaxAge)
	return token.SessionCSRF(value, formPurpose)
}

func validFormCookie(v string) bool {
	if len(v) != 64 {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

// formCSRF reports whether the posted form carries the token its cookie
// derives.
func (p *Pages) formCSRF(r *http.Request) bool {
	c, err := r.Cookie(p.cookieName("form"))
	if err != nil || !validFormCookie(c.Value) {
		return false
	}
	return hmac.Equal([]byte(r.PostFormValue(CSRFField)), []byte(token.SessionCSRF(c.Value, formPurpose)))
}

func (p *Pages) renderForm(w http.ResponseWriter, r *http.Request, status int, f Form) {
	f.Action, f.SignIn, f.Site, f.UsernameHint = p.cfg.Prefix, p.cfg.SignIn, p.cfg.Site, p.cfg.UsernameHint
	f.CSRFField, f.CSRF = CSRFField, p.formToken(w, r)
	p.write(w, r, status, "Ask to join", f.HTML())
}

func (p *Pages) form(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	open, err := p.q.Open(ctx)
	if err != nil {
		p.failed(w, r, "read the sign-up mode", err)
		return
	}
	if !open {
		p.write(w, r, http.StatusNotFound, "Not taking requests", closedContent)
		return
	}
	paused, err := p.q.Paused(ctx)
	if err != nil {
		p.failed(w, r, "count requests", err)
		return
	}
	f, _, err := p.source(ctx, r.URL.Query().Get(FieldLink))
	if err != nil {
		p.failed(w, r, "look up a share link", err)
		return
	}
	f.Paused = paused
	p.renderForm(w, r, http.StatusOK, f)
}

func (p *Pages) submit(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "The form could not be read.", http.StatusRequestEntityTooLarge)
		return
	}
	if !p.formCSRF(r) {
		http.Error(w, "The form has expired. Go back, reload the page and try again.", http.StatusForbidden)
		return
	}
	f, via, err := p.source(r.Context(), r.PostForm.Get(FieldLink))
	if err != nil {
		p.failed(w, r, "look up a share link", err)
		return
	}
	s := ParseForm(r.PostForm)
	s.Via, f.Username, f.Message = via, s.Username, s.Message
	allowed, err := p.allow(r)
	if err != nil {
		p.failed(w, r, "read the limits", err)
		return
	}
	if !allowed {
		f.Error = ErrLimited.Error()
		p.renderForm(w, r, http.StatusTooManyRequests, f)
		return
	}
	p.send(w, r, s, f)
}

// send makes the request, or shows f again with what was wrong.
func (p *Pages) send(w http.ResponseWriter, r *http.Request, s Submission, f Form) {
	request, err := p.q.Submit(r.Context(), s)
	switch {
	case errors.Is(err, ErrClosed):
		p.write(w, r, http.StatusNotFound, "Not taking requests", closedContent)
		return
	case errors.Is(err, ErrPaused):
		p.renderForm(w, r, http.StatusServiceUnavailable, Form{Paused: true})
		return
	case IsProblem(err):
		f.Error = p.q.Text(err)
		p.renderForm(w, r, problemStatus(err), f)
		return
	case err != nil:
		p.failed(w, r, "make a request", err)
		return
	}
	p.issue(w, request)
	http.Redirect(w, r, p.WaitingPath(), http.StatusSeeOther)
}

// allow spends one of the visitor's requests this hour under the owner's
// current rate.
func (p *Pages) allow(r *http.Request) (bool, error) {
	limits, err := p.q.Limits(r.Context())
	if err != nil {
		return false, err
	}
	p.mu.Lock()
	if p.window == nil || p.perHour != limits.PerHour {
		p.window = ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: limits.PerHour, Interval: time.Hour, RejectNew: true, Clock: p.q.cfg.Now})
		p.perHour = limits.PerHour
	}
	window := p.window
	p.mu.Unlock()
	ok, _ := window.Allow("join:" + p.cfg.RateKey(r))
	return ok, nil
}

func problemStatus(err error) int {
	if errors.Is(err, ErrTaken) {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

// issue sets the waiting ticket for a pending request.
func (p *Pages) issue(w http.ResponseWriter, request Request) {
	value := mintTicket(p.q.cfg.Secret, request.Key(), p.q.now().Add(TicketLifetime))
	p.setCookie(w, "wait", value, int(TicketLifetime/time.Second))
}

func (p *Pages) clear(w http.ResponseWriter) { p.setCookie(w, "wait", "", -1) }

// ticket returns the presented waiting ticket and its raw value.
func (p *Pages) ticket(r *http.Request) (Ticket, string, bool) {
	c, err := r.Cookie(p.cookieName("wait"))
	if err != nil {
		return Ticket{}, "", false
	}
	t, err := ParseTicket(p.q.cfg.Secret, c.Value, p.q.cfg.Now())
	if err != nil {
		return Ticket{}, "", false
	}
	return t, c.Value, true
}

// SignedIn sends an account that has just proved its password, and turned
// out to be pending, to the waiting page instead of starting a session. The
// app calls it from its sign-in handler, after the password check and
// before it makes any session. It returns ErrNotFound, and writes nothing,
// when the account is not live and pending, so the app shows its usual
// sign-in failure.
func (p *Pages) SignedIn(w http.ResponseWriter, r *http.Request, id int64) error {
	request, err := p.q.Lookup(r.Context(), id)
	if err != nil {
		return err
	}
	if !request.Live(p.q.cfg.Now()) {
		return ErrNotFound
	}
	p.issue(w, request)
	http.Redirect(w, r, p.WaitingPath(), http.StatusSeeOther)
	return nil
}

// Pending returns the live pending request whose ticket the browser
// carries, if any.
func (p *Pages) Pending(r *http.Request) (Request, bool) {
	request, ok, _ := p.pending(r.Context(), r)
	return request, ok
}

func (p *Pages) pending(ctx context.Context, r *http.Request) (Request, bool, error) {
	t, _, ok := p.ticket(r)
	if !ok {
		return Request{}, false, nil
	}
	request, err := p.q.Lookup(ctx, t.Key.ID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Request{}, false, nil
		}
		return Request{}, false, err
	}
	if request.State != Pending || !sameNonce(request.Nonce, t.Key.Nonce) || !request.Live(p.q.cfg.Now()) {
		return request, false, nil
	}
	return request, true, nil
}

// RedirectPending sends a browser carrying a live waiting ticket to the
// waiting page and reports whether it did. The app calls it where a member
// route finds nobody signed in, before its usual redirect to sign-in, so a
// pending account sees the waiting page on every member route.
func (p *Pages) RedirectPending(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := p.Pending(r); !ok {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, p.WaitingPath(), http.StatusSeeOther)
	return true
}

// sameNonce compares a stored nonce with a presented one in constant time.
func sameNonce(stored, presented string) bool {
	return ValidNonce(stored) && subtle.ConstantTimeCompare([]byte(stored), []byte(presented)) == 1
}

func (p *Pages) waitingCSRF(raw string) string { return token.SessionCSRF(raw, waitingPurpose) }

func (p *Pages) waiting(w http.ResponseWriter, r *http.Request) {
	t, raw, ok := p.ticket(r)
	if !ok {
		http.Redirect(w, r, p.cfg.SignIn, http.StatusSeeOther)
		return
	}
	request, err := p.q.Lookup(r.Context(), t.Key.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		p.failed(w, r, "look up a request", err)
		return
	}
	v := waitingView{SignIn: p.cfg.SignIn}
	switch {
	case err == nil && request.State == Member:
		v.Approved = true
		p.clear(w)
	case err != nil || !sameNonce(request.Nonce, t.Key.Nonce) || !request.Live(p.q.cfg.Now()):
		v.Gone = true
		p.clear(w)
	default:
		v.Withdraw, v.Leave = p.cfg.Prefix+"/withdraw", p.cfg.Prefix+"/leave"
		v.CSRFField, v.CSRF = CSRFField, p.waitingCSRF(raw)
		Waiting{Request: request, Site: p.cfg.Site, Times: p.cfg.Page.Times}.fill(&v)
	}
	p.write(w, r, http.StatusOK, waitingTitle(v), render("waiting", v))
}

func waitingTitle(v waitingView) string {
	switch {
	case v.Approved:
		return "Your request was approved"
	case v.Gone:
		return "No request is waiting"
	case v.Withdrawn:
		return "Your request was withdrawn"
	}
	return "Your request is waiting"
}

// postedTicket checks a waiting page form: a working ticket and the token
// derived from it.
func (p *Pages) postedTicket(w http.ResponseWriter, r *http.Request) (Ticket, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "The form could not be read.", http.StatusRequestEntityTooLarge)
		return Ticket{}, false
	}
	t, raw, ok := p.ticket(r)
	if !ok {
		http.Redirect(w, r, p.cfg.SignIn, http.StatusSeeOther)
		return Ticket{}, false
	}
	if !hmac.Equal([]byte(r.PostFormValue(CSRFField)), []byte(p.waitingCSRF(raw))) {
		http.Error(w, "The form has expired. Go back, reload the page and try again.", http.StatusForbidden)
		return Ticket{}, false
	}
	return t, true
}

func (p *Pages) withdraw(w http.ResponseWriter, r *http.Request) {
	t, ok := p.postedTicket(w, r)
	if !ok {
		return
	}
	err := p.q.Withdraw(r.Context(), t.Key)
	if err != nil && !errors.Is(err, ErrNotFound) {
		p.failed(w, r, "withdraw a request", err)
		return
	}
	p.clear(w)
	v := waitingView{SignIn: p.cfg.SignIn, Withdrawn: err == nil, Gone: err != nil}
	p.write(w, r, http.StatusOK, waitingTitle(v), render("waiting", v))
}

func (p *Pages) leave(w http.ResponseWriter, r *http.Request) {
	if _, ok := p.postedTicket(w, r); !ok {
		return
	}
	p.clear(w)
	http.Redirect(w, r, p.cfg.SignIn, http.StatusSeeOther)
}

type pageView struct {
	Lang        string
	Attrs       template.HTMLAttr
	Stylesheets []string
	Title       string
	Content     template.HTML
}

func (pg Page) view(title string, content template.HTML) pageView {
	v := pageView{Lang: "en", Attrs: ui.PaletteAttrs(pg.Palette), Title: title, Content: content}
	if lang := pg.Lang; lang != "" && len(lang) <= 35 && strings.Trim(lang, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-") == "" {
		v.Lang = lang
	}
	for _, s := range pg.Stylesheets {
		if u := local(s); u != "" {
			v.Stylesheets = append(v.Stylesheets, u)
		}
	}
	return v
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>` +
	`<html lang="{{.Lang}}" {{.Attrs}}><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark">` +
	`<meta name="robots" content="noindex, nofollow">` +
	`<title>{{.Title}}</title>{{range .Stylesheets}}<link rel="stylesheet" href="{{.}}">{{end}}</head>` +
	`<body class="comfy-join-page"><main class="comfy-join-main">{{.Content}}</main></body></html>`))
