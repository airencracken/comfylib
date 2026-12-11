// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelinktest

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
)

// Members the store checks use. An app whose links table references its
// users table must create these accounts before returning a store.
const (
	MemberA int64 = 1
	MemberB int64 = 2
)

// Scheme is the token scheme the checks mint with.
const Scheme sharelink.Scheme = "chk"

// Start is the clock the checks begin from.
var Start = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// StoreSetup describes an app's Store to CheckStore.
type StoreSetup struct {
	// Open returns an empty store in which MemberA and MemberB exist.
	// Required.
	Open func(t *testing.T) sharelink.Store
	// Items are three different items the store accepts. An app whose
	// links reference its own rows creates them in Open. Zero items mean
	// {"item","1"}, {"item","2"} and {"item","3"}.
	Items [3]sharelink.Item
	// Include are the include values the store can keep, in the order a
	// link lists them. Nil means {"h2", "h1"}. An app that keeps only a
	// flag, as Imvault keeps its download flag, passes that one value.
	Include []string
}

func (s StoreSetup) items() [3]sharelink.Item {
	if s.Items[0].Kind == "" {
		return [3]sharelink.Item{{Kind: "item", ID: "1"}, {Kind: "item", ID: "2"}, {Kind: "item", ID: "3"}}
	}
	return s.Items
}

func newLink(item sharelink.Item, member int64, created time.Time, days int) sharelink.Link {
	minted := Scheme.New()
	return sharelink.Link{Item: item, Member: member, Key: minted.Key, Note: "a note",
		Created: created, Expires: created.AddDate(0, 0, days)}
}

func mustCreate(t *testing.T, s sharelink.Store, link sharelink.Link, limits sharelink.Limits) sharelink.Link {
	t.Helper()
	got, err := s.Create(context.Background(), link, limits)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return got
}

func same(a, b sharelink.Link) bool {
	return a.ID == b.ID && a.Item == b.Item && a.Member == b.Member && a.Key == b.Key && a.Note == b.Note &&
		slices.Equal(a.Include, b.Include) && a.Created.Equal(b.Created) && a.Expires.Equal(b.Expires) &&
		a.Revoked.Equal(b.Revoked)
}

var wide = sharelink.Limits{PerItem: 1000, PerMember: 1000}

// CheckStore proves an app's Store keeps the promises sharelink relies on:
// faithful round trips keyed by digest alone, limits enforced atomically
// even under concurrent creates, expiry boundaries, revocation that a member
// cannot use on another member's link, and revoking all of a member's links:
// only working ones, counted exactly, even while new links are being made.
func CheckStore(t *testing.T, setup StoreSetup) {
	t.Helper()
	items := setup.items()
	include := setup.Include
	if include == nil {
		include = []string{"h2", "h1"}
	}
	t.Run("round trip by digest", func(t *testing.T) { checkRoundTrip(t, setup.Open(t), items, include) })
	t.Run("limits", func(t *testing.T) { checkLimits(t, setup.Open(t), items) })
	t.Run("limits are atomic", func(t *testing.T) { checkAtomic(t, setup.Open, items) })
	t.Run("expiry boundary", func(t *testing.T) { checkExpiry(t, setup.Open(t), items) })
	t.Run("list", func(t *testing.T) { checkList(t, setup.Open(t), items) })
	t.Run("revocation scope", func(t *testing.T) { checkRevoke(t, setup.Open(t), items) })
	t.Run("revoke a member's links", func(t *testing.T) { checkRevokeMember(t, setup.Open(t), items) })
	t.Run("revoke a member's links is atomic", func(t *testing.T) { checkRevokeMemberAtomic(t, setup.Open(t), items) })
}

func checkRoundTrip(t *testing.T, s sharelink.Store, items [3]sharelink.Item, include []string) {
	ctx := context.Background()
	link := newLink(items[0], MemberA, Start, 7)
	link.Include = slices.Clone(include)
	link.Note = "Line one\n\nשלום \u202eevil\u202c 漢字"
	got := mustCreate(t, s, link, wide)
	if got.ID <= 0 {
		t.Fatalf("Create must assign a positive ID, got %d", got.ID)
	}
	link.ID = got.ID
	if !same(got, link) {
		t.Fatalf("Create returned %+v, want %+v", got, link)
	}
	found, err := s.Lookup(ctx, link.Key)
	if err != nil || !same(found, link) {
		t.Fatalf("Lookup = %+v, %v; want %+v", found, err, link)
	}
	other := newLink(items[0], MemberA, Start, 7)
	if l, err := s.Lookup(ctx, other.Key); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("an unknown digest must give ErrNotFound, got %+v, %v", l, err)
	}
	// Same prefix, different digest: a store may find the row by prefix,
	// but it must not report the forged digest as the link's.
	forged := sharelink.Key{Prefix: link.Prefix, Digest: other.Digest}
	if l, err := s.Lookup(ctx, forged); err == nil && l.Digest == forged.Digest {
		t.Fatal("Lookup reported a forged digest as stored")
	}
	second := newLink(items[1], MemberB, Start.Add(time.Second), 1)
	second.Note, second.Include = "", nil
	got2 := mustCreate(t, s, second, wide)
	if got2.ID == got.ID || got2.Note != "" || len(got2.Include) != 0 {
		t.Fatalf("second link = %+v", got2)
	}
}

func checkLimits(t *testing.T, s sharelink.Store, items [3]sharelink.Item) {
	ctx := context.Background()
	limits := sharelink.Limits{PerItem: 3, PerMember: 4}
	for i := range 3 {
		mustCreate(t, s, newLink(items[0], MemberA+int64(i%2), Start.Add(time.Duration(i)*time.Second), 7), limits)
	}
	if _, err := s.Create(ctx, newLink(items[0], MemberB, Start.Add(time.Minute), 7), limits); !errors.Is(err, sharelink.ErrItemLimit) {
		t.Fatalf("a fourth working link on one item must give ErrItemLimit, got %v", err)
	}
	// MemberA has two working links; two more on another item reach four.
	for i := range 2 {
		mustCreate(t, s, newLink(items[1], MemberA, Start.Add(time.Minute+time.Duration(i)*time.Second), 7), limits)
	}
	if _, err := s.Create(ctx, newLink(items[2], MemberA, Start.Add(2*time.Minute), 7), limits); !errors.Is(err, sharelink.ErrMemberLimit) {
		t.Fatalf("a fifth working link for one member must give ErrMemberLimit, got %v", err)
	}
	// Revoked links, and links expired by the new link's creation, do not count.
	links, err := s.List(ctx, sharelink.Filter{Item: items[0]})
	if err != nil || len(links) != 3 {
		t.Fatalf("List = %d links, %v", len(links), err)
	}
	if ok, err := s.RevokeAny(ctx, links[0].ID, Start.Add(3*time.Minute)); !ok || err != nil {
		t.Fatalf("RevokeAny = %v, %v", ok, err)
	}
	mustCreate(t, s, newLink(items[0], MemberB, Start.Add(4*time.Minute), 7), limits)
	mustCreate(t, s, newLink(items[0], MemberB, Start.AddDate(0, 0, 7).Add(time.Hour), 7), limits)
}

func checkAtomic(t *testing.T, open func(t *testing.T) sharelink.Store, items [3]sharelink.Item) {
	for _, tc := range []struct {
		name   string
		limits sharelink.Limits
		want   error
		item   func(i int) sharelink.Item
		member func(i int) int64
	}{
		{"per item", sharelink.Limits{PerItem: 5, PerMember: 1000}, sharelink.ErrItemLimit,
			func(int) sharelink.Item { return items[0] }, func(i int) int64 { return MemberA + int64(i%2) }},
		{"per member", sharelink.Limits{PerItem: 1000, PerMember: 5}, sharelink.ErrMemberLimit,
			func(i int) sharelink.Item { return items[i%3] }, func(int) int64 { return MemberA }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := open(t)
			var made, refused atomic.Int32
			var wg sync.WaitGroup
			errs := make(chan error, 40)
			for i := range 40 {
				wg.Go(func() {
					_, err := s.Create(context.Background(), newLink(tc.item(i), tc.member(i), Start, 7), tc.limits)
					switch {
					case err == nil:
						made.Add(1)
					case errors.Is(err, tc.want):
						refused.Add(1)
					default:
						errs <- err
					}
				})
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Errorf("concurrent Create: %v", err)
			}
			if made.Load() != 5 || refused.Load() != 35 {
				t.Fatalf("40 concurrent creates against a limit of 5: %d made, %d refused", made.Load(), refused.Load())
			}
		})
	}
}

func checkExpiry(t *testing.T, s sharelink.Store, items [3]sharelink.Item) {
	ctx := context.Background()
	clock := Start
	links, err := sharelink.New(sharelink.Config{Scheme: Scheme, Store: s, Now: func() time.Time { return clock },
		Enabled:   func(context.Context) (bool, error) { return true, nil },
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	created, err := links.Create(ctx, sharelink.Request{Member: MemberA, Item: items[0], Lifetime: sharelink.Lifetimes()[0]})
	if err != nil {
		t.Fatal(err)
	}
	if !created.Link.Expires.Equal(Start.Add(24 * time.Hour)) {
		t.Fatalf("a one-day link made at %v expires at %v", Start, created.Link.Expires)
	}
	clock = created.Link.Expires.Add(-time.Second)
	if _, err := links.Resolve(ctx, created.Token); err != nil {
		t.Fatalf("a link must work until its last second, got %v", err)
	}
	if got, err := s.List(ctx, sharelink.Filter{WorkingAt: clock}); err != nil || len(got) != 1 {
		t.Fatalf("List working one second before expiry = %d, %v", len(got), err)
	}
	clock = created.Link.Expires
	if _, err := links.Resolve(ctx, created.Token); !errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("a link must stop working at its expiry, got %v", err)
	}
	if got, err := s.List(ctx, sharelink.Filter{WorkingAt: clock}); err != nil || len(got) != 0 {
		t.Fatalf("List working at expiry = %d, %v", len(got), err)
	}
	clock = Start
	last := created.Token[len(created.Token)-1]
	swap := "a"
	if last == 'a' {
		swap = "b"
	}
	if _, err := links.Resolve(ctx, created.Token[:len(created.Token)-1]+swap); !errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("a token with one character changed must not resolve, got %v", err)
	}
}

func checkList(t *testing.T, s sharelink.Store, items [3]sharelink.Item) {
	ctx := context.Background()
	var made []sharelink.Link
	for i, spec := range []struct {
		item   int
		member int64
	}{{0, MemberA}, {1, MemberA}, {0, MemberB}, {2, MemberB}} {
		made = append(made, mustCreate(t, s, newLink(items[spec.item], spec.member, Start.Add(time.Duration(i)*time.Hour), 1), wide))
	}
	ids := func(links []sharelink.Link) []int64 {
		out := make([]int64, len(links))
		for i, l := range links {
			out[i] = l.ID
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		filter sharelink.Filter
		want   []int
	}{
		{"all, newest first", sharelink.Filter{}, []int{3, 2, 1, 0}},
		{"member", sharelink.Filter{Member: MemberA}, []int{1, 0}},
		{"item", sharelink.Filter{Item: items[0]}, []int{2, 0}},
		{"member and item", sharelink.Filter{Member: MemberB, Item: items[0]}, []int{2}},
		{"working at an expiry instant", sharelink.Filter{WorkingAt: Start.Add(25 * time.Hour)}, []int{3, 2}},
		{"limit", sharelink.Filter{Limit: 2}, []int{3, 2}},
	} {
		got, err := s.List(ctx, tc.filter)
		want := make([]int64, len(tc.want))
		for i, w := range tc.want {
			want[i] = made[w].ID
		}
		if err != nil || !slices.Equal(ids(got), want) {
			t.Errorf("%s: List = %v, %v; want %v", tc.name, ids(got), err, want)
		}
	}
}

func checkRevoke(t *testing.T, s sharelink.Store, items [3]sharelink.Item) {
	ctx := context.Background()
	a := mustCreate(t, s, newLink(items[0], MemberA, Start, 7), wide)
	if ok, err := s.Revoke(ctx, a.ID, MemberB, Start.Add(time.Hour)); ok || err != nil {
		t.Fatalf("a member must not revoke another member's link: Revoke = %v, %v", ok, err)
	}
	if got, err := s.Lookup(ctx, a.Key); err != nil || !got.Revoked.IsZero() {
		t.Fatalf("after another member's revoke the link is %+v, %v", got, err)
	}
	if ok, err := s.Revoke(ctx, a.ID+1000, MemberA, Start.Add(time.Hour)); ok || err != nil {
		t.Fatalf("revoking an unknown id = %v, %v", ok, err)
	}
	checkRevokeTwice(t, s, items, a)
}

// checkRevokeTwice revokes a, which MemberA made, by its creator and again by
// the owner, then checks the owner's RevokeAny on another member's link.
func checkRevokeTwice(t *testing.T, s sharelink.Store, items [3]sharelink.Item, a sharelink.Link) {
	ctx := context.Background()
	first := Start.Add(2 * time.Hour)
	if ok, err := s.Revoke(ctx, a.ID, MemberA, first); !ok || err != nil {
		t.Fatalf("the creator's revoke = %v, %v", ok, err)
	}
	if ok, err := s.RevokeAny(ctx, a.ID, first.Add(time.Hour)); !ok || err != nil {
		t.Fatalf("revoking again = %v, %v", ok, err)
	}
	if got, err := s.Lookup(ctx, a.Key); err != nil || !got.Revoked.Equal(first) {
		t.Fatalf("a second revoke must keep the first time %v, got %+v, %v", first, got.Revoked, err)
	}
	b := mustCreate(t, s, newLink(items[1], MemberB, Start, 7), wide)
	if ok, err := s.RevokeAny(ctx, b.ID, first); !ok || err != nil {
		t.Fatalf("the owner's RevokeAny = %v, %v", ok, err)
	}
	if ok, err := s.RevokeAny(ctx, b.ID+1000, first); ok || err != nil {
		t.Fatalf("RevokeAny of an unknown id = %v, %v", ok, err)
	}
}

func checkRevokeMember(t *testing.T, s sharelink.Store, items [3]sharelink.Item) {
	ctx := context.Background()
	for i := range 3 {
		mustCreate(t, s, newLink(items[i], MemberA, Start, 7), wide)
	}
	expired := mustCreate(t, s, newLink(items[0], MemberA, Start.AddDate(0, 0, -30), 1), wide)
	revoked := mustCreate(t, s, newLink(items[1], MemberA, Start, 7), wide)
	earlier := Start.Add(time.Minute)
	if ok, err := s.RevokeAny(ctx, revoked.ID, earlier); !ok || err != nil {
		t.Fatalf("RevokeAny = %v, %v", ok, err)
	}
	b := mustCreate(t, s, newLink(items[0], MemberB, Start, 7), wide)
	at := Start.Add(time.Hour)
	n, err := s.RevokeMember(ctx, MemberA, at)
	if err != nil || n != 3 {
		t.Fatalf("RevokeMember must revoke and count only the member's 3 working links, got %d, %v", n, err)
	}
	checkLeftAlone(t, s, revoked, earlier, expired)
	if left, err := s.List(ctx, sharelink.Filter{Member: MemberA, WorkingAt: at}); err != nil || len(left) != 0 {
		t.Fatalf("after RevokeMember the member still has %d working links, %v", len(left), err)
	}
	if got, err := s.Lookup(ctx, b.Key); err != nil || !got.Revoked.IsZero() {
		t.Fatalf("RevokeMember touched another member's link: %+v, %v", got, err)
	}
	if n, err := s.RevokeMember(ctx, MemberA, at.Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("a second RevokeMember = %d, %v", n, err)
	}
}

// checkLeftAlone checks that RevokeMember kept revoked's earlier time and
// left expired unrevoked.
func checkLeftAlone(t *testing.T, s sharelink.Store, revoked sharelink.Link, earlier time.Time, expired sharelink.Link) {
	t.Helper()
	ctx := context.Background()
	if got, err := s.Lookup(ctx, revoked.Key); err != nil || !got.Revoked.Equal(earlier) {
		t.Fatalf("RevokeMember must keep an earlier revocation at %v, got %+v, %v", earlier, got.Revoked, err)
	}
	if got, err := s.Lookup(ctx, expired.Key); err != nil || !got.Revoked.IsZero() {
		t.Fatalf("RevokeMember must leave an expired link alone, got %+v, %v", got.Revoked, err)
	}
}

// checkRevokeMemberAtomic races RevokeMember against creates by the same
// member. Each link made before the revoke must be revoked and counted, each
// made after it must stay working, so the count always equals the links
// revoked at that instant: none is counted yet left working.
func checkRevokeMemberAtomic(t *testing.T, s sharelink.Store, items [3]sharelink.Item) {
	ctx := context.Background()
	for round := range 20 {
		at := Start.Add(time.Duration(round+1) * time.Minute)
		for i := range 3 {
			mustCreate(t, s, newLink(items[i], MemberA, at.Add(-time.Second), 7), wide)
		}
		start := make(chan struct{})
		errs := make(chan error, 21)
		var n int
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			var err error
			if n, err = s.RevokeMember(ctx, MemberA, at); err != nil {
				errs <- err
			}
		})
		for i := range 20 {
			wg.Go(func() {
				<-start
				if _, err := s.Create(ctx, newLink(items[i%3], MemberA, at, 7), wide); err != nil {
					errs <- err
				}
			})
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: %v", round, err)
		}
		all, err := s.List(ctx, sharelink.Filter{Member: MemberA})
		if err != nil {
			t.Fatal(err)
		}
		revokedNow := 0
		for _, l := range all {
			if l.Revoked.Equal(at) {
				revokedNow++
			}
		}
		if revokedNow != n {
			t.Fatalf("round %d: RevokeMember reported %d but revoked %d links at %v", round, n, revokedNow, at)
		}
		if n < 3 {
			t.Fatalf("round %d: RevokeMember revoked %d links, fewer than the 3 made before it began", round, n)
		}
	}
}
