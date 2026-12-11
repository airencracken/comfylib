// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelinktest

import (
	"context"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
)

// RevokeAllSetup describes an app's "Revoke all my links" route to
// CheckRevokeAll.
type RevokeAllSetup struct {
	// Store is the store behind the Links the app's handler uses, with
	// MemberA and MemberB as ordinary members, neither of them the owner.
	// CheckRevokeAll makes links in it directly. Required.
	Store sharelink.Store
	// Items are three items both members may link to. Zero items mean
	// {"item","1"}, {"item","2"} and {"item","3"}.
	Items [3]sharelink.Item
	// Post sends form to the app's real revoke-all route, signed in as
	// member, and returns the response status. When csrf is true it adds the
	// app's valid CSRF field to form; when false it sends none. Required.
	Post func(t *testing.T, member int64, form url.Values, csrf bool) int
	// Disable turns the owner's switch off for the rest of the test. When
	// set, CheckRevokeAll proves a member can still revoke all their links
	// while sharing is off.
	Disable func(t *testing.T)
	// Now is the app's clock. Nil means time.Now.
	Now func() time.Time
}

// spoofed are fields an attacker might add to name another member. A handler
// must take the member from the session and ignore all of them.
var spoofed = []string{"member", "member_id", "memberID", "user", "user_id", "userID", "uid", "actor", "id", "owner", "as"}

// memberLinks are one member's links in each state.
type memberLinks struct {
	working       []sharelink.Link
	expired       sharelink.Link
	revoked       sharelink.Link
	revokedBefore time.Time
}

// CheckRevokeAll proves an app's revoke-all route keeps its promises: it
// needs the CSRF field and the ticked confirmation box; it revokes only the
// signed-in member's working links whatever member or owner fields the form
// carries; another member's links keep working; links already revoked keep
// their time and expired ones are untouched; a second post is harmless; and,
// when Disable is set, it works while the owner has turned sharing off.
//
// The route answers below 400 when it revokes; what it answers otherwise,
// and where it redirects, is the app's choice, except that a post without
// CSRF must be refused with 400 or above.
func CheckRevokeAll(t *testing.T, s RevokeAllSetup) {
	t.Helper()
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	items := StoreSetup{Items: s.Items}.items()
	a := s.arrange(t, MemberA, items, now())
	b := s.arrange(t, MemberB, items, now())
	confirmed := func() url.Values { return url.Values{sharelink.FieldConfirm: {"1"}} }

	if status := s.Post(t, MemberA, confirmed(), false); status < 400 {
		t.Errorf("a post without the CSRF field answered %d, want a refusal", status)
	}
	s.expectUntouched(t, "after a post without CSRF", a, b)

	for name, form := range map[string]url.Values{
		"without the box":         {},
		"with the box not ticked": {sharelink.FieldConfirm: {"0"}},
		"with the box as on":      {sharelink.FieldConfirm: {"on"}},
	} {
		if status := s.Post(t, MemberA, form, true); status >= 500 {
			t.Errorf("a post %s answered %d", name, status)
		}
		s.expectUntouched(t, "after a post "+name, a, b)
	}

	form := confirmed()
	for _, field := range spoofed {
		form.Set(field, strconv.FormatInt(MemberB, 10))
	}
	form.Set("owner", "1")
	if status := s.Post(t, MemberA, form, true); status >= 400 {
		t.Fatalf("a confirmed post answered %d", status)
	}
	s.expectRevoked(t, "member A, who posted", a)
	s.expectUntouched(t, "member B, whom the form named", b)

	if status := s.Post(t, MemberA, confirmed(), true); status >= 400 {
		t.Errorf("a second confirmed post answered %d", status)
	}
	s.expectUntouched(t, "member B after A posted twice", b)

	if s.Disable == nil {
		return
	}
	s.Disable(t)
	if status := s.Post(t, MemberB, confirmed(), true); status >= 400 {
		t.Fatalf("a confirmed post while sharing is off answered %d", status)
	}
	s.expectRevoked(t, "member B while sharing is off", b)
}

// arrange makes member two working links, one expired and one revoked.
func (s RevokeAllSetup) arrange(t *testing.T, member int64, items [3]sharelink.Item, now time.Time) memberLinks {
	t.Helper()
	now = now.UTC().Truncate(time.Second)
	ctx := context.Background()
	m := memberLinks{revokedBefore: now.Add(-10 * time.Minute)}
	for i := range 2 {
		m.working = append(m.working, mustCreate(t, s.Store, newLink(items[i], member, now.Add(-time.Hour), 7), wide))
	}
	m.expired = mustCreate(t, s.Store, newLink(items[2], member, now.AddDate(0, 0, -30), 1), wide)
	m.revoked = mustCreate(t, s.Store, newLink(items[2], member, now.Add(-time.Hour), 7), wide)
	if ok, err := s.Store.RevokeAny(ctx, m.revoked.ID, m.revokedBefore); !ok || err != nil {
		t.Fatalf("RevokeAny = %v, %v", ok, err)
	}
	return m
}

func (s RevokeAllSetup) lookup(t *testing.T, l sharelink.Link) sharelink.Link {
	t.Helper()
	got, err := s.Store.Lookup(context.Background(), l.Key)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	return got
}

// expectUntouched checks that no link of the given members changed state.
func (s RevokeAllSetup) expectUntouched(t *testing.T, when string, members ...memberLinks) {
	t.Helper()
	for _, m := range members {
		for _, l := range m.working {
			if got := s.lookup(t, l); !got.Revoked.IsZero() {
				t.Errorf("%s: a working link was revoked", when)
			}
		}
		s.expectSettled(t, when, m)
	}
}

// expectRevoked checks that every working link of m was revoked and the
// rest kept their state.
func (s RevokeAllSetup) expectRevoked(t *testing.T, who string, m memberLinks) {
	t.Helper()
	for _, l := range m.working {
		if got := s.lookup(t, l); got.Revoked.IsZero() {
			t.Errorf("%s: a working link is still working", who)
		}
	}
	s.expectSettled(t, who, m)
}

// expectSettled checks that m's expired and already revoked links kept
// their state.
func (s RevokeAllSetup) expectSettled(t *testing.T, when string, m memberLinks) {
	t.Helper()
	if got := s.lookup(t, m.expired); !got.Revoked.IsZero() {
		t.Errorf("%s: an expired link was marked revoked", when)
	}
	if got := s.lookup(t, m.revoked); !got.Revoked.Equal(m.revokedBefore) {
		t.Errorf("%s: an already revoked link's time changed from %v to %v", when, m.revokedBefore, got.Revoked)
	}
}
