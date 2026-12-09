// SPDX-License-Identifier: AGPL-3.0-or-later

package apiscope_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/apiscope/apiscopetest"
)

// fakeApp authenticates "Bearer key-<scopes>" by storing the scope list in the
// key itself, which is enough to drive the router the way an app's store
// lookup would.
type fakeApp struct {
	router *apiscope.Router
	mux    *http.ServeMux
	// bypass, when set, is served before the router to model a route an app
	// registered on its own mux without a scope.
	bypass map[string]http.HandlerFunc
}

func newFakeApp() *fakeApp {
	router := &apiscope.Router{Set: photos, Prefix: "/api/v1/", Realm: "photos", Bearer: apiscope.Bearer{Header: "X-API-Key"}}
	ok := func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok " + r.PathValue("id"))) }
	router.HandleFunc("GET /api/v1/files/{id}", "read", ok)
	router.HandleFunc("GET /api/v1/me", "read", ok)
	router.HandleFunc("POST /api/v1/upload", "upload", ok)
	router.HandleFunc("DELETE /api/v1/files/{id}", "write", ok)
	router.HandleFunc("PATCH /api/v1/files/{id}", "write", ok)
	mux := http.NewServeMux()
	mux.Handle("/api/v1/", router)
	return &fakeApp{router: router, mux: mux, bypass: map[string]http.HandlerFunc{}}
}

func (a *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if raw, err := (apiscope.Bearer{Header: "X-API-Key"}).Token(r); err == nil {
		if scopes, ok := strings.CutPrefix(raw, "key-"); ok {
			grant := photos.None()
			if scopes != "none" {
				parsed, err := photos.Parse(strings.ReplaceAll(scopes, ".", " "))
				if err != nil {
					a.mux.ServeHTTP(w, r)
					return
				}
				grant = parsed
			}
			r = r.WithContext(apiscope.WithGrant(r.Context(), grant))
		}
	}
	if h := a.bypass[r.Method+" "+r.URL.Path]; h != nil {
		h(w, r)
		return
	}
	a.mux.ServeHTTP(w, r)
}

func keyFor(g apiscope.Grant) string {
	if g.Empty() {
		return "key-none"
	}
	return "key-" + strings.ReplaceAll(g.String(), " ", ".")
}

func (a *fakeApp) probe(t testing.TB, method, path string, grant apiscope.Grant) *http.Response {
	r := httptest.NewRequest(method, path, nil)
	if grant.Valid() {
		r.Header.Set("Authorization", "Bearer "+keyFor(grant))
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w.Result()
}

func serve(h http.Handler, method, path, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestMissingKeyGets401WithChallenge(t *testing.T) {
	w := serve(newFakeApp(), "GET", "/api/v1/me", "")
	if w.Code != 401 || w.Header().Get("WWW-Authenticate") != `Bearer realm="photos"` {
		t.Fatalf("got %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), "needs an API key") {
		t.Fatalf("headers %v body %q", w.Header(), w.Body.String())
	}
}

func TestRejectedKeyGetsInvalidToken(t *testing.T) {
	for _, auth := range []string{"Bearer unknown", "Bearer key-admin", "Bearer a b"} {
		w := serve(newFakeApp(), "GET", "/api/v1/me", auth)
		if w.Code != 401 || w.Header().Get("WWW-Authenticate") != `Bearer realm="photos", error="invalid_token"` {
			t.Errorf("%q: got %d %q", auth, w.Code, w.Header().Get("WWW-Authenticate"))
		}
		if strings.Contains(w.Body.String(), "unknown") {
			t.Errorf("%q: the refusal echoed the presented key", auth)
		}
	}
}

func TestMissingScopeGets403InsufficientScope(t *testing.T) {
	w := serve(newFakeApp(), "DELETE", "/api/v1/files/abc", "Bearer key-read.upload")
	want := `Bearer realm="photos", error="insufficient_scope", scope="write"`
	if w.Code != 403 || w.Header().Get("WWW-Authenticate") != want {
		t.Fatalf("got %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	if body := w.Body.String(); !strings.Contains(body, `"Change"`) || !strings.Contains(body, `"write"`) {
		t.Fatalf("body %q does not name the permission", body)
	}
}

func TestHeldScopeReachesHandler(t *testing.T) {
	w := serve(newFakeApp(), "GET", "/api/v1/files/abc", "Bearer key-read")
	if w.Code != 200 || w.Body.String() != "ok abc" {
		t.Fatalf("got %d %q", w.Code, w.Body.String())
	}
	// GET routes also answer HEAD, under the same scope.
	if w := serve(newFakeApp(), "HEAD", "/api/v1/files/abc", "Bearer key-upload"); w.Code != 403 {
		t.Fatalf("HEAD without read: %d", w.Code)
	}
}

func TestGrantFromAnotherSetIsNotAKey(t *testing.T) {
	other := apiscope.MustDeclare(apiscope.Scope{Name: "read", Label: "Read", Description: "D"})
	app := newFakeApp()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	r = r.WithContext(apiscope.WithGrant(r.Context(), other.All()))
	w := httptest.NewRecorder()
	app.router.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("a grant from another app's set was accepted: %d", w.Code)
	}
}

func TestUndeclaredPathsNeverReachAHandler(t *testing.T) {
	app := newFakeApp()
	if w := serve(app, "GET", "/api/v1/secret", "Bearer key-read.upload.write"); w.Code != 404 {
		t.Errorf("unknown path: %d", w.Code)
	}
	if w := serve(app, "PUT", "/api/v1/files/abc", "Bearer key-read.upload.write"); w.Code != 405 {
		t.Errorf("undeclared method: %d", w.Code)
	}
	empty := &apiscope.Router{Set: photos, Prefix: "/api/v1/"}
	if w := serve(empty, "GET", "/api/v1/me", ""); w.Code != 404 {
		t.Errorf("empty router: %d", w.Code)
	}
}

func TestCustomRefusalBody(t *testing.T) {
	router := &apiscope.Router{Set: photos, Prefix: "/api/", Realm: "photos",
		Refuse: func(w http.ResponseWriter, _ *http.Request, refusal apiscope.Refusal) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(refusal.Status)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": refusal.Message, "code": refusal.Code, "scope": refusal.Scope})
		}}
	router.HandleFunc("POST /api/upload", "upload", func(http.ResponseWriter, *http.Request) {})
	r := httptest.NewRequest(http.MethodPost, "/api/upload", nil)
	r = r.WithContext(apiscope.WithGrant(r.Context(), photos.MustGrant("read")))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != 403 || body["code"] != "insufficient_scope" || body["scope"] != "upload" {
		t.Fatalf("got %d %q (%v)", w.Code, w.Body.String(), err)
	}
	if !strings.Contains(w.Header().Get("WWW-Authenticate"), `scope="upload"`) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("custom bodies must keep the challenge: %v", w.Header())
	}
}

func TestHandleRefusesUnscopedOrMisplacedRoutes(t *testing.T) {
	cases := map[string]func(){
		"no scope":       func() { (&apiscope.Router{Set: photos, Prefix: "/api/"}).HandleFunc("GET /api/x", "", nil) },
		"undeclared":     func() { (&apiscope.Router{Set: photos, Prefix: "/api/"}).HandleFunc("GET /api/x", "admin", nil) },
		"no method":      func() { (&apiscope.Router{Set: photos, Prefix: "/api/"}).HandleFunc("/api/x", "read", nil) },
		"lowercase verb": func() { (&apiscope.Router{Set: photos, Prefix: "/api/"}).HandleFunc("get /api/x", "read", nil) },
		"outside prefix": func() { (&apiscope.Router{Set: photos, Prefix: "/api/"}).HandleFunc("GET /admin", "read", nil) },
		"host pattern": func() {
			(&apiscope.Router{Set: photos, Prefix: "/api/"}).HandleFunc("GET example.com/api/x", "read", nil)
		},
		"no set":          func() { (&apiscope.Router{Prefix: "/api/"}).HandleFunc("GET /api/x", "read", nil) },
		"bad prefix":      func() { (&apiscope.Router{Set: photos, Prefix: "api"}).HandleFunc("GET api/x", "read", nil) },
		"require unknown": func() { (&apiscope.Router{Set: photos}).Require("admin", http.NotFoundHandler()) },
		"require no set":  func() { (&apiscope.Router{}).Require("read", http.NotFoundHandler()) },
	}
	for name, register := range cases {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: registration did not panic", name)
				}
			}()
			register()
		}()
	}
}

func TestRequireOutsideTheRouter(t *testing.T) {
	router := &apiscope.Router{Set: photos, Realm: "photos"}
	media := router.Require("read", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("image")) }))
	r := httptest.NewRequest(http.MethodGet, "/f/abc/raw", nil)
	w := httptest.NewRecorder()
	media.ServeHTTP(w, r.WithContext(apiscope.WithGrant(r.Context(), photos.MustGrant("upload"))))
	if w.Code != 403 {
		t.Fatalf("upload-only key fetched media: %d", w.Code)
	}
	w = httptest.NewRecorder()
	media.ServeHTTP(w, r.WithContext(apiscope.WithGrant(r.Context(), photos.MustGrant("read"))))
	if w.Code != 200 {
		t.Fatalf("read key refused: %d", w.Code)
	}
}

func TestChallengeCannotBeSplit(t *testing.T) {
	got := apiscope.Challenge("a\"b\\c\r\nSet-Cookie: x=1\x00é", "", "")
	if got != `Bearer realm="a\"b\\cSet-Cookie: x=1"` {
		t.Fatalf("got %q", got)
	}
}

func TestRoutesIsACopyInOrder(t *testing.T) {
	app := newFakeApp()
	routes := app.router.Routes()
	if len(routes) != 5 || routes[0].Pattern() != "GET /api/v1/files/{id}" || routes[2].Scope != "upload" {
		t.Fatalf("routes %#v", routes)
	}
	routes[0].Scope = "write"
	if app.router.Routes()[0].Scope != "read" {
		t.Fatal("Routes returned the router's own slice")
	}
}

func TestConcurrentRequestsAndRegistration(t *testing.T) {
	app := newFakeApp()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if w := serve(app, "GET", "/api/v1/me", "Bearer key-read"); w.Code != 200 {
				t.Errorf("concurrent read: %d", w.Code)
			}
		}()
		go func(i int) {
			defer wg.Done()
			app.router.HandleFunc(fmt.Sprintf("GET /api/v1/extra/%d", i), "read", func(http.ResponseWriter, *http.Request) {})
			_ = app.router.Routes()
		}(i)
	}
	wg.Wait()
	if len(app.router.Routes()) != 5+32 {
		t.Fatalf("lost registrations: %d", len(app.router.Routes()))
	}
}

func TestCoverageAcceptsAScopedApp(t *testing.T) {
	app := newFakeApp()
	apiscopetest.Coverage(t, app.router, app.probe)
	apiscopetest.Declared(t, app.router, []string{"GET /api/v1/me", "POST /api/v1/upload", "GET /healthz", "/static/"})
}

// recorder captures failures so the helpers' own failures can be asserted.
type recorder struct {
	testing.TB
	mu       sync.Mutex
	failures []string
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}
func (r *recorder) Fatal(args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, fmt.Sprint(args...))
}

func TestCoverageCatchesARouteThatIgnoresItsScope(t *testing.T) {
	app := newFakeApp()
	app.bypass["DELETE /api/v1/files/"+apiscopetest.ProbeValue] = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	rec := &recorder{TB: t}
	apiscopetest.Coverage(rec, app.router, app.probe)
	if len(rec.failures) != 3 {
		t.Fatalf("want failures for no key, no scopes and every other scope; got %q", rec.failures)
	}
}

func TestCoverageCatchesAWrongScope(t *testing.T) {
	app := newFakeApp()
	// The route claims write but the app enforces read on it.
	app.bypass["PATCH /api/v1/files/"+apiscopetest.ProbeValue] = func(w http.ResponseWriter, r *http.Request) {
		app.router.Require("read", http.NotFoundHandler()).ServeHTTP(w, r)
	}
	rec := &recorder{TB: t}
	apiscopetest.Coverage(rec, app.router, app.probe)
	// No scopes names the wrong scope; every scope but write passes the read
	// check; write alone fails it.
	if len(rec.failures) != 3 {
		t.Fatalf("a route enforcing the wrong scope: want 3 failures, got %q", rec.failures)
	}
}

// An app whose store cannot hold a key with no scopes skips those probes, but
// may not skip any other.
func TestCoverageSkipsOnlyUnrepresentableEmptyGrants(t *testing.T) {
	app := newFakeApp()
	noEmpty := func(t testing.TB, method, path string, grant apiscope.Grant) *http.Response {
		if grant.Valid() && grant.Empty() {
			return nil
		}
		return app.probe(t, method, path, grant)
	}
	apiscopetest.Coverage(t, app.router, noEmpty)

	rec := &recorder{TB: t}
	apiscopetest.Coverage(rec, app.router, func(t testing.TB, method, path string, grant apiscope.Grant) *http.Response {
		// Only POST /api/v1/upload is probed with read and write together.
		if grant.Has("read") && grant.Has("write") {
			return nil
		}
		return app.probe(t, method, path, grant)
	})
	if len(rec.failures) == 0 {
		t.Fatal("a probe returning nil for a non-empty grant passed")
	}
}

func TestCoverageNeedsRoutes(t *testing.T) {
	rec := &recorder{TB: t}
	apiscopetest.Coverage(rec, &apiscope.Router{Set: photos, Prefix: "/api/"}, nil)
	if len(rec.failures) != 1 {
		t.Fatalf("an empty router passed: %q", rec.failures)
	}
}

func TestDeclaredCatchesUnscopedRoutes(t *testing.T) {
	app := newFakeApp()
	rec := &recorder{TB: t}
	apiscopetest.Declared(rec, app.router, []string{"GET /api/v1/me", "POST /api/v1/files/{id}/tags", "/api/v1/raw", "GET /healthz"})
	if len(rec.failures) != 2 || !strings.Contains(rec.failures[0], "/api/v1/raw") || !strings.Contains(rec.failures[1], "/api/v1/files/{id}/tags") {
		t.Fatalf("failures %q", rec.failures)
	}
}

func TestProbePathFillsWildcards(t *testing.T) {
	for pattern, want := range map[string]string{
		"/api/v1/files/{id}":             "/api/v1/files/" + apiscopetest.ProbeValue,
		"/api/v1/a/{ref}/files/{fileID}": "/api/v1/a/" + apiscopetest.ProbeValue + "/files/" + apiscopetest.ProbeValue,
		"/api/v1/blob/{rest...}":         "/api/v1/blob/" + apiscopetest.ProbeValue,
		"/api/v1/{$}":                    "/api/v1/",
	} {
		if got := apiscopetest.Path(apiscope.Route{Path: pattern}); got != want {
			t.Errorf("%s: got %s, want %s", pattern, got, want)
		}
	}
}
