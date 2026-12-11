// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
)

func TestParseLimitsBounds(t *testing.T) {
	for _, tc := range []struct {
		waiting, perHour string
		want             join.Limits
		ok               bool
	}{
		{"", "", join.DefaultLimits(), true},
		{" 1 ", " 1 ", join.Limits{Waiting: 1, PerHour: 1}, true},
		{"1000", "60", join.Limits{Waiting: 1000, PerHour: 60}, true},
		{"0050", "05", join.Limits{Waiting: 50, PerHour: 5}, true},
		{"20", "", join.Limits{Waiting: 20, PerHour: 5}, true},
		{"0", "5", join.Limits{}, false},
		{"1001", "5", join.Limits{}, false},
		{"50", "0", join.Limits{}, false},
		{"50", "61", join.Limits{}, false},
		{"-1", "5", join.Limits{}, false},
		{"+5", "5", join.Limits{}, false},
		{"5.5", "5", join.Limits{}, false},
		{"1e3", "5", join.Limits{}, false},
		{"\u0665", "5", join.Limits{}, false},
		{"99999999999999999999", "5", join.Limits{}, false},
		{"50", "five", join.Limits{}, false},
	} {
		got, err := join.ParseLimits(tc.waiting, tc.perHour)
		if got != tc.want || (err == nil) != tc.ok || (err != nil && !errors.Is(err, join.ErrLimits)) {
			t.Errorf("ParseLimits(%q, %q) = %+v, %v; want %+v, ok %v", tc.waiting, tc.perHour, got, err, tc.want, tc.ok)
		}
	}
	for l, want := range map[join.Limits]bool{
		join.DefaultLimits(): true, {Waiting: 1, PerHour: 1}: true, {Waiting: 1000, PerHour: 60}: true,
		{Waiting: 0, PerHour: 5}: false, {Waiting: 1001, PerHour: 5}: false, {Waiting: 50, PerHour: 0}: false, {Waiting: 50, PerHour: 61}: false,
	} {
		if l.Valid() != want {
			t.Errorf("%+v.Valid() = %v", l, !want)
		}
	}
	if got, err := join.ParseLimitsForm(url.Values{"waiting_limit": {"20"}, "hourly_limit": {"10"}}); err != nil || got != (join.Limits{Waiting: 20, PerHour: 10}) {
		t.Errorf("ParseLimitsForm = %+v, %v", got, err)
	}
	if _, err := join.ParseLimitsForm(url.Values{"waiting_limit": {"20", "2000"}}); !errors.Is(err, join.ErrLimits) {
		t.Errorf("a repeated field = %v", err)
	}
}

func FuzzParseLimits(f *testing.F) {
	for _, s := range []string{"", "1", "50", "1000", "1001", "-1", " 7 ", "\u0661"} {
		f.Add(s, s)
	}
	f.Fuzz(func(t *testing.T, waiting, perHour string) {
		l, err := join.ParseLimits(waiting, perHour)
		if err != nil {
			return
		}
		if !l.Valid() {
			t.Fatalf("ParseLimits(%q, %q) accepted %+v", waiting, perHour, l)
		}
		again, err := join.ParseLimits(strconv.Itoa(l.Waiting), strconv.Itoa(l.PerHour))
		if err != nil || again != l {
			t.Fatalf("%+v does not round trip: %+v, %v", l, again, err)
		}
	})
}

func TestLimitsForm(t *testing.T) {
	html := string(join.LimitsForm{Action: "/admin/requests/limits", CSRFField: "csrf", CSRF: "tok",
		Limits: join.Limits{Waiting: 20, PerHour: 3}, Error: "<b>bad</b>", Notice: "Saved."}.HTML())
	for _, want := range []string{`action="/admin/requests/limits"`, `name="csrf" value="tok"`, `name="waiting_limit"`, `value="20"`,
		`min="1" max="1000"`, `name="hourly_limit"`, `value="3"`, `min="1" max="60"`, "&lt;b&gt;bad", "Saved.", "default is 50", "default is 5"} {
		if !strings.Contains(html, want) {
			t.Errorf("the limits form lacks %q", want)
		}
	}
	if got := string(join.LimitsForm{Action: "/l", Limits: join.Limits{Waiting: 5000, PerHour: 0}}.HTML()); !strings.Contains(got, `value="50"`) || !strings.Contains(got, `value="5"`) {
		t.Error("invalid limits must show the defaults")
	}
	if (join.LimitsForm{Action: "https://evil.example/l"}).HTML() != "" {
		t.Error("a remote action rendered")
	}
}

// The owner's limits are read on every request, so a change applies at
// once, without a restart.
func TestWaitingLimitTakesEffectAtOnce(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.setLimits(join.Limits{Waiting: 1, PerHour: 5})
	f.submit(t, "one")
	if _, err := f.requests.Submit(ctx, submission("two")); !errors.Is(err, join.ErrPaused) {
		t.Fatalf("at a cap of 1 = %v", err)
	}
	f.setLimits(join.Limits{Waiting: 2, PerHour: 5})
	if paused, _ := f.requests.Paused(ctx); paused {
		t.Fatal("raising the cap must reopen the form at once")
	}
	f.submit(t, "two")
	f.setLimits(join.Limits{Waiting: 1, PerHour: 5})
	if paused, _ := f.requests.Paused(ctx); !paused {
		t.Fatal("lowering the cap must pause the form at once")
	}
}

func TestLimitsOutsideTheBoundsFallBackToTheDefaults(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.setLimits(join.Limits{Waiting: 0, PerHour: 1000})
	if got, err := f.requests.Limits(ctx); err != nil || got != join.DefaultLimits() {
		t.Fatalf("Limits = %+v, %v; want the defaults", got, err)
	}
	f.submit(t, "one")
	broken := newFixture(t, func(c *join.Config) {
		c.Limits = func(context.Context) (join.Limits, error) { return join.Limits{}, errors.New("settings table gone") }
	})
	if _, err := broken.requests.Submit(ctx, submission("one")); err == nil || join.IsProblem(err) {
		t.Fatalf("a failing limits read = %v, want a server error", err)
	}
	if _, err := broken.requests.Paused(ctx); err == nil {
		t.Fatal("Paused must report the failing read")
	}
	nilLimits, err := join.New(join.Config{Store: jointest.NewMemory(), Mode: func(context.Context) (join.Mode, error) { return join.ModeRequests, nil },
		Hash: jointest.Hash, Username: func(string) error { return nil }, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	if got, err := nilLimits.Limits(ctx); err != nil || got != join.DefaultLimits() {
		t.Fatalf("nil Limits = %+v, %v", got, err)
	}
}

func TestHourlyRateTakesEffectAtOnce(t *testing.T) {
	s := newSite(t)
	s.setLimits(join.Limits{Waiting: 50, PerHour: 2})
	post := func(name string) int {
		s.jar = map[string]*http.Cookie{}
		return s.ask(t, name).status
	}
	if post("one") != http.StatusSeeOther || post("two") != http.StatusSeeOther {
		t.Fatal("the first two requests must pass")
	}
	if got := post("three"); got != http.StatusTooManyRequests {
		t.Fatalf("a third request at 2 an hour = %d", got)
	}
	s.setLimits(join.Limits{Waiting: 50, PerHour: 3})
	if got := post("three"); got != http.StatusSeeOther {
		t.Fatalf("raising the rate must apply at once, got %d", got)
	}
	s.advance(time.Hour)
	s.setLimits(join.Limits{Waiting: 50, PerHour: 3})
	if got := post("four"); got != http.StatusSeeOther {
		t.Fatalf("a new hour must allow requests again, got %d", got)
	}
}

func TestModesAndInvitations(t *testing.T) {
	for mode, want := range map[join.Mode][2]bool{
		join.ModeOpen:       {false, true},
		join.ModeRequests:   {true, true},
		join.ModeInviteOnly: {false, true},
		join.ModeClosed:     {false, false},
		"":                  {false, false},
		"other":             {false, false},
	} {
		if mode.AcceptsRequests() != want[0] || mode.AdmitsInvitations() != want[1] {
			t.Errorf("%q: AcceptsRequests %v, AdmitsInvitations %v; want %v", mode, mode.AcceptsRequests(), mode.AdmitsInvitations(), want)
		}
	}
	if !strings.Contains(join.ModeClosed.Label(), "not even with an invitation") {
		t.Error("the closed label must say invitations do not work")
	}
}

func TestApprovalKeepsTheRecord(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.advance(90 * time.Second)
	r := f.submit(t, "joiner")
	if err := f.requests.Approve(ctx, r.Key(), 0); !errors.Is(err, join.ErrConfig) {
		t.Fatalf("an approval without an owner = %v", err)
	}
	if err := f.requests.Approve(ctx, join.Key{ID: r.ID, Nonce: r.Nonce}, r.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("an account approving itself = %v", err)
	}
	f.advance(time.Hour + 500*time.Millisecond)
	if err := f.requests.Approve(ctx, r.Key(), f.owner); err != nil {
		t.Fatal(err)
	}
	got, err := f.requests.Lookup(ctx, r.ID)
	want := join.Request{ID: r.ID, Username: "joiner", Message: "hi", Via: "form", Requested: r.Requested, State: join.Member,
		Approved: t0.Add(90*time.Second + time.Hour), Approver: f.owner}
	if err != nil || got != want || !got.JoinedByRequest() {
		t.Fatalf("after approval Lookup = %+v, %v; want %+v", got, err, want)
	}
	if member, _ := f.requests.Lookup(ctx, f.member); member.JoinedByRequest() {
		t.Fatal("a member who did not ask must not show a record")
	}
}

func TestRecordShowsHowAMemberJoined(t *testing.T) {
	r := join.Request{ID: 4, Username: "bea", Message: "<b>Sam's cousin</b>\nsecond line", Via: "form", Requested: t0,
		State: join.Member, Approved: t0.Add(48 * time.Hour), Approver: 2}
	html := string(join.Record{Request: r, Approver: "Olive \u202eevil"}.HTML())
	for _, want := range []string{"Joined by request on", "Mar 4, 2026", "approved by", "Olive evil", "Mar 6, 2026", "&lt;b&gt;Sam&#39;s cousin", `dir="auto"`, `datetime="`} {
		if !strings.Contains(html, want) {
			t.Errorf("the record lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "\u202e") || strings.Contains(html, "<b>") {
		t.Error("the record must be plain text")
	}
	gone := r
	gone.Approver = 0
	if got := string(join.Record{Request: gone}.HTML()); !strings.Contains(got, "an owner whose account is gone") {
		t.Errorf("a gone approver: %s", got)
	}
	if got := string(join.Record{Request: r}.HTML()); !strings.Contains(got, "approved by an owner on") {
		t.Errorf("an unnamed approver: %s", got)
	}
	for name, req := range map[string]join.Request{
		"pending":  {ID: 1, Username: "p", Requested: t0, State: join.Pending},
		"no asker": {ID: 1, Username: "m", State: join.Member},
	} {
		if (join.Record{Request: req}).HTML() != "" {
			t.Errorf("%s rendered a record", name)
		}
	}
}

func TestTakenTextFollowsTheApp(t *testing.T) {
	f := newFixture(t, func(c *join.Config) { c.Taken = "that username is already in use" })
	_, err := f.requests.Submit(context.Background(), submission("alice"))
	if !errors.Is(err, join.ErrTaken) || f.requests.Text(err) != "that username is already in use" {
		t.Fatalf("Text = %q for %v", f.requests.Text(err), err)
	}
	if f.requests.Text(join.ErrPaused) != join.ErrPaused.Error() {
		t.Fatal("other problems keep their text")
	}
	if d := newFixture(t); d.requests.Text(join.ErrTaken) != string(join.ErrTaken) || string(join.ErrTaken) != "That username is already taken." {
		t.Fatal("the default taken text")
	}
	pages, err := f.requests.Pages(join.PagesConfig{Prefix: "/join", SignIn: "/login", Cookie: "testapp", RateKey: func(*http.Request) string { return "client" }})
	if err != nil {
		t.Fatal(err)
	}
	s := &site{fixture: f, pages: pages, jar: map[string]*http.Cookie{}}
	if a := s.ask(t, "alice"); a.status != http.StatusConflict || !strings.Contains(a.body, "that username is already in use") || strings.Contains(a.body, string(join.ErrTaken)) {
		t.Fatalf("the form = %d:\n%s", a.status, a.body)
	}
}

type recordingCap struct {
	*jointest.Memory
	limits []int
}

func (r *recordingCap) Create(ctx context.Context, a join.NewAccount, limit int) (join.Request, error) {
	r.limits = append(r.limits, limit)
	return r.Memory.Create(ctx, a, limit)
}

// The store enforces the owner's current cap atomically, so Submit must hand
// it the value read for this request.
func TestCreateGetsTheOwnersCap(t *testing.T) {
	store := &recordingCap{Memory: jointest.NewMemory()}
	f := newFixture(t, func(c *join.Config) { c.Store = store })
	f.setLimits(join.Limits{Waiting: 7, PerHour: 5})
	f.submit(t, "one")
	f.setLimits(join.Limits{Waiting: 900, PerHour: 5})
	f.submit(t, "two")
	if len(store.limits) != 2 || store.limits[0] != 7 || store.limits[1] != 900 {
		t.Fatalf("Create got limits %v; want [7 900]", store.limits)
	}
}
