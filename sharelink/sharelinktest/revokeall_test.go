// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelinktest_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/sharelink/sharelinktest"
)

// revokeAllApp is a revoke-all route with switches that break one promise
// each, to prove CheckRevokeAll notices.
type revokeAllApp struct {
	mu      sync.Mutex
	enabled bool
	store   *sharelinktest.Memory
	links   *sharelink.Links

	noCSRF, softCSRF, trustsForm, ownerFromForm, needsEnabled, noConfirm, revokesEveryone, revokesNothing, failsAgain bool
	// posted records members who have revoked, for failsAgain.
	posted map[int64]bool
}

func newRevokeAllApp(t *testing.T) *revokeAllApp {
	t.Helper()
	a := &revokeAllApp{enabled: true, store: sharelinktest.NewMemory(), posted: map[int64]bool{}}
	links, err := sharelink.New(sharelink.Config{Scheme: "app", Store: a.store,
		Enabled: func(context.Context) (bool, error) {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.enabled, nil
		},
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	a.links = links
	return a
}

func (a *revokeAllApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	member, _ := strconv.ParseInt(r.Header.Get("X-Member"), 10, 64)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if !a.noCSRF && r.PostForm.Get("csrf") != "ok" {
		if a.softCSRF {
			http.Redirect(w, r, "/links", http.StatusSeeOther)
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if !a.noConfirm && sharelink.ParseRevokeAll(r.PostForm) != nil {
		http.Error(w, "tick the box", http.StatusUnprocessableEntity)
		return
	}
	if a.needsEnabled {
		if on, _ := a.links.Enabled(r.Context()); !on {
			http.Error(w, "sharing is off", http.StatusForbidden)
			return
		}
	}
	if a.failsAgain && a.posted[member] {
		http.Error(w, "oops", http.StatusInternalServerError)
		return
	}
	a.posted[member] = true
	if a.trustsForm {
		if spoofed, err := strconv.ParseInt(r.PostForm.Get("member"), 10, 64); err == nil {
			member = spoofed
		}
	}
	var err error
	switch {
	case a.revokesNothing:
	case a.revokesEveryone, a.ownerFromForm && r.PostForm.Get("owner") == "1":
		for _, m := range []int64{sharelinktest.MemberA, sharelinktest.MemberB} {
			if _, err = a.links.RevokeMember(r.Context(), m); err != nil {
				break
			}
		}
	default:
		_, err = a.links.RevokeAllMine(r.Context(), sharelink.Actor{Member: member})
	}
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/links", http.StatusSeeOther)
}

func (a *revokeAllApp) setup() sharelinktest.RevokeAllSetup {
	return sharelinktest.RevokeAllSetup{
		Store: a.store,
		Post: func(_ *testing.T, member int64, form url.Values, csrf bool) int {
			if csrf {
				form.Set("csrf", "ok")
			}
			req := httptest.NewRequest(http.MethodPost, "/links/revoke-all", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Member", strconv.FormatInt(member, 10))
			rec := httptest.NewRecorder()
			a.ServeHTTP(rec, req)
			return rec.Code
		},
		Disable: func(*testing.T) {
			a.mu.Lock()
			defer a.mu.Unlock()
			a.enabled = false
		},
	}
}

func TestCheckRevokeAllPassesAGoodRoute(t *testing.T) {
	sharelinktest.CheckRevokeAll(t, newRevokeAllApp(t).setup())
	setup := newRevokeAllApp(t).setup()
	setup.Disable = nil
	setup.Items = [3]sharelink.Item{{Kind: "album", ID: "7"}, {Kind: "album", ID: "8"}, {Kind: "post", ID: "7"}}
	setup.Now = func() time.Time { return time.Now().Add(-time.Minute) }
	sharelinktest.CheckRevokeAll(t, setup)
}

func TestCheckRevokeAllCatchesBadRoutes(t *testing.T) {
	for name, flaw := range map[string]func(*revokeAllApp){
		"no CSRF check":                    func(a *revokeAllApp) { a.noCSRF = true },
		"CSRF failure answered as success": func(a *revokeAllApp) { a.softCSRF = true },
		"member taken from the form":       func(a *revokeAllApp) { a.trustsForm = true },
		"owner flag taken from the form":   func(a *revokeAllApp) { a.ownerFromForm = true },
		"refused while sharing is off":     func(a *revokeAllApp) { a.needsEnabled = true },
		"no confirmation":                  func(a *revokeAllApp) { a.noConfirm = true },
		"revokes every member's links":     func(a *revokeAllApp) { a.revokesEveryone = true },
		"revokes nothing":                  func(a *revokeAllApp) { a.revokesNothing = true },
		"fails on a member's second post":  func(a *revokeAllApp) { a.failsAgain = true },
	} {
		t.Run(name, func(t *testing.T) {
			app := newRevokeAllApp(t)
			flaw(app)
			if !fails(func(inner *testing.T) { sharelinktest.CheckRevokeAll(inner, app.setup()) }) {
				t.Fatal("CheckRevokeAll passed a broken route")
			}
		})
	}
}
