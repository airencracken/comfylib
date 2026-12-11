// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"context"
	"errors"
	"math/rand/v2"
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

func TestRevokeAllMineRevokesOnlyTheActorsWorkingLinks(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	a1, a2 := f.create(t, alice, story), f.create(t, alice, other)
	b := f.create(t, bob, story)
	gone := f.create(t, alice, story)
	if err := f.links.Revoke(ctx, sharelink.Actor{Member: alice}, gone.Link.ID); err != nil {
		t.Fatal(err)
	}
	f.set(func(f *fixture) { f.now = t0.AddDate(0, 0, -30) })
	old := f.create(t, alice, story) // expired by t0
	f.set(func(f *fixture) { f.now = t0.Add(time.Hour) })

	if n, err := f.links.WorkingMine(ctx, sharelink.Actor{Member: alice}); n != 2 || err != nil {
		t.Fatalf("WorkingMine = %d, %v; want 2", n, err)
	}
	// The owner flag does not widen it: alice as owner still revokes only hers.
	n, err := f.links.RevokeAllMine(ctx, sharelink.Actor{Member: alice, Owner: true})
	if n != 2 || err != nil {
		t.Fatalf("RevokeAllMine = %d, %v; want 2", n, err)
	}
	mustUnavailable(t, f, a1.Token, "revoked all")
	mustUnavailable(t, f, a2.Token, "revoked all")
	if _, err := f.links.Resolve(ctx, b.Token); err != nil {
		t.Fatalf("bob's link stopped: %v", err)
	}
	for _, l := range []sharelink.Created{gone, old} {
		got, err := f.store.Lookup(ctx, l.Link.Key)
		if err != nil {
			t.Fatal(err)
		}
		if l.Link.ID == gone.Link.ID && !got.Revoked.Equal(t0) {
			t.Fatalf("an already revoked link's time changed to %v", got.Revoked)
		}
		if l.Link.ID == old.Link.ID && !got.Revoked.IsZero() {
			t.Fatalf("an expired link was marked revoked at %v", got.Revoked)
		}
	}
	if n, err := f.links.WorkingMine(ctx, sharelink.Actor{Member: alice}); n != 0 || err != nil {
		t.Fatalf("WorkingMine after = %d, %v", n, err)
	}
	if n, err := f.links.RevokeAllMine(ctx, sharelink.Actor{Member: alice}); n != 0 || err != nil {
		t.Fatalf("a second RevokeAllMine = %d, %v", n, err)
	}
}

func TestRevokeAllMineNeedsAMember(t *testing.T) {
	f := newFixture(t)
	b := f.create(t, bob, story)
	for _, actor := range []sharelink.Actor{{}, {Owner: true}, {Member: -bob}} {
		if n, err := f.links.RevokeAllMine(t.Context(), actor); n != 0 || !errors.Is(err, sharelink.ErrNotFound) {
			t.Errorf("RevokeAllMine(%+v) = %d, %v; want ErrNotFound", actor, n, err)
		}
		if n, err := f.links.WorkingMine(t.Context(), actor); n != 0 || !errors.Is(err, sharelink.ErrNotFound) {
			t.Errorf("WorkingMine(%+v) = %d, %v; want ErrNotFound", actor, n, err)
		}
	}
	if _, err := f.links.Resolve(t.Context(), b.Token); err != nil {
		t.Fatalf("an actor with no member stopped bob's link: %v", err)
	}
}

func TestRevokeAllMineWorksWhileSharingIsOff(t *testing.T) {
	f := newFixture(t)
	a := f.create(t, alice, story)
	f.set(func(f *fixture) { f.enabled = false })
	if n, err := f.links.WorkingMine(t.Context(), sharelink.Actor{Member: alice}); n != 1 || err != nil {
		t.Fatalf("WorkingMine while off = %d, %v", n, err)
	}
	if n, err := f.links.RevokeAllMine(t.Context(), sharelink.Actor{Member: alice}); n != 1 || err != nil {
		t.Fatalf("RevokeAllMine while off = %d, %v", n, err)
	}
	f.set(func(f *fixture) { f.enabled = true })
	mustUnavailable(t, f, a.Token, "revoked while sharing was off")
}

// failingStore fails every List and RevokeMember.
type failingStore struct{ *sharelinktest.Memory }

func (failingStore) List(context.Context, sharelink.Filter) ([]sharelink.Link, error) {
	return nil, errDisk
}

func (failingStore) RevokeMember(context.Context, int64, time.Time) (int, error) { return 0, errDisk }

func TestRevokeAllMineReportsStorageErrors(t *testing.T) {
	l, err := sharelink.New(sharelink.Config{Scheme: "tds", Store: failingStore{sharelinktest.NewMemory()},
		Enabled:   func(context.Context) (bool, error) { return true, nil },
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.RevokeAllMine(t.Context(), sharelink.Actor{Member: alice}); !errors.Is(err, errDisk) {
		t.Fatalf("RevokeAllMine = %v", err)
	}
	if _, err := l.WorkingMine(t.Context(), sharelink.Actor{Member: alice}); !errors.Is(err, errDisk) {
		t.Fatalf("WorkingMine = %v", err)
	}
}

// For any mix of links, RevokeAllMine's count equals the member's working
// links beforehand, as WorkingMine and a direct count both report, and every
// other link keeps its state.
func TestRevokeAllMineCountsExactlyTheWorkingLinks(t *testing.T) {
	for seed := range uint64(200) {
		rng := rand.New(rand.NewPCG(seed, 7))
		f := newFixture(t)
		ctx := t.Context()
		for range rng.IntN(25) {
			member := int64(1 + rng.IntN(3))
			f.set(func(f *fixture) { f.now = t0.Add(-time.Duration(rng.IntN(40*24)) * time.Hour) })
			c, err := f.links.Create(ctx, sharelink.Request{Member: member, Item: sharelink.Item{Kind: "story", ID: strconv.Itoa(rng.IntN(5) + 1)},
				Lifetime: sharelink.Lifetimes()[rng.IntN(3)]})
			if errors.Is(err, sharelink.ErrItemLimit) {
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			if rng.IntN(4) == 0 {
				if err := f.links.Revoke(ctx, sharelink.Actor{Member: member}, c.Link.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
		f.set(func(f *fixture) { f.now = t0 })
		before, err := f.store.List(ctx, sharelink.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		for _, l := range before {
			if l.Member == alice && l.Active(t0) {
				want++
			}
		}
		if got, err := f.links.WorkingMine(ctx, sharelink.Actor{Member: alice}); got != want || err != nil {
			t.Fatalf("seed %d: WorkingMine = %d, %v; want %d", seed, got, err, want)
		}
		if got, err := f.links.RevokeAllMine(ctx, sharelink.Actor{Member: alice}); got != want || err != nil {
			t.Fatalf("seed %d: RevokeAllMine = %d, %v; want %d", seed, got, err, want)
		}
		checkOnlyAlicesWorkingLinksChanged(t, seed, f, before)
	}
}

func checkOnlyAlicesWorkingLinksChanged(t *testing.T, seed uint64, f *fixture, before []sharelink.Link) {
	t.Helper()
	for _, l := range before {
		got, err := f.store.Lookup(t.Context(), l.Key)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case l.Member == alice && l.Active(t0):
			if !got.Revoked.Equal(t0) {
				t.Fatalf("seed %d: alice's working link %d was not revoked: %v", seed, l.ID, got.Revoked)
			}
		case !got.Revoked.Equal(l.Revoked):
			t.Fatalf("seed %d: link %d of member %d changed from %v to %v", seed, l.ID, l.Member, l.Revoked, got.Revoked)
		}
	}
}

// Links made while RevokeAllMine runs are either revoked and counted or left
// working; none is counted and still working, and none is revoked uncounted.
func TestRevokeAllMineIsAtomicWithCreates(t *testing.T) {
	f := newFixture(t)
	f.set(func(f *fixture) { f.now = t0 })
	ctx := t.Context()
	for round := range 30 {
		for range 3 {
			f.create(t, alice, story)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		var n int
		var revokeErr error
		wg.Go(func() {
			<-start
			n, revokeErr = f.links.RevokeAllMine(ctx, sharelink.Actor{Member: alice})
		})
		for range 10 {
			wg.Go(func() {
				<-start
				if _, err := f.links.Create(ctx, sharelink.Request{Member: alice, Item: other, Lifetime: sharelink.DefaultLifetime()}); err != nil && !errors.Is(err, sharelink.ErrItemLimit) {
					t.Error(err)
				}
			})
		}
		close(start)
		wg.Wait()
		if revokeErr != nil {
			t.Fatal(revokeErr)
		}
		all, err := f.store.List(ctx, sharelink.Filter{Member: alice})
		if err != nil {
			t.Fatal(err)
		}
		revokedNow := 0
		for _, l := range all {
			if l.Revoked.Equal(f.now) {
				revokedNow++
			}
		}
		if revokedNow != n || n < 3 {
			t.Fatalf("round %d: RevokeAllMine reported %d, revoked %d at %v", round, n, revokedNow, f.now)
		}
		f.set(func(f *fixture) { f.now = f.now.Add(time.Second) })
	}
}

func TestParseRevokeAll(t *testing.T) {
	if err := sharelink.ParseRevokeAll(url.Values{"confirm": {"1"}}); err != nil {
		t.Fatalf("a ticked box = %v", err)
	}
	for _, values := range []url.Values{{}, {"confirm": {""}}, {"confirm": {"0"}}, {"confirm": {"on"}}, {"confirm": {"true"}},
		{"confirm": {" 1"}}, {"Confirm": {"1"}}, {"confirm": {"1\x00"}}} {
		if err := sharelink.ParseRevokeAll(values); !errors.Is(err, sharelink.ErrNotConfirmed) {
			t.Errorf("ParseRevokeAll(%v) = %v; want ErrNotConfirmed", values, err)
		}
	}
	if strings.Contains(sharelink.ErrNotConfirmed.Error(), "sharelink:") {
		t.Fatal("ErrNotConfirmed is shown to members and must read without a package prefix")
	}
}

func TestRevokedNotice(t *testing.T) {
	for n, want := range map[int]string{
		-1: "You had no working links, so nothing changed.",
		0:  "You had no working links, so nothing changed.",
		1:  "Revoked 1 link. Anyone holding it will see that it is no longer available.",
		2:  "Revoked 2 links. Anyone holding one of them will see that it is no longer available.",
		37: "Revoked 37 links. Anyone holding one of them will see that it is no longer available.",
	} {
		if got := sharelink.RevokedNotice(n); got != want {
			t.Errorf("RevokedNotice(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestRevokeAllMarkup(t *testing.T) {
	html := string(sharelink.RevokeAll{Action: "/shared/links/revoke-all", CSRFField: "csrf", CSRF: "c", Working: 3}.HTML())
	for _, want := range []string{
		`<section class="comfy-share-revoke-all" aria-labelledby="comfy-share-revoke-all-title">`,
		`<h2 id="comfy-share-revoke-all-title">Revoke all your links</h2>`,
		`<p id="comfy-share-revoke-all-help">You have 3 working links. Anyone holding one of your links will see that it is no longer available.</p>`,
		`<details class="comfy-confirm comfy-share-revoke-all-confirm"><summary>Revoke all my links…</summary>`,
		`<form class="comfy-share-revoke-all-form" action="/shared/links/revoke-all" method="post">`,
		`<input type="hidden" name="csrf" value="c">`,
		`<input type="checkbox" name="confirm" value="1" required aria-describedby="comfy-share-revoke-all-help"> Yes, stop all 3 of my working links now</label>`,
		`<button type="submit" class="comfy-share-revoke">Revoke all my links</button>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("revoke-all lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "role=") || strings.Contains(html, " open") {
		t.Fatalf("with no notice or error there is nothing to announce and the disclosure stays shut:\n%s", html)
	}
	one := string(sharelink.RevokeAll{Action: "/r", Working: 1}.HTML())
	if !strings.Contains(one, "You have 1 working link.") || !strings.Contains(one, "Yes, stop my working link now") || strings.Contains(one, `type="hidden"`) {
		t.Fatalf("one link:\n%s", one)
	}
}

func TestRevokeAllStates(t *testing.T) {
	for _, r := range []sharelink.RevokeAll{{Action: "/r"}, {Action: "/r", Working: -4}} {
		if html := r.HTML(); html != "" {
			t.Errorf("with no working links and nothing to say, %+v rendered %s", r, html)
		}
	}
	done := string(sharelink.RevokeAll{Action: "/r", CSRFField: "csrf", CSRF: "c", Notice: sharelink.RevokedNotice(4)}.HTML())
	if !strings.Contains(done, `<p class="comfy-notice" role="status">Revoked 4 links.`) || strings.Contains(done, "<form") || strings.Contains(done, "<details") {
		t.Fatalf("after revoking, the notice shows and there is no form:\n%s", done)
	}
	failed := string(sharelink.RevokeAll{Action: "/r", Working: 2, Error: sharelink.ErrNotConfirmed.Error()}.HTML())
	if !strings.Contains(failed, `role="alert">tick the box to confirm`) || !strings.Contains(failed, `comfy-share-revoke-all-confirm" open>`) {
		t.Fatalf("an error is announced and reopens the disclosure:\n%s", failed)
	}
	for _, bad := range []string{"", "https://evil.example/", "//evil.example/", "javascript:alert(1)", "/a/../b", "relative"} {
		if html := (sharelink.RevokeAll{Action: bad, Working: 5, Notice: "x"}).HTML(); html != "" {
			t.Errorf("RevokeAll with action %q rendered %s", bad, html)
		}
	}
}

func TestRevokeAllEscapesEveryField(t *testing.T) {
	evil := `"><script>alert(1)</script>`
	html := string(sharelink.RevokeAll{Action: `/r?x="><b>`, CSRFField: evil, CSRF: evil, Working: 2, Error: evil, Notice: evil}.HTML())
	if html == "" {
		t.Fatal("rendered nothing")
	}
	if strings.Contains(html, "<script") || strings.Contains(html, `"><b>`) {
		t.Fatalf("a field became markup:\n%s", html)
	}
	if strings.Count(html, "&#34;&gt;&lt;script&gt;alert(1)&lt;/script&gt;") != 4 {
		t.Fatalf("every field must be escaped and kept:\n%s", html)
	}
}

func TestMemberLinksMarkup(t *testing.T) {
	now := t0.Add(time.Hour)
	working := sharelink.Link{ID: 1, Key: sharelink.Key{Prefix: "abc123def456"}, Created: t0, Expires: t0.AddDate(0, 0, 7)}
	page := sharelink.MemberLinks{Enabled: true,
		RevokeAll: sharelink.RevokeAll{Action: "/links/revoke-all", CSRFField: "csrf", CSRF: "c", Working: 1},
		List:      sharelink.List{Now: now, CSRFField: "csrf", CSRF: "c", Rows: []sharelink.Row{{Link: working, Title: "Rivers", RevokeURL: "/links/1/revoke"}}},
	}
	html := string(page.HTML())
	revokeAll, list := strings.Index(html, "comfy-share-revoke-all"), strings.Index(html, "comfy-share-links")
	if !strings.HasPrefix(html, `<div class="comfy-share-mine">`) || revokeAll < 0 || list < 0 || revokeAll > list {
		t.Fatalf("the page is the revoke-all control above the list:\n%s", html)
	}
	if strings.Contains(html, "turned off") {
		t.Fatalf("no off notice while sharing is on:\n%s", html)
	}

	page.Enabled = false
	off := string(page.HTML())
	if !strings.Contains(off, `<p class="comfy-notice" role="status">Sharing by link is turned off on this site. Your links do not work until it is turned back on, but you can still revoke them.</p>`) ||
		!strings.Contains(off, "<form class=\"comfy-share-revoke-all-form\"") {
		t.Fatalf("while sharing is off the member is told so and can still revoke:\n%s", off)
	}
	page.Disabled = "Your household owner has <b>paused</b> links."
	if custom := string(page.HTML()); !strings.Contains(custom, "Your household owner has &lt;b&gt;paused&lt;/b&gt; links.") {
		t.Fatalf("a custom off notice is escaped:\n%s", custom)
	}

	empty := string(sharelink.MemberLinks{Enabled: true, RevokeAll: sharelink.RevokeAll{Action: "/links/revoke-all"},
		List: sharelink.List{Empty: "You have not shared anything by link yet."}}.HTML())
	if strings.Contains(empty, "comfy-share-revoke-all") || !strings.Contains(empty, `<p class="comfy-share-empty">You have not shared anything by link yet.</p>`) {
		t.Fatalf("with no links there is no revoke-all control, only the empty list:\n%s", empty)
	}
}

// memberApp is a member's links page and its revoke-all route built the way
// docs/share-links.md tells an app to: the member from the session, CSRF
// checked first, ParseRevokeAll, RevokeAllMine, then a redirect.
type memberApp struct {
	f      *fixture
	notice string
}

const appCSRF = "csrf-ok"

func (a *memberApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	member, err := strconv.ParseInt(r.Header.Get("X-Member"), 10, 64)
	if err != nil || member <= 0 {
		http.Error(w, "sign in", http.StatusUnauthorized)
		return
	}
	actor := sharelink.Actor{Member: member}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/links":
		a.page(w, r, actor, "")
	case r.Method == http.MethodPost && r.URL.Path == "/links/revoke-all":
		if err := r.ParseForm(); err != nil || r.PostForm.Get("csrf") != appCSRF {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if err := sharelink.ParseRevokeAll(r.PostForm); err != nil {
			a.page(w, r, actor, err.Error())
			return
		}
		n, err := a.f.links.RevokeAllMine(r.Context(), actor)
		if err != nil {
			http.Error(w, "server error", http.StatusInternalServerError)
			return
		}
		a.notice = sharelink.RevokedNotice(n) // the app's flash
		http.Redirect(w, r, "/links", http.StatusSeeOther)
	default:
		http.NotFound(w, r)
	}
}

func (a *memberApp) page(w http.ResponseWriter, r *http.Request, actor sharelink.Actor, formError string) {
	ctx := r.Context()
	mine, err := a.f.links.List(ctx, actor, sharelink.Filter{Limit: 100})
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	working, err := a.f.links.WorkingMine(ctx, actor)
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	enabled, err := a.f.links.Enabled(ctx)
	if err != nil {
		http.Error(w, "server error", http.StatusInternalServerError)
		return
	}
	rows := make([]sharelink.Row, 0, len(mine))
	for _, l := range mine {
		rows = append(rows, sharelink.Row{Link: l, Title: "Story " + l.Item.ID, RevokeURL: "/links/" + strconv.FormatInt(l.ID, 10) + "/revoke"})
	}
	notice := a.notice
	a.notice = ""
	body := sharelink.MemberLinks{Enabled: enabled,
		RevokeAll: sharelink.RevokeAll{Action: "/links/revoke-all", CSRFField: "csrf", CSRF: appCSRF, Working: working, Notice: notice, Error: formError},
		List:      sharelink.List{Rows: rows, CSRFField: "csrf", CSRF: appCSRF, Now: a.f.now}}.HTML()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte("<h1>Your share links</h1>" + string(body))) // a recorder cannot fail
}

func (a *memberApp) do(t *testing.T, member int64, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Member", strconv.FormatInt(member, 10))
	rec := httptest.NewRecorder()
	a.ServeHTTP(rec, req)
	return rec
}

func TestMemberLinksPageEndToEnd(t *testing.T) {
	f := newFixture(t)
	app := &memberApp{f: f}
	a1, a2, b := f.create(t, alice, story), f.create(t, alice, other), f.create(t, bob, story)

	page := app.do(t, alice, http.MethodGet, "/links", nil).Body.String()
	if !strings.Contains(page, "You have 2 working links.") || strings.Count(page, `class="comfy-share-link"`) != 2 {
		t.Fatalf("alice's page:\n%s", page)
	}
	unticked := app.do(t, alice, http.MethodPost, "/links/revoke-all", url.Values{"csrf": {appCSRF}})
	if unticked.Code != http.StatusOK || !strings.Contains(unticked.Body.String(), `role="alert">tick the box`) {
		t.Fatalf("an unticked post = %d:\n%s", unticked.Code, unticked.Body.String())
	}
	if _, err := f.links.Resolve(t.Context(), a1.Token); err != nil {
		t.Fatal("an unticked post revoked a link")
	}
	done := app.do(t, alice, http.MethodPost, "/links/revoke-all", url.Values{"csrf": {appCSRF}, "confirm": {"1"}, "member": {"2"}})
	if done.Code != http.StatusSeeOther || done.Header().Get("Location") != "/links" {
		t.Fatalf("a confirmed post = %d %s", done.Code, done.Header().Get("Location"))
	}
	mustUnavailable(t, f, a1.Token, "revoked from the page")
	mustUnavailable(t, f, a2.Token, "revoked from the page")
	if _, err := f.links.Resolve(t.Context(), b.Token); err != nil {
		t.Fatalf("bob's link stopped: %v", err)
	}
	after := app.do(t, alice, http.MethodGet, "/links", nil).Body.String()
	if !strings.Contains(after, `role="status">Revoked 2 links.`) || strings.Contains(after, "<details") || strings.Count(after, "Revoked</span>") != 2 {
		t.Fatalf("after revoking, the page reports the count, offers no form and lists both links as revoked:\n%s", after)
	}
	if again := app.do(t, alice, http.MethodGet, "/links", nil).Body.String(); strings.Contains(again, "comfy-share-revoke-all") {
		t.Fatalf("with no working links and the notice shown once, the control is gone:\n%s", again)
	}
}

func TestMemberAppKeepsTheRevokeAllContract(t *testing.T) {
	f := newFixture(t)
	app := &memberApp{f: f}
	sharelinktest.CheckRevokeAll(t, sharelinktest.RevokeAllSetup{
		Store: f.store,
		Items: [3]sharelink.Item{story, other, {Kind: "story", ID: "44"}},
		Post: func(t *testing.T, member int64, form url.Values, csrf bool) int {
			if csrf {
				form.Set("csrf", appCSRF)
			}
			return app.do(t, member, http.MethodPost, "/links/revoke-all", form).Code
		},
		Disable: func(*testing.T) { f.set(func(f *fixture) { f.enabled = false }) },
		Now:     func() time.Time { return f.now },
	})
}

func FuzzRevokeAllEscapes(f *testing.F) {
	f.Add("/links/revoke-all", "csrf", "tok", "Revoked 2 links.", "", 2)
	f.Add("/r", `"><script>`, "<b>", "<img src=x onerror=alert(1)>", "\u202e", 1)
	f.Fuzz(func(t *testing.T, action, field, csrf, notice, errText string, working int) {
		r := sharelink.RevokeAll{Action: action, CSRFField: field, CSRF: csrf, Working: working, Notice: notice, Error: errText}
		html := string(r.HTML())
		if html == "" {
			return
		}
		// The same control with every markup character taken out of the
		// fields must have exactly as many: no field adds a tag or breaks out
		// of an attribute.
		strip := strings.NewReplacer("<", "", ">", "", `"`, "", "'", "", "&", "")
		r.CSRFField, r.CSRF, r.Notice, r.Error = strip.Replace(field), strip.Replace(csrf), strip.Replace(notice), strip.Replace(errText)
		if r.Notice == "" && notice != "" {
			r.Notice = "x"
		}
		if r.Error == "" && errText != "" {
			r.Error = "x"
		}
		if r.CSRFField == "" && field != "" {
			r.CSRFField = "x"
		}
		plain := string(r.HTML())
		for _, c := range []string{"<", ">", `"`} {
			if strings.Count(html, c) != strings.Count(plain, c) {
				t.Fatalf("a field changed the markup's %s count:\n%s\n---\n%s", c, html, plain)
			}
		}
		if strings.Count(html, "<form") > 1 || (working <= 0 && strings.Contains(html, "<form")) {
			t.Fatalf("working=%d rendered:\n%s", working, html)
		}
	})
}
