// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey_test

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/passkey"
	"github.com/airencracken/comfylib/passkey/passkeytest"
)

const (
	origin   = "https://photos.example.org"
	password = "correct horse battery"
	cookie   = "passkey-step"
)

// app is a host application wired the way docs/passkeys.md describes.
type app struct {
	t          testing.TB
	h          *passkey.HTTP
	mux        *http.ServeMux
	store      *passkeytest.Memory
	mu         sync.Mutex
	sessions   map[string]int64
	suspicious []int64
	noPassword map[int64]bool
	refuse     bool
	names      map[int64]string
}

type option func(*passkey.Config)

func newApp(t testing.TB, options ...option) *app {
	t.Helper()
	a := &app{t: t, store: passkeytest.NewMemory(), sessions: map[string]int64{}, noPassword: map[int64]bool{}, names: map[int64]string{}}
	config := passkey.Config{SecondStep: true, Passwordless: true, PublicURL: origin + "/", AppName: "Imvault", Home: "/home",
		Store: a.store, Recovery: a.store, Hooks: a.hooks()}
	for _, o := range options {
		o(&config)
	}
	h, err := passkey.New(config)
	if err != nil {
		t.Fatal(err)
	}
	a.h = h
	a.mux = http.NewServeMux()
	h.Register(a.mux)
	a.mux.HandleFunc("POST /login", a.login)
	return a
}

func (a *app) hooks() passkey.Hooks {
	return passkey.Hooks{
		Request: func(r *http.Request) (int64, string) {
			var member int64
			if c, err := r.Cookie("session"); err == nil {
				a.mu.Lock()
				member = a.sessions[c.Value]
				a.mu.Unlock()
			}
			csrf := ""
			if c, err := r.Cookie("csrf"); err == nil {
				csrf = c.Value
			}
			return member, csrf
		},
		CookieName: func(*http.Request) string { return cookie },
		SignIn: func(w http.ResponseWriter, _ *http.Request, member int64) error {
			a.mu.Lock()
			defer a.mu.Unlock()
			value := "s" + strconv.Itoa(len(a.sessions)+1)
			a.sessions[value] = member
			http.SetCookie(w, &http.Cookie{Name: "session", Value: value, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
			return nil
		},
		CheckPassword: func(_ *http.Request, _ int64, plain string) bool { return plain == password },
		Render: func(w http.ResponseWriter, _ *http.Request, status int, title string, body template.HTML) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<title>" + template.HTMLEscapeString(title) + "</title>" + string(body)))
		},
		Fail: func(w http.ResponseWriter, _ *http.Request, err error) {
			a.t.Errorf("unexpected failure: %v", err)
			http.Error(w, "failed", http.StatusInternalServerError)
		},
		Allow: func(*http.Request) bool { return !a.refuse },
		AccountName: func(_ context.Context, member int64) (string, error) {
			if name, ok := a.names[member]; ok {
				return name, nil
			}
			return "member" + strconv.FormatInt(member, 10), nil
		},
		OtherSignIn: func(_ context.Context, member int64) (bool, error) { return !a.noPassword[member], nil },
		Suspicious: func(_ *http.Request, member int64, _ []byte) {
			a.mu.Lock()
			a.suspicious = append(a.suspicious, member)
			a.mu.Unlock()
		},
	}
}

// login stands in for the app's password form: the password is taken as
// verified and the member comes from the form.
func (a *app) login(w http.ResponseWriter, r *http.Request) {
	member, _ := strconv.ParseInt(r.FormValue("member"), 10, 64)
	target, handled, err := a.h.Start(w, r, member)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !handled {
		_ = a.hooks().SignIn(w, r, member)
		target = "/home"
	}
	http.Redirect(w, r, target, http.StatusSeeOther) // #nosec G710 -- Start returns a fixed local path.
}

// browser keeps cookies and a CSRF token like a real one.
type browser struct {
	t       testing.TB
	app     *app
	cookies map[string]string
	csrf    string
	auth    *passkeytest.Authenticator
}

func (a *app) browser(csrf string) *browser {
	return &browser{t: a.t, app: a, csrf: csrf, cookies: map[string]string{"csrf": csrf}, auth: passkeytest.NewAuthenticator(origin)}
}

func (b *browser) do(method, path string, form url.Values) *httptest.ResponseRecorder {
	b.t.Helper()
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, origin+path, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
	}
	w := httptest.NewRecorder()
	b.app.mux.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		} else {
			b.cookies[c.Name] = c.Value
		}
	}
	return w
}

func (b *browser) post(path string, fields ...string) *httptest.ResponseRecorder {
	b.t.Helper()
	form := url.Values{"csrf": {b.csrf}}
	for i := 0; i+1 < len(fields); i += 2 {
		form.Set(fields[i], fields[i+1])
	}
	return b.do(http.MethodPost, path, form)
}

type reply struct {
	PublicKey json.RawMessage `json:"publicKey"`
	Redirect  string          `json:"redirect"`
	Codes     []string        `json:"codes"`
	Error     string          `json:"error"`
}

func decode(t testing.TB, w *httptest.ResponseRecorder) reply {
	t.Helper()
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content type %q for %d %s", ct, w.Code, w.Body)
	}
	var r reply
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil {
		t.Fatalf("%v in %s", err, w.Body)
	}
	return r
}

// signIn signs a member in through the password stand-in with no passkey.
func (b *browser) signIn(member int64) {
	b.t.Helper()
	b.app.mu.Lock()
	value := "pre" + strconv.FormatInt(member, 10) + b.csrf
	b.app.sessions[value] = member
	b.app.mu.Unlock()
	b.cookies["session"] = value
}

// addPasskey runs the whole registration ceremony and returns the reply.
func (b *browser) addPasskey(name string) reply {
	b.t.Helper()
	w := b.post(passkey.AccountOptionsPath, "password", password)
	if w.Code != http.StatusOK {
		b.t.Fatalf("options: %d %s", w.Code, w.Body)
	}
	options := decode(b.t, w)
	credential, err := b.auth.Create(options.PublicKey)
	if err != nil {
		b.t.Fatal(err)
	}
	w = b.post(passkey.AccountRegisterPath, "name", name, "credential", string(credential))
	if w.Code != http.StatusOK {
		b.t.Fatalf("register: %d %s", w.Code, w.Body)
	}
	return decode(b.t, w)
}

// assert asks for a challenge in mode and answers it with the authenticator.
func (b *browser) assert(mode string) string {
	b.t.Helper()
	w := b.post(passkey.OptionsPath, "mode", mode)
	if w.Code != http.StatusOK {
		b.t.Fatalf("options: %d %s", w.Code, w.Body)
	}
	credential, err := b.auth.Get(decode(b.t, w).PublicKey)
	if err != nil {
		b.t.Fatal(err)
	}
	return string(credential)
}

func (b *browser) verify(mode, credential string) *httptest.ResponseRecorder {
	b.t.Helper()
	return b.post(passkey.VerifyPath, "mode", mode, "credential", credential)
}

func (b *browser) member() int64 {
	b.app.mu.Lock()
	defer b.app.mu.Unlock()
	return b.app.sessions[b.cookies["session"]]
}

// enrolled returns a signed-out browser for member, whose authenticator
// holds one registered passkey.
func (a *app) enrolled(member int64, csrf string) (*browser, reply) {
	setup := a.browser(csrf + "-setup")
	setup.signIn(member)
	result := setup.addPasskey("Laptop")
	b := a.browser(csrf)
	b.auth = setup.auth
	return b, result
}

var fixedNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
