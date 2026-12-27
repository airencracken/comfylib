// SPDX-License-Identifier: AGPL-3.0-or-later

package connecttest_test

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/connect"
	"github.com/airencracken/comfylib/connect/connecttest"
	"github.com/airencracken/comfylib/token"
)

// A small app that follows the contract.
func TestCheckAcceptsAConformingApp(t *testing.T) {
	var mu sync.Mutex
	keys, password := map[string]bool{}, "correct horse"
	provider, err := connect.NewProvider(connect.Config{
		App: "imvault", Scopes: []apiscope.Scope{{Name: "read", Label: "Read", Description: "See your photos."}},
		Member: func(r *http.Request) (connect.Member, bool) {
			_, err := r.Cookie("session")
			return connect.Member{ID: 1, Name: "alex"}, err == nil
		},
		CSRF:      func(*http.Request) (string, string) { return "csrf_token", "abc123" },
		CheckCSRF: func(r *http.Request) bool { return r.PostFormValue("csrf_token") == "abc123" },
		Confirm: func(_ *http.Request, _ connect.Member, password string) error {
			if password != "correct horse" {
				return connect.Problem("Wrong password.")
			}
			return nil
		},
		Mint: func(context.Context, int64, string) (string, string, error) {
			key := token.NewPrefixed("imv").Full
			mu.Lock()
			defer mu.Unlock()
			keys[key] = true
			return "alex", key, nil
		},
		Stamp: func(context.Context, int64) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			return password, nil
		},
		End: func(_ context.Context, key string) error {
			mu.Lock()
			defer mu.Unlock()
			delete(keys, key)
			return nil
		},
		SignIn: "/login", Cookie: "imvault",
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if provider.Handles(r) {
			provider.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if !keys[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")] {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	jar, _ := cookiejar.New(nil)
	address, _ := url.Parse(server.URL)
	jar.SetCookies(address, []*http.Cookie{{Name: "session", Value: "x", Secure: false, HttpOnly: true, SameSite: http.SameSiteLaxMode}}) // #nosec G124 -- a test cookie for an HTTP loopback server.
	connecttest.Check(t, connecttest.App{ID: "imvault", URL: server.URL, Member: &http.Client{Jar: jar}, Username: "alex",
		Password: "correct horse", ReadPath: "/api/v1/me", SignIn: "/login", ChangePassword: func(*testing.T) {
			mu.Lock()
			defer mu.Unlock()
			password = "battery staple"
		}})
	if len(keys) != 0 {
		t.Errorf("the check left %d keys", len(keys))
	}
}
