// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/csp"
	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/sharelink/sharelinktest"
)

// stories is the app's data behind the public route.
var stories = map[string]struct {
	title, publisher, summary string
	body                      template.HTML
}{
	"42": {"Rivers return", "The Gazette", "Summary <b>bold</b> & more", ""},
	"43": {"Long read", "Monthly", "Short summary", template.HTML(`<p>Full <em>article</em> text</p><img src="https://images.example.com/a.jpg" alt="">`)},
}

func publicFor(f *fixture) sharelink.Public {
	return sharelink.Public{
		Links: f.links,
		Log:   slog.New(slog.DiscardHandler),
		Page:  sharelink.Page{Stylesheets: []string{"/static/app.css", "/static/comfyware/components.css", "//evil.example/x.css", "javascript:alert(1)"}},
		Card: func(_ context.Context, l sharelink.Link) (sharelink.Card, error) {
			s, ok := stories[l.Item.ID]
			if !ok {
				return sharelink.Card{}, sharelink.ErrUnavailable
			}
			card := sharelink.Card{Title: s.title, Source: s.publisher, Date: t0.AddDate(0, 0, -1), Summary: s.summary,
				Quotes: []string{"A chosen highlight"}, Sharer: "Alice",
				Action: sharelink.Action{Label: "Read the original article", URL: "https://news.example.com/rivers", External: true}}
			if s.body != "" {
				card.Body = s.body
				card.Allow = []sharelink.Allowance{{Directive: "img-src", Sources: []string{"https://images.example.com"}}}
			}
			return card, nil
		},
	}
}

// reply is the part of a response the tests read.
type reply struct {
	StatusCode int
	Header     http.Header
}

func serve(t *testing.T, h http.Handler, method, path string) (reply, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return reply{StatusCode: rec.Code, Header: rec.Header()}, rec.Body.String()
}

func TestPublicRouteKeepsTheContract(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	mux.Handle("/share/{token}", publicFor(f))
	created := func(member int64, item sharelink.Item) func(*testing.T) string {
		return func(t *testing.T) string { return f.create(t, member, item).Token }
	}
	sharelinktest.CheckPublic(t, sharelinktest.PublicSetup{
		Handler:   mux,
		Path:      func(token string) string { return "/share/" + token },
		Scheme:    f.links.Scheme(),
		Working:   created(alice, story),
		Forbidden: []string{"Hillside House", "Carol", "unread", "group:"},
		Failures: []sharelinktest.Failure{
			{Name: "unknown", Arrange: func(*testing.T) string { return f.links.Scheme().New().Full }},
			{Name: "revoked", Arrange: func(t *testing.T) string {
				c := f.create(t, alice, story)
				if err := f.links.Revoke(t.Context(), sharelink.Actor{Owner: true}, c.Link.ID); err != nil {
					t.Fatal(err)
				}
				return c.Token
			}},
			{Name: "expired", Arrange: func(t *testing.T) string {
				minted := f.links.Scheme().New()
				past := t0.AddDate(0, 0, -10)
				link := sharelink.Link{Item: story, Member: alice, Key: minted.Key, Created: past, Expires: sharelink.Lifetimes()[1].ExpiresAt(past)}
				if _, err := f.store.Create(t.Context(), link, sharelink.DefaultLimits()); err != nil {
					t.Fatal(err)
				}
				return minted.Full
			}},
			{Name: "item gone", Arrange: func(t *testing.T) string {
				return f.create(t, alice, sharelink.Item{Kind: "story", ID: "404"}).Token
			}},
			{Name: "creator suspended", Arrange: func(t *testing.T) string {
				c := f.create(t, bob, story)
				f.set(func(f *fixture) { f.suspended[bob] = true })
				t.Cleanup(func() { f.set(func(f *fixture) { f.suspended[bob] = false }) })
				return c.Token
			}},
			{Name: "sharing off", Arrange: func(t *testing.T) string {
				c := f.create(t, alice, story)
				f.set(func(f *fixture) { f.enabled = false })
				t.Cleanup(func() { f.set(func(f *fixture) { f.enabled = true }) })
				return c.Token
			}},
		},
	})
}

// CheckPublic must catch a route that leaks, caches, or tells failures apart.
func TestCheckPublicCatchesBadRoutes(t *testing.T) {
	f := newFixture(t)
	good := publicFor(f)
	token := func(t *testing.T) string { return f.create(t, alice, story).Token }
	for name, h := range map[string]http.Handler{
		"leaks a private string": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			good.ServeHTTP(w, r)
			_, _ = io.WriteString(w, "Carol")
		}),
		"cacheable": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			good.ServeHTTP(rewrite{ResponseWriter: w, header: "Cache-Control", value: "public, max-age=600"}, r)
		}),
		"different failures": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.PathValue("token"), "tds_") {
				w = rewrite{ResponseWriter: w, header: "X-Known-Scheme", value: "1", trailer: "<!-- known scheme -->"}
			}
			good.ServeHTTP(w, r)
		}),
		"accepts POST": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Method = http.MethodGet
			good.ServeHTTP(w, r)
		}),
		"allows script": http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sharelink.SetHeaders(w.Header(), csp.MustParse("default-src 'none'; script-src 'self'; frame-ancestors 'none'"))
			w.WriteHeader(http.StatusNotFound)
		}),
	} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.Handle("/share/{token}", h)
			if !failsCheck(func(inner *testing.T) {
				sharelinktest.CheckPublic(inner, sharelinktest.PublicSetup{Handler: mux, Path: func(s string) string { return "/share/" + s },
					Scheme: "tds", Working: token, Forbidden: []string{"Carol"},
					Failures: []sharelinktest.Failure{{Name: "unknown", Arrange: func(*testing.T) string { return f.links.Scheme().New().Full }}}})
			}) {
				t.Fatal("CheckPublic passed a bad route")
			}
		})
	}
}

// rewrite changes one header of every response and, for a 404, appends
// trailer to the body.
type rewrite struct {
	http.ResponseWriter
	header, value, trailer string
}

func (rw rewrite) WriteHeader(status int) {
	rw.Header().Set(rw.header, rw.value)
	rw.ResponseWriter.WriteHeader(status)
	if status == http.StatusNotFound && rw.trailer != "" {
		_, _ = io.WriteString(rw.ResponseWriter, rw.trailer)
	}
}

func failsCheck(check func(t *testing.T)) bool {
	return !testing.RunTests(func(string, string) (bool, error) { return true, nil }, []testing.InternalTest{{Name: "inner", F: check}})
}

func TestPublicPageShowsTheCard(t *testing.T) {
	f := newFixture(t)
	c, err := f.links.Create(t.Context(), sharelink.Request{Member: alice, Item: story, Lifetime: sharelink.DefaultLifetime(), Note: "Look at <this>"})
	if err != nil {
		t.Fatal(err)
	}
	res, body := serve(t, publicFor(f), http.MethodGet, "/share/x")
	if res.StatusCode != http.StatusNotFound || !strings.Contains(body, sharelink.UnavailableTitle) {
		t.Fatalf("no token in the path = %d", res.StatusCode)
	}
	mux := http.NewServeMux()
	mux.Handle("/share/{token}", publicFor(f))
	res, body = serve(t, mux, http.MethodGet, "/share/"+c.Token)
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("GET = %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	for _, want := range []string{
		"<h1 id=\"comfy-share-title\" dir=\"auto\">Rivers return</h1>", "The Gazette", "Summary &lt;b&gt;bold&lt;/b&gt; &amp; more",
		"Look at &lt;this&gt;", "Note from <bdi>Alice</bdi>", "A chosen highlight", "Shared by <bdi>Alice</bdi>",
		`href="https://news.example.com/rivers" rel="noopener noreferrer"`, "Read the original article",
		"This link works until <time datetime=\"2026-12-17T09:30:15Z\">Dec 17, 2026 · 09:30 UTC</time>",
		`<link rel="stylesheet" href="/static/app.css"><link rel="stylesheet" href="/static/comfyware/components.css">`,
		`<meta name="robots" content="noindex, nofollow">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, unwanted := range []string{"evil.example", "javascript:", "comfy-share-body", "<script", c.Token} {
		if strings.Contains(body, unwanted) {
			t.Errorf("the page contains %q", unwanted)
		}
	}
	if got := res.Header.Get("Content-Security-Policy"); got != sharelink.BasePolicy().String() {
		t.Fatalf("a preview card's policy = %q", got)
	}
	res, body = serve(t, mux, http.MethodHead, "/share/"+c.Token)
	if res.StatusCode != http.StatusOK || body != "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("HEAD = %d %q", res.StatusCode, body)
	}
	res, _ = serve(t, publicFor(f), http.MethodPost, "/share/"+c.Token)
	if res.StatusCode != http.StatusMethodNotAllowed || res.Header.Get("Allow") != "GET, HEAD" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("POST = %d, Allow %q", res.StatusCode, res.Header.Get("Allow"))
	}
}

func TestFullBodyAndWidenedPolicyOnlyWhereGiven(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	mux.Handle("/share/{token}", publicFor(f))
	full := f.create(t, alice, other)
	preview := f.create(t, alice, story)
	res, body := serve(t, mux, http.MethodGet, "/share/"+full.Token)
	if !strings.Contains(body, `<div class="comfy-share-body"><p>Full <em>article</em> text</p>`) ||
		!strings.Contains(body, "comfy-share-card comfy-share-full") {
		t.Fatalf("the full body is missing:\n%s", body)
	}
	if strings.Contains(body, "Short summary") {
		t.Error("the summary is shown alongside the full body")
	}
	if !strings.Contains(body, "A chosen highlight") {
		t.Error("highlights must still show with a full body")
	}
	widened := res.Header.Get("Content-Security-Policy")
	if !strings.Contains(widened, "img-src 'self' https://images.example.com") || strings.Contains(widened, "script") {
		t.Fatalf("widened policy = %q", widened)
	}
	res, body = serve(t, mux, http.MethodGet, "/share/"+preview.Token)
	if strings.Contains(body, "comfy-share-body") || !strings.Contains(body, "comfy-share-summary") {
		t.Fatal("a preview card has a body section or lacks the summary")
	}
	if got := res.Header.Get("Content-Security-Policy"); got != sharelink.BasePolicy().String() {
		t.Fatalf("the widened policy leaked into the next response: %q", got)
	}
	res, _ = serve(t, mux, http.MethodGet, "/share/"+f.links.Scheme().New().Full)
	if got := res.Header.Get("Content-Security-Policy"); got != sharelink.BasePolicy().String() {
		t.Fatalf("the neutral page's policy = %q", got)
	}
	if sharelink.BasePolicy().String() != "default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" {
		t.Fatalf("base policy changed: %s", sharelink.BasePolicy())
	}
}

func TestPolicyRefusesScriptAndUnsafeSources(t *testing.T) {
	for _, allow := range [][]sharelink.Allowance{
		{{Directive: "script-src", Sources: []string{"'self'"}}},
		{{Directive: "default-src", Sources: []string{"https:"}}},
		{{Directive: "frame-src", Sources: []string{"https://video.example.com"}}},
		{{Directive: "connect-src", Sources: []string{"'self'"}}},
		{{Directive: "style-src", Sources: []string{"'unsafe-inline'"}}},
		{{Directive: "img-src", Sources: []string{"*"}}},
		{{Directive: "img-src", Sources: []string{"https://a.example.com; script-src *"}}},
		{{Directive: "IMG-SRC", Sources: []string{"https://a.example.com"}}},
	} {
		if p, err := sharelink.Policy(allow); err == nil {
			t.Errorf("Policy(%v) = %q", allow, p)
		}
	}
	p, err := sharelink.Policy([]sharelink.Allowance{{Directive: "media-src", Sources: []string{"https://cdn.example.com"}}, {Directive: "font-src", Sources: []string{"'self'"}}})
	if err != nil || !strings.Contains(p.String(), "media-src https://cdn.example.com") {
		t.Fatalf("Policy = %q, %v", p, err)
	}
	if sharelink.BasePolicy().String() != "default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'" {
		t.Fatal("Policy changed the shared base policy")
	}
}

func TestPublicServerErrors(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	p := publicFor(f)
	card := p.Card
	p.Card = func(ctx context.Context, l sharelink.Link) (sharelink.Card, error) {
		c, err := card(ctx, l)
		if l.Member == bob {
			return c, errDisk
		}
		if l.Item == other {
			c.Allow = []sharelink.Allowance{{Directive: "script-src", Sources: []string{"'self'"}}}
		}
		return c, err
	}
	mux.Handle("/share/{token}", p)
	for _, token := range []string{f.create(t, bob, story).Token, f.create(t, alice, other).Token} {
		res, body := serve(t, mux, http.MethodGet, "/share/"+token)
		if res.StatusCode != http.StatusInternalServerError || !strings.Contains(body, "Something went wrong") ||
			res.Header.Get("Content-Security-Policy") != sharelink.BasePolicy().String() || strings.Contains(body, "Rivers") {
			t.Fatalf("server error = %d, %q", res.StatusCode, body)
		}
	}
	f.set(func(f *fixture) { f.fail = errors.New("locked") })
	if res, _ := serve(t, mux, http.MethodGet, "/share/"+f.links.Scheme().New().Full); res.StatusCode != http.StatusInternalServerError {
		t.Fatalf("an unreadable switch = %d", res.StatusCode)
	}
}

func TestWriteUnavailableIsNeutral(t *testing.T) {
	rec := httptest.NewRecorder()
	sharelink.WriteUnavailable(rec, httptest.NewRequest(http.MethodGet, "/", nil), sharelink.Page{Lang: "en-GB", Palette: "sage", Stylesheets: []string{"/s.css"}})
	body := rec.Body.String()
	if rec.Code != http.StatusNotFound || !strings.Contains(body, sharelink.UnavailableTitle) ||
		!strings.Contains(body, `lang="en-GB"`) || !strings.Contains(body, `data-palette="sage"`) ||
		!strings.Contains(body, `<meta name="color-scheme" content="light dark">`) {
		t.Fatalf("neutral page = %d\n%s", rec.Code, body)
	}
	rec = httptest.NewRecorder()
	sharelink.WriteUnavailable(rec, httptest.NewRequest(http.MethodGet, "/", nil), sharelink.Page{Lang: `en" onload="x`, Palette: "<b>"})
	if strings.Contains(rec.Body.String(), "onload") || strings.Contains(rec.Body.String(), "<b>") {
		t.Fatal("page options were not checked")
	}
}

func TestWriteCardForAppPages(t *testing.T) {
	rec := httptest.NewRecorder()
	if err := sharelink.WriteCard(rec, httptest.NewRequest(http.MethodGet, "/", nil), sharelink.Page{}, sharelink.Card{Title: "T", Expires: time.Time{}}); err != nil || rec.Code != http.StatusOK {
		t.Fatal(err, rec.Code)
	}
	rec = httptest.NewRecorder()
	if err := sharelink.WriteCard(rec, httptest.NewRequest(http.MethodGet, "/", nil), sharelink.Page{}, sharelink.Card{Allow: []sharelink.Allowance{{Directive: "script-src"}}}); !errors.Is(err, sharelink.ErrAllowance) || rec.Body.Len() != 0 {
		t.Fatalf("WriteCard with a script allowance = %v, wrote %d bytes", err, rec.Body.Len())
	}
}

func TestTextPreview(t *testing.T) {
	card := sharelink.Card{Title: "Morning\x1b[2J news\u202e", Source: "Daily", Summary: "Preview", Note: "first\nsecond", Quotes: []string{"private selection"}, Sharer: "Lee", Action: sharelink.Action{Label: "Open", URL: "/secret"}}
	for _, accept := range []string{"text/plain", "TEXT/PLAIN", "text/plain;q=0", "*/*", "text/html, text/plain", ""} {
		req := httptest.NewRequest(http.MethodGet, "/share/code", nil)
		req.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		if err := sharelink.WriteCard(w, req, sharelink.Page{}, card); err != nil {
			t.Fatal(err)
		}
		want := strings.EqualFold(accept, "text/plain")
		if strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") != want || w.Header().Get("Vary") != "Accept" {
			t.Fatal(accept, w.Header())
		}
		if want {
			body := w.Body.String()
			for _, s := range []string{"Morning", "Preview", "private selection", "Note from Lee", "Shared by Lee"} {
				if !strings.Contains(body, s) {
					t.Error(s, body)
				}
			}
			if strings.ContainsAny(body, "\x1b\u202e") || strings.Contains(body, "/secret") {
				t.Fatal(body)
			}
		}
	}
}
