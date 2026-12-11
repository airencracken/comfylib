// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/sharelink/sharelinktest"
)

func TestNewRefusesIncompleteConfig(t *testing.T) {
	store := sharelinktest.NewMemory()
	on := func(context.Context) (bool, error) { return true, nil }
	ok := func(context.Context, sharelink.Link) (bool, error) { return true, nil }
	for name, cfg := range map[string]sharelink.Config{
		"no scheme":    {Store: store, Enabled: on, Available: ok},
		"bad scheme":   {Scheme: "t_s", Store: store, Enabled: on, Available: ok},
		"no store":     {Scheme: "tds", Enabled: on, Available: ok},
		"no switch":    {Scheme: "tds", Store: store, Available: ok},
		"no available": {Scheme: "tds", Store: store, Enabled: on},
	} {
		if l, err := sharelink.New(cfg); err == nil || l != nil {
			t.Errorf("%s: New = %v, %v", name, l, err)
		}
	}
	l, err := sharelink.New(sharelink.Config{Scheme: "tds", Store: store, Enabled: on, Available: ok})
	if err != nil || l.Scheme() != "tds" {
		t.Fatal(l, err)
	}
	// Defaults: DefaultLimits and the real clock.
	for range 10 {
		if _, err := l.Create(t.Context(), sharelink.Request{Member: 1, Item: story, Lifetime: sharelink.DefaultLifetime()}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.Create(t.Context(), sharelink.Request{Member: 1, Item: story, Lifetime: sharelink.DefaultLifetime()}); !errors.Is(err, sharelink.ErrItemLimit) {
		t.Fatalf("the eleventh link on one item = %v, want ErrItemLimit", err)
	}
}

func TestCreateStoresOnlyTheDigest(t *testing.T) {
	f := newFixture(t)
	c, err := f.links.Create(t.Context(), sharelink.Request{Member: alice, Item: story, Lifetime: sharelink.Lifetimes()[2],
		Note: "  Worth a read\r\n\r\n\r\nespecially the end\t ", Include: []string{"h:2", "h:1"}})
	if err != nil {
		t.Fatal(err)
	}
	want := sharelink.Link{ID: c.Link.ID, Item: story, Member: alice, Note: "Worth a read\n\nespecially the end",
		Include: []string{"h:2", "h:1"}, Created: t0, Expires: t0.AddDate(0, 0, 30)}
	got := c.Link
	if got.ID <= 0 || got.Item != want.Item || got.Member != alice || got.Note != want.Note ||
		strings.Join(got.Include, ",") != "h:2,h:1" || !got.Created.Equal(t0) || !got.Expires.Equal(want.Expires) {
		t.Fatalf("Create = %+v", got)
	}
	key, err := f.links.Scheme().Parse(c.Token)
	if err != nil || key != got.Key {
		t.Fatalf("the token does not parse to the stored key: %+v %v", key, err)
	}
	all, _ := f.store.List(t.Context(), sharelink.Filter{})
	for _, l := range all {
		if l.Digest == c.Token || l.Prefix == c.Token || strings.Contains(l.Note, c.Token) {
			t.Fatal("the store holds the token")
		}
	}
	if l, err := f.links.Resolve(t.Context(), c.Token); err != nil || l.ID != got.ID {
		t.Fatalf("Resolve = %+v, %v", l, err)
	}
}

func TestCreateValidatesTheRequest(t *testing.T) {
	f := newFixture(t)
	ok := sharelink.Request{Member: alice, Item: story, Lifetime: sharelink.DefaultLifetime()}
	for name, tc := range map[string]struct {
		change func(r *sharelink.Request)
		want   error
	}{
		"no member":         {func(r *sharelink.Request) { r.Member = 0 }, sharelink.ErrConfig},
		"zero lifetime":     {func(r *sharelink.Request) { r.Lifetime = sharelink.Lifetime{} }, sharelink.ErrLifetime},
		"forged lifetime":   {func(r *sharelink.Request) { r.Lifetime = sharelink.Lifetime{Days: 3650, Label: "1 year"} }, sharelink.ErrLifetime},
		"relabelled":        {func(r *sharelink.Request) { r.Lifetime.Label = "forever" }, sharelink.ErrLifetime},
		"no item kind":      {func(r *sharelink.Request) { r.Item.Kind = "" }, sharelink.ErrItem},
		"no item id":        {func(r *sharelink.Request) { r.Item.ID = "" }, sharelink.ErrItem},
		"kind case":         {func(r *sharelink.Request) { r.Item.Kind = "Story" }, sharelink.ErrItem},
		"id with space":     {func(r *sharelink.Request) { r.Item.ID = "4 2" }, sharelink.ErrItem},
		"id unicode":        {func(r *sharelink.Request) { r.Item.ID = "4é2" }, sharelink.ErrItem},
		"id too long":       {func(r *sharelink.Request) { r.Item.ID = strings.Repeat("9", 129) }, sharelink.ErrItem},
		"kind too long":     {func(r *sharelink.Request) { r.Item.Kind = strings.Repeat("a", 33) }, sharelink.ErrItem},
		"note too long":     {func(r *sharelink.Request) { r.Note = strings.Repeat("é", sharelink.MaxNote+1) }, sharelink.ErrNote},
		"note invalid utf8": {func(r *sharelink.Request) { r.Note = "bad \xff" }, sharelink.ErrNote},
		"include repeat":    {func(r *sharelink.Request) { r.Include = []string{"a", "a"} }, sharelink.ErrInclude},
		"include empty":     {func(r *sharelink.Request) { r.Include = []string{""} }, sharelink.ErrInclude},
		"include html":      {func(r *sharelink.Request) { r.Include = []string{"<b>"} }, sharelink.ErrInclude},
		"include long":      {func(r *sharelink.Request) { r.Include = []string{strings.Repeat("a", 65)} }, sharelink.ErrInclude},
		"include many":      {func(r *sharelink.Request) { r.Include = manyIncludes(sharelink.MaxInclude + 1) }, sharelink.ErrInclude},
	} {
		req := ok
		tc.change(&req)
		if _, err := f.links.Create(t.Context(), req); !errors.Is(err, tc.want) {
			t.Errorf("%s: Create = %v, want %v", name, err, tc.want)
		}
	}
	edge := ok
	edge.Note = strings.Repeat("é", sharelink.MaxNote)
	edge.Include = manyIncludes(sharelink.MaxInclude)
	edge.Item = sharelink.Item{Kind: strings.Repeat("a", 32), ID: strings.Repeat("~", 128)}
	if _, err := f.links.Create(t.Context(), edge); err != nil {
		t.Fatalf("the largest valid request was refused: %v", err)
	}
	if links, _ := f.store.List(t.Context(), sharelink.Filter{}); len(links) != 1 {
		t.Fatalf("refused requests reached the store: %d links", len(links))
	}
}

func manyIncludes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "h" + strings.Repeat("x", i)
	}
	return out
}

func TestOwnerSwitch(t *testing.T) {
	f := newFixture(t)
	c := f.create(t, alice, story)
	f.set(func(f *fixture) { f.enabled = false })
	mustUnavailable(t, f, c.Token, "sharing off")
	if _, err := f.links.Create(t.Context(), sharelink.Request{Member: alice, Item: story, Lifetime: sharelink.DefaultLifetime()}); !errors.Is(err, sharelink.ErrDisabled) {
		t.Fatalf("Create while sharing is off = %v", err)
	}
	if on, err := f.links.Enabled(t.Context()); on || err != nil {
		t.Fatal(on, err)
	}
	// Management still works while sharing is off.
	if links, err := f.links.List(t.Context(), sharelink.Actor{Member: alice}, sharelink.Filter{}); err != nil || len(links) != 1 {
		t.Fatalf("List while off = %v, %v", links, err)
	}
	f.set(func(f *fixture) { f.enabled = true })
	if _, err := f.links.Resolve(t.Context(), c.Token); err != nil {
		t.Fatalf("a link must work again when sharing is turned back on: %v", err)
	}
	f.set(func(f *fixture) { f.fail = errors.New("database locked") })
	if _, err := f.links.Resolve(t.Context(), c.Token); err == nil || errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("a failure to read the switch must be a server error, got %v", err)
	}
	if _, err := f.links.Create(t.Context(), sharelink.Request{Member: alice, Item: story, Lifetime: sharelink.DefaultLifetime()}); err == nil || errors.Is(err, sharelink.ErrDisabled) {
		t.Fatalf("Create with an unreadable switch = %v", err)
	}
}

func TestResolveGivesOneAnswerForEveryFailure(t *testing.T) {
	f := newFixture(t)
	expired := f.create(t, alice, story)
	revoked := f.create(t, alice, story)
	gone := f.create(t, alice, other)
	suspended := f.create(t, bob, story)
	if err := f.links.Revoke(t.Context(), sharelink.Actor{Member: alice}, revoked.Link.ID); err != nil {
		t.Fatal(err)
	}
	f.set(func(f *fixture) {
		f.gone[other] = true
		f.suspended[bob] = true
		f.now = expired.Link.Expires
	})
	mustUnavailable(t, f, expired.Token, "expired")
	f.set(func(f *fixture) { f.now = t0.Add(time.Hour) })
	mustUnavailable(t, f, revoked.Token, "revoked")
	mustUnavailable(t, f, gone.Token, "item gone")
	mustUnavailable(t, f, suspended.Token, "creator suspended")
	mustUnavailable(t, f, f.links.Scheme().New().Full, "unknown")
	mustUnavailable(t, f, "", "empty")
	mustUnavailable(t, f, strings.Repeat("a", 1<<20), "oversized")
	mustUnavailable(t, f, "shr"+expired.Token[3:], "other scheme")
	f.set(func(f *fixture) { f.suspended[bob] = false })
	if _, err := f.links.Resolve(t.Context(), suspended.Token); err != nil {
		t.Fatalf("a link whose creator is reinstated works again: %v", err)
	}
}

// errStore fails every call, to check that storage errors are not reported
// as a missing link.
type errStore struct{ sharelink.Store }

var errDisk = errors.New("disk I/O error")

func (errStore) Lookup(context.Context, sharelink.Key) (sharelink.Link, error) {
	return sharelink.Link{}, errDisk
}

func TestResolveReportsStorageErrors(t *testing.T) {
	l, err := sharelink.New(sharelink.Config{Scheme: "tds", Store: errStore{sharelinktest.NewMemory()},
		Enabled:   func(context.Context) (bool, error) { return true, nil },
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Resolve(t.Context(), l.Scheme().New().Full); !errors.Is(err, errDisk) || errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("Resolve = %v", err)
	}
	if _, err := l.Resolve(t.Context(), "garbage"); !errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("a malformed token must be refused before the store: %v", err)
	}
	f := newFixture(t)
	c := f.create(t, alice, story)
	broken, err := sharelink.New(sharelink.Config{Scheme: "tds", Store: f.store,
		Enabled:   func(context.Context) (bool, error) { return true, nil },
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, errDisk },
		Now:       func() time.Time { return t0 }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := broken.Resolve(t.Context(), c.Token); !errors.Is(err, errDisk) {
		t.Fatalf("an Available failure = %v", err)
	}
}

// A store that finds rows by prefix alone, as Imvault's does, must not let a
// token with the right prefix and a wrong secret through.
type prefixStore struct{ *sharelinktest.Memory }

func (p prefixStore) Lookup(ctx context.Context, key sharelink.Key) (sharelink.Link, error) {
	all, err := p.List(ctx, sharelink.Filter{})
	if err != nil {
		return sharelink.Link{}, err
	}
	for _, l := range all {
		if l.Prefix == key.Prefix {
			return l, nil
		}
	}
	return sharelink.Link{}, sharelink.ErrNotFound
}

func TestResolveComparesDigests(t *testing.T) {
	store := prefixStore{sharelinktest.NewMemory()}
	l, err := sharelink.New(sharelink.Config{Scheme: "shr", Store: store,
		Enabled:   func(context.Context) (bool, error) { return true, nil },
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil }})
	if err != nil {
		t.Fatal(err)
	}
	c, err := l.Create(t.Context(), sharelink.Request{Member: 1, Item: story, Lifetime: sharelink.DefaultLifetime()})
	if err != nil {
		t.Fatal(err)
	}
	forged := c.Token[:len("shr_")+12+1] + strings.Repeat("0", 32)
	if _, err := l.Resolve(t.Context(), forged); !errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("a forged secret with a real prefix resolved: %v", err)
	}
	if _, err := l.Resolve(t.Context(), c.Token); err != nil {
		t.Fatal(err)
	}
}

func TestMembersManageOnlyTheirOwnLinks(t *testing.T) {
	f := newFixture(t)
	a := f.create(t, alice, story)
	b := f.create(t, bob, other)
	ctx := t.Context()
	mine, err := f.links.List(ctx, sharelink.Actor{Member: alice}, sharelink.Filter{Member: bob})
	if err != nil || len(mine) != 1 || mine[0].ID != a.Link.ID {
		t.Fatalf("a member asking for another member's links got %+v, %v", mine, err)
	}
	if none, err := f.links.List(ctx, sharelink.Actor{}, sharelink.Filter{}); !errors.Is(err, sharelink.ErrNotFound) || none != nil {
		t.Fatalf("an actor who is nobody listed %v, %v", none, err)
	}
	all, err := f.links.List(ctx, sharelink.Actor{Member: alice, Owner: true}, sharelink.Filter{})
	if err != nil || len(all) != 2 {
		t.Fatalf("the owner sees %d links, %v", len(all), err)
	}
	if err := f.links.Revoke(ctx, sharelink.Actor{Member: alice}, b.Link.ID); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("alice revoking bob's link = %v", err)
	}
	if _, err := f.links.Resolve(ctx, b.Token); err != nil {
		t.Fatalf("bob's link stopped after alice's attempt: %v", err)
	}
	for _, id := range []int64{0, -1, 9999} {
		if err := f.links.Revoke(ctx, sharelink.Actor{Member: alice, Owner: true}, id); !errors.Is(err, sharelink.ErrNotFound) {
			t.Fatalf("Revoke(%d) = %v", id, err)
		}
	}
	if err := f.links.Revoke(ctx, sharelink.Actor{}, a.Link.ID); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("nobody revoked a link: %v", err)
	}
	if err := f.links.Revoke(ctx, sharelink.Actor{Member: alice, Owner: true}, b.Link.ID); err != nil {
		t.Fatalf("the owner revoking bob's link = %v", err)
	}
	mustUnavailable(t, f, b.Token, "revoked by the owner")
	if err := f.links.Revoke(ctx, sharelink.Actor{Member: alice}, a.Link.ID); err != nil {
		t.Fatal(err)
	}
	mustUnavailable(t, f, a.Token, "revoked by its creator")
}

func TestRevokeMember(t *testing.T) {
	f := newFixture(t)
	a1, a2, b := f.create(t, alice, story), f.create(t, alice, other), f.create(t, bob, story)
	if n, err := f.links.RevokeMember(t.Context(), alice); n != 2 || err != nil {
		t.Fatalf("RevokeMember = %d, %v", n, err)
	}
	mustUnavailable(t, f, a1.Token, "suspended member")
	mustUnavailable(t, f, a2.Token, "suspended member")
	if _, err := f.links.Resolve(t.Context(), b.Token); err != nil {
		t.Fatal(err)
	}
	if n, err := f.links.RevokeMember(t.Context(), 0); n != 0 || err != nil {
		t.Fatalf("RevokeMember(0) = %d, %v", n, err)
	}
}

func TestLinkStatus(t *testing.T) {
	l := sharelink.Link{Expires: t0}
	for _, tc := range []struct {
		at   time.Time
		link sharelink.Link
		want sharelink.Status
	}{
		{t0.Add(-time.Nanosecond), l, sharelink.Working},
		{t0, l, sharelink.Expired},
		{t0.Add(time.Hour), l, sharelink.Expired},
		{t0.Add(-time.Hour), sharelink.Link{Expires: t0, Revoked: t0.Add(-2 * time.Hour)}, sharelink.Revoked},
	} {
		if got := tc.link.Status(tc.at); got != tc.want || tc.link.Active(tc.at) != (tc.want == sharelink.Working) {
			t.Errorf("Status(%v) = %s, want %s", tc.at, got, tc.want)
		}
	}
}

// Concurrent creates through Links never exceed a per-kind limit.
func TestConcurrentCreatesRespectPerKindLimits(t *testing.T) {
	store := sharelinktest.NewMemory()
	l, err := sharelink.New(sharelink.Config{Scheme: "tds", Store: store,
		Enabled:   func(context.Context) (bool, error) { return true, nil },
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil },
		Limits: func(item sharelink.Item) sharelink.Limits {
			if item.Kind == "album" {
				return sharelink.Limits{PerItem: 10, PerMember: 1000}
			}
			return sharelink.Limits{PerItem: 3, PerMember: 1000}
		}})
	if err != nil {
		t.Fatal(err)
	}
	album := sharelink.Item{Kind: "album", ID: "1"}
	var made [2]atomic.Int32
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			item := story
			if i%2 == 0 {
				item = album
			}
			if _, err := l.Create(context.Background(), sharelink.Request{Member: int64(1 + i%5), Item: item, Lifetime: sharelink.DefaultLifetime()}); err == nil {
				made[i%2].Add(1)
			} else if !errors.Is(err, sharelink.ErrItemLimit) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if made[0].Load() != 10 || made[1].Load() != 3 {
		t.Fatalf("made %d album and %d story links, want 10 and 3", made[0].Load(), made[1].Load())
	}
}

func TestRevokeOnItem(t *testing.T) {
	f := newFixture(t)
	a, b := f.create(t, alice, story), f.create(t, bob, other)
	if err := f.links.RevokeOnItem(t.Context(), story, b.Link.ID); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatalf("revoking another item's link through this item = %v", err)
	}
	for _, bad := range []struct {
		item sharelink.Item
		id   int64
	}{{story, 0}, {sharelink.Item{}, a.Link.ID}, {story, 999}} {
		if err := f.links.RevokeOnItem(t.Context(), bad.item, bad.id); !errors.Is(err, sharelink.ErrNotFound) {
			t.Fatalf("RevokeOnItem(%v, %d) = %v", bad.item, bad.id, err)
		}
	}
	if _, err := f.links.Resolve(t.Context(), b.Token); err != nil {
		t.Fatal(err)
	}
	if err := f.links.RevokeOnItem(t.Context(), story, a.Link.ID); err != nil {
		t.Fatal(err)
	}
	mustUnavailable(t, f, a.Token, "revoked through its item")
}

func TestManageHistory(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	me := sharelink.Actor{Member: alice}
	old := f.create(t, alice, story)
	var latest sharelink.Created
	for range 5 {
		latest = f.create(t, alice, story)
		if err := f.links.Revoke(ctx, me, latest.Link.ID); err != nil {
			t.Fatal(err)
		}
	}
	f.create(t, bob, story)
	f.create(t, alice, other)
	filter := sharelink.Filter{Member: bob, Item: story, Limit: 2}
	got, err := f.links.History(ctx, me, filter)
	if err != nil || len(got) != 2 || got[0].ID != latest.Link.ID || got[1].ID != old.Link.ID {
		t.Fatal("lost working link, wrong scope or history order", err)
	}
	filter.Limit = 1
	if got, err = f.links.History(ctx, me, filter); err != nil || len(got) != 1 || got[0].ID != old.Link.ID {
		t.Fatal("history hid the only working link")
	}
	if _, err = f.links.History(ctx, sharelink.Actor{}, filter); !errors.Is(err, sharelink.ErrNotFound) {
		t.Fatal(err)
	}
}
