// SPDX-License-Identifier: AGPL-3.0-or-later

package jointest_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
)

func TestMemoryKeepsTheStoreContract(t *testing.T) {
	jointest.CheckStore(t, jointest.StoreSetup{
		Open: func(*testing.T) (join.Store, int64) {
			m := jointest.NewMemory()
			return m, m.AddMember(jointest.Existing, jointest.ExistingPassword, false)
		},
		Hash: jointest.Hash,
		Authenticate: func(_ *testing.T, s join.Store, username, password string) (int64, error) {
			return s.(*jointest.Memory).Authenticate(context.Background(), username, password)
		},
		Privileged: func(_ *testing.T, s join.Store, id int64) bool { return s.(*jointest.Memory).Privileged(id) },
		IdentityOwner: func(_ *testing.T, s join.Store, identity join.Identity) (int64, bool) {
			return s.(*jointest.Memory).IdentityOwner(identity)
		},
	})
}

// app is the smallest app that adopts join the way the docs say: sign-in
// sends pending accounts to the waiting page, member routes redirect a
// waiting ticket there, and the API refuses pending accounts' keys.
type app struct {
	mu       sync.Mutex
	owner    int64
	store    *jointest.Memory
	mode     join.Mode
	now      time.Time
	sessions map[string]int64
	keys     map[string]int64
	requests *join.Requests
	pages    *join.Pages
	mux      *http.ServeMux
	// Flaws CheckRoutes must catch.
	noRedirect, apiTrustsKeys, sessionForPending bool
}

func newApp(t *testing.T) *app {
	t.Helper()
	a := &app{store: jointest.NewMemory(), mode: join.ModeInviteOnly, now: jointest.Start,
		sessions: map[string]int64{}, keys: map[string]int64{}, mux: http.NewServeMux()}
	a.owner = a.store.AddMember("owner", "owner password 1", true)
	var err error
	a.requests, err = join.New(join.Config{
		Store:    a.store,
		Mode:     func(context.Context) (join.Mode, error) { a.mu.Lock(); defer a.mu.Unlock(); return a.mode, nil },
		Hash:     jointest.Hash,
		Username: func(string) error { return nil },
		Secret:   []byte(strings.Repeat("k", 32)),
		Limits: func(context.Context) (join.Limits, error) {
			return join.Limits{Waiting: 50, PerHour: join.MaxPerHour}, nil
		},
		Now: func() time.Time { a.mu.Lock(); defer a.mu.Unlock(); return a.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	a.pages, err = a.requests.Pages(join.PagesConfig{Prefix: "/join", SignIn: "/login", Cookie: "testapp",
		RateKey: func(*http.Request) string { return "client" }})
	if err != nil {
		t.Fatal(err)
	}
	a.mux.Handle("/join", a.pages)
	a.mux.Handle("/join/", a.pages)
	a.mux.HandleFunc("POST /login", a.login)
	a.mux.HandleFunc("GET /{$}", a.member)
	a.mux.HandleFunc("GET /photos", a.member)
	a.mux.HandleFunc("GET /api/v1/photos", a.api)
	return a
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	id, err := a.store.Authenticate(r.Context(), r.PostFormValue("username"), r.PostFormValue("password"))
	switch {
	case errors.Is(err, join.ErrPending) && !a.sessionForPending:
		if a.pages.SignedIn(w, r, id) == nil {
			return
		}
		http.Error(w, "wrong username or password", http.StatusUnauthorized)
	case err != nil && !errors.Is(err, join.ErrPending):
		http.Error(w, "wrong username or password", http.StatusUnauthorized)
	default:
		raw := make([]byte, 16)
		_, _ = rand.Read(raw)
		sid := hex.EncodeToString(raw)
		a.mu.Lock()
		a.sessions[sid] = id
		a.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

func (a *app) member(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie("sid"); err == nil {
		a.mu.Lock()
		id, ok := a.sessions[c.Value]
		a.mu.Unlock()
		if ok {
			_, _ = fmt.Fprintf(w, "household photos for member %d", id)
			return
		}
	}
	if !a.noRedirect && a.pages.RedirectPending(w, r) {
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (a *app) api(w http.ResponseWriter, r *http.Request) {
	key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a.mu.Lock()
	id, ok := a.keys[key]
	a.mu.Unlock()
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if acct, err := a.store.Lookup(r.Context(), id); !a.apiTrustsKeys && (err != nil || acct.State != join.Member) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	_, _ = w.Write([]byte("[]"))
}

func TestReferenceAppKeepsTheRouteContract(t *testing.T) {
	jointest.CheckRoutes(t, routesSetup(newApp(t)))
}

// CheckRoutes runs against deliberately broken apps: each flaw must make it
// fail.
func TestCheckRoutesCatchesBrokenApps(t *testing.T) {
	for name, flaw := range map[string]func(*app){
		"member routes forget the waiting page":         func(a *app) { a.noRedirect = true },
		"the API trusts a pending account's key":        func(a *app) { a.apiTrustsKeys = true },
		"sign-in makes a session for a pending account": func(a *app) { a.sessionForPending = true },
	} {
		t.Run(name, func(t *testing.T) {
			if !fails(func(inner *testing.T) {
				a := newApp(inner)
				flaw(a)
				jointest.CheckRoutes(inner, routesSetup(a))
			}) {
				t.Fatal("CheckRoutes passed a broken app")
			}
		})
	}
}

func fails(check func(t *testing.T)) bool {
	return !testing.RunTests(func(string, string) (bool, error) { return true, nil },
		[]testing.InternalTest{{Name: "inner", F: check}})
}

func routesSetup(a *app) jointest.RoutesSetup {
	return jointest.RoutesSetup{
		Handler: a.mux, Requests: a.requests, Pages: a.pages,
		Open: func(*testing.T) { a.mu.Lock(); a.mode = join.ModeRequests; a.mu.Unlock() },
		SignIn: func(t *testing.T, username, password string) []*http.Cookie {
			form := url.Values{"username": {username}, "password": {password}}
			req := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			a.mux.ServeHTTP(rec, req)
			return rec.Result().Cookies()
		},
		MemberRoutes: []string{"/", "/photos"},
		APIRoutes:    []jointest.Route{{Method: http.MethodGet, Path: "/api/v1/photos"}},
		APICredential: func(_ *testing.T, id int64) func(*http.Request) {
			a.mu.Lock()
			a.keys["planted"] = id
			a.mu.Unlock()
			return func(r *http.Request) { r.Header.Set("Authorization", "Bearer planted") }
		},
		Owner:      a.owner,
		Privileged: func(_ *testing.T, id int64) bool { return a.store.Privileged(id) },
		Advance:    func(_ *testing.T, d time.Duration) { a.mu.Lock(); a.now = a.now.Add(d); a.mu.Unlock() },
		Forbidden:  []string{"household photos"},
	}
}
