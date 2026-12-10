// SPDX-License-Identifier: AGPL-3.0-or-later

// Package passkey adds optional passkey sign-in to an app that owns its
// members and sessions. A passkey can stand in for an authenticator code as
// the second sign-in step, and can separately sign a member in without a
// password. Both are off unless the operator turns them on; when both are
// off the package registers no routes and renders nothing.
//
// The WebAuthn subset is implemented here with the standard library: ES256,
// EdDSA and RS256 keys, "none" attestation, and strict checks of the
// challenge, origin, RP ID hash, flags and signature counter.
package passkey

import (
	"context"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/airencracken/comfylib/ratelimit"
	"github.com/airencracken/comfylib/token"
)

// Routes the package registers when it is turned on.
const (
	// LoginPath shows the second sign-in step and accepts recovery codes.
	LoginPath = "/login/passkey"
	// OptionsPath issues a sign-in challenge to the browser script.
	OptionsPath = "/login/passkey/options"
	// VerifyPath checks a signed challenge and signs the member in.
	VerifyPath = "/login/passkey/verify"
	// AccountPath lists, removes and adds a member's passkeys.
	AccountPath = "/account/passkeys"
	// AccountOptionsPath issues a challenge for adding a passkey.
	AccountOptionsPath = "/account/passkeys/options"
	// AccountRegisterPath saves a new passkey.
	AccountRegisterPath = "/account/passkeys/register"
	// ScriptPath is where ui.Assets serves the browser script.
	ScriptPath = "/static/comfyware/passkey.js"
)

const (
	maxPasskeys  = 20
	maxNameRunes = 64
	maxFormBytes = 64 << 10
)

// Config turns passkeys on. Leave SecondStep and Passwordless false, which
// is the default, and New returns a handler that does nothing.
type Config struct {
	// SecondStep lets a member use a passkey instead of an authenticator code
	// after their password. It requires Recovery.
	SecondStep bool
	// Passwordless lets a member sign in with a passkey alone. The passkey
	// must verify the member, with a PIN or biometric, every time.
	Passwordless bool
	// PublicURL is the app's configured base URL. Its host is the RP ID and
	// its scheme, host and port are the only accepted origin.
	PublicURL string
	// AppName is shown by the browser while creating a passkey.
	AppName string
	// Home is the local path a member lands on after signing in.
	Home string
	// Store keeps the passkeys in the app's database.
	Store Store
	// Recovery keeps recovery codes for the second step.
	Recovery RecoveryCodes
	// Hooks attach the package to the app.
	Hooks Hooks
}

// Hooks attach the package to the app's sessions, CSRF tokens and layout.
type Hooks struct {
	// Request returns the signed-in member (0 when signed out) and the CSRF
	// token of the request. The token also binds each challenge to the
	// browser that asked for it, so it must exist before sign-in.
	Request func(*http.Request) (member int64, csrf string)
	// CookieName names the short-lived cookie that carries a verified
	// password to the second step. Use a __Host- name under TLS.
	CookieName func(*http.Request) string
	// SignIn starts a session for the member, as the app does after a
	// successful password sign-in.
	SignIn func(http.ResponseWriter, *http.Request, int64) error
	// CheckPassword reports whether plain is the member's current password.
	CheckPassword func(r *http.Request, member int64, plain string) bool
	// Render writes body inside the app's layout.
	Render func(w http.ResponseWriter, r *http.Request, status int, title string, body template.HTML)
	// Fail reports an unexpected error.
	Fail func(http.ResponseWriter, *http.Request, error)

	// Allow is optional: return false to refuse a sign-in attempt, for
	// example from an address that has made too many.
	Allow func(*http.Request) bool
	// AccountName is optional: the name the member's passkey manager shows.
	// Without it the name is "account-" and the member's number.
	AccountName func(ctx context.Context, member int64) (string, error)
	// OtherSignIn is optional: report whether the member can sign in without
	// a passkey. When it reports false the last passkey cannot be removed.
	// Without it every member is assumed to have a password.
	OtherSignIn func(ctx context.Context, member int64) (bool, error)
	// Suspicious is optional: it is called when a passkey's signature counter
	// goes backwards, which suggests the key was copied. The sign-in is
	// refused either way.
	Suspicious func(r *http.Request, member int64, credentialID []byte)
}

// HTTP serves the passkey routes.
type HTTP struct {
	config   Config
	rp       relyingParty
	ledger   *ledger
	attempts *ratelimit.Window
	changes  *ratelimit.Window
	now      func() time.Time
	turnedOn bool
}

// New checks the configuration. With both options off it returns a handler
// that registers nothing, without checking anything else.
func New(config Config) (*HTTP, error) {
	if !config.SecondStep && !config.Passwordless {
		return &HTTP{}, nil
	}
	rp, err := newRelyingParty(config.PublicURL, config.AppName)
	if err != nil {
		return nil, err
	}
	h := config.Hooks
	if config.Store == nil || h.Request == nil || h.CookieName == nil || h.SignIn == nil ||
		h.CheckPassword == nil || h.Render == nil || h.Fail == nil || !localPath(config.Home) {
		return nil, errors.New("passkey: missing store, hooks or home path")
	}
	if config.SecondStep && config.Recovery == nil {
		return nil, errors.New("passkey: the second step needs recovery code storage")
	}
	return &HTTP{config: config, rp: rp, ledger: newLedger(pendingLimit), now: time.Now, turnedOn: true,
		attempts: ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 12, Interval: 15 * time.Minute, Capacity: 4096}),
		changes:  ratelimit.NewWindow(ratelimit.WindowConfig{Attempts: 8, Interval: time.Minute, Capacity: 4096, RejectNew: true}),
	}, nil
}

func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.ContainsAny(p, "\\\r\n")
}

// Enabled reports whether either option is on. Use it to decide whether to
// link to AccountPath.
func (h *HTTP) Enabled() bool { return h != nil && h.turnedOn }

// SecondStep reports whether passkeys can be the second sign-in step.
func (h *HTTP) SecondStep() bool { return h.Enabled() && h.config.SecondStep }

// Passwordless reports whether passkeys can sign a member in alone.
func (h *HTTP) Passwordless() bool { return h.Enabled() && h.config.Passwordless }

// Register adds the routes. It adds nothing when both options are off.
func (h *HTTP) Register(mux *http.ServeMux) {
	if !h.Enabled() {
		return
	}
	mux.HandleFunc("GET "+LoginPath, h.stepPage)
	mux.HandleFunc("POST "+LoginPath, h.recover)
	mux.HandleFunc("POST "+OptionsPath, h.signInOptions)
	mux.HandleFunc("POST "+VerifyPath, h.verify)
	mux.HandleFunc("GET "+AccountPath, h.account)
	mux.HandleFunc("POST "+AccountPath, h.update)
	mux.HandleFunc("POST "+AccountOptionsPath, h.registerOptions)
	mux.HandleFunc("POST "+AccountRegisterPath, h.register)
}

// Start runs after the app has verified a member's password. When the
// second step is on and the member has a passkey it sets the step cookie and
// returns LoginPath with handled true. Otherwise handled is false and the
// app continues as before, for example with twofactor.HTTP.Start.
func (h *HTTP) Start(w http.ResponseWriter, r *http.Request, member int64) (target string, handled bool, err error) {
	if !h.SecondStep() {
		return "", false, nil
	}
	credentials, err := h.config.Store.Credentials(r.Context(), member)
	if err != nil {
		return "", false, err
	}
	if len(credentials) == 0 {
		return "", false, nil
	}
	_, csrf := h.config.Hooks.Request(r)
	ticket, err := h.ledger.issue(pending{purpose: purposeTicket, member: member, remaining: ticketAttempts}, csrf, ticketTTL, h.now())
	if err != nil {
		return "", true, err
	}
	h.cookie(w, r, b64.EncodeToString(ticket), int(ticketTTL.Seconds()))
	return LoginPath, true, nil
}

// SignInButton returns the passwordless sign-in control for the app's login
// page, or nothing when passwordless sign-in is off. The control stays
// hidden until the script, which the returned markup loads from ScriptPath,
// finds passkey support in the browser.
func (h *HTTP) SignInButton(csrf string) template.HTML {
	if !h.Passwordless() {
		return ""
	}
	var b strings.Builder
	if err := signInButton.Execute(&b, csrf); err != nil {
		return ""
	}
	return template.HTML(b.String()) // #nosec G203 -- html/template escaped the token.
}

func (h *HTTP) cookie(w http.ResponseWriter, r *http.Request, value string, age int) {
	name := h.config.Hooks.CookieName(r)
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: age, // #nosec G124 -- The host selects its TLS-aware cookie name. HTTP loopback operates without Secure.
		HttpOnly: true, Secure: strings.HasPrefix(name, "__Host-"), SameSite: http.SameSiteLaxMode})
}

func (h *HTTP) ticket(r *http.Request) []byte {
	c, err := r.Cookie(h.config.Hooks.CookieName(r))
	if err != nil || len(c.Value) != b64.EncodedLen(challengeLength) {
		return nil
	}
	raw, err := b64.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	return raw
}

// readForm bounds and parses the body, then requires exactly one value per
// field and a matching CSRF token.
func readForm(w http.ResponseWriter, r *http.Request, csrf string) bool {
	if r.PostForm == nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
		if err := r.ParseForm(); err != nil {
			return false
		}
	}
	if csrf == "" || len(r.PostForm["csrf"]) != 1 || !token.Equal(r.PostForm.Get("csrf"), csrf) {
		return false
	}
	for _, values := range r.PostForm {
		if len(values) != 1 {
			return false
		}
	}
	return true
}

type reply struct {
	PublicKey any      `json:"publicKey,omitempty"`
	Redirect  string   `json:"redirect,omitempty"`
	Codes     []string `json:"codes,omitempty"`
	Error     string   `json:"error,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, body reply) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuseForm(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, reply{Error: "This page has expired. Reload it and try again."})
}

func refuseRate(w http.ResponseWriter, seconds string) {
	w.Header().Set("Retry-After", seconds)
	writeJSON(w, http.StatusTooManyRequests, reply{Error: "Too many attempts. Wait a few minutes, then try again."})
}
