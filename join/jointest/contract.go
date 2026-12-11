// SPDX-License-Identifier: AGPL-3.0-or-later

package jointest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
)

// The account every store check starts with, and the password requests use.
const (
	Existing         = "existing"
	ExistingPassword = "existing password 1"
	Password         = "requester password 1"
)

// Start is the clock the checks begin from.
var Start = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

// StoreSetup describes an app's Store to CheckStore.
type StoreSetup struct {
	// Open returns a store whose users table holds exactly one account, an
	// ordinary member named Existing with password ExistingPassword, and
	// that account's id. Required.
	Open func(t *testing.T) (join.Store, int64)
	// Hash is the app's password hash. Required.
	Hash func(password string) (string, error)
	// Authenticate is the app's real username and password check against
	// the same database. It must return a positive id and nil for an
	// ordinary member, join.ErrPending for a pending account whose password
	// is right, and another error otherwise. Required.
	Authenticate func(t *testing.T, s join.Store, username, password string) (int64, error)
	// Privileged reports whether an account is an owner or administrator.
	// Required.
	Privileged func(t *testing.T, s join.Store, id int64) bool
	// IdentityOwner, for a store that links provider identities, returns the
	// account an identity is linked to. Nil skips the identity checks.
	IdentityOwner func(t *testing.T, s join.Store, identity join.Identity) (int64, bool)
	// Rounds is how many times each race runs; zero means 20.
	Rounds int
}

func (s StoreSetup) rounds() int {
	if s.Rounds <= 0 {
		return 20
	}
	return s.Rounds
}

type checker struct {
	setup    StoreSetup
	store    join.Store
	t        *testing.T
	approver int64
}

// approvedAt is when the checks approve requests.
var approvedAt = Start.Add(time.Hour)

func (s StoreSetup) open(t *testing.T) (checker, int64) {
	t.Helper()
	store, existing := s.Open(t)
	return checker{setup: s, store: store, t: t, approver: existing}, existing
}

func (c checker) account(name string, at time.Time) join.NewAccount {
	hash, err := c.setup.Hash(Password)
	if err != nil {
		c.t.Fatal(err)
	}
	return join.NewAccount{Username: name, PasswordHash: hash, Message: "Hello, it's " + name, Via: "form", Requested: at, Nonce: join.NewNonce()}
}

func (c checker) create(name string, at time.Time) join.Request {
	c.t.Helper()
	r, err := c.store.Create(context.Background(), c.account(name, at), 1000)
	if err != nil {
		c.t.Fatalf("Create %s: %v", name, err)
	}
	return r
}

func (c checker) state(id int64) (join.Request, bool) {
	c.t.Helper()
	r, err := c.store.Lookup(context.Background(), id)
	if errors.Is(err, join.ErrNotFound) {
		return join.Request{}, false
	}
	if err != nil {
		c.t.Fatalf("Lookup %d: %v", id, err)
	}
	return r, true
}

// since is the cutoff that keeps requests made at or after Start live.
var since = Start.Add(-time.Second)

// CheckStore proves an app's Store keeps the promises join relies on:
// faithful round trips, usernames reserved by pending accounts and freed by
// declining, the cap and usernames enforced atomically under concurrent
// creates, approve, decline and expiry that act only on the pending account
// they name and never on an ordinary member, races between them with
// exactly one winner, and pending accounts that cannot sign in.
func CheckStore(t *testing.T, setup StoreSetup) {
	t.Helper()
	if setup.Open == nil || setup.Hash == nil || setup.Authenticate == nil || setup.Privileged == nil {
		t.Fatal("jointest: StoreSetup needs Open, Hash, Authenticate and Privileged")
	}
	t.Run("round trip", func(t *testing.T) { checkRoundTrip(setup.open(t)) })
	t.Run("usernames are reserved", func(t *testing.T) { checkUsernames(setup.open(t)) })
	t.Run("cap", func(t *testing.T) { checkCap(setup.open(t)) })
	t.Run("cap is atomic", func(t *testing.T) { checkCapAtomic(setup.open(t)) })
	t.Run("one username wins a race", func(t *testing.T) { checkUsernameRace(setup.open(t)) })
	t.Run("list and count", func(t *testing.T) { checkList(setup.open(t)) })
	t.Run("approve", func(t *testing.T) { checkApprove(setup.open(t)) })
	t.Run("remove", func(t *testing.T) { checkRemove(setup.open(t)) })
	t.Run("expire", func(t *testing.T) { checkExpire(setup.open(t)) })
	t.Run("a reused id needs its own nonce", func(t *testing.T) { checkReusedID(setup.open(t)) })
	t.Run("approve and remove race", func(t *testing.T) { checkApproveRemoveRace(setup.open(t)) })
	t.Run("approve and expire race", func(t *testing.T) { checkApproveExpireRace(setup.open(t)) })
	t.Run("pending accounts cannot sign in", func(t *testing.T) { checkSignIn(setup.open(t)) })
	if setup.IdentityOwner != nil {
		t.Run("provider requests", func(t *testing.T) { checkIdentity(setup.open(t)) })
	}
}

func checkRoundTrip(c checker, existing int64) {
	t := c.t
	account := c.account("joiner1", Start)
	account.Message = "Line one\n\nשלום 漢字 café"
	got, err := c.store.Create(context.Background(), account, 10)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := join.Request{ID: got.ID, Username: "joiner1", Message: account.Message, Via: "form", Requested: Start, Nonce: account.Nonce, State: join.Pending}
	if got.ID <= 0 || got.ID == existing || got != want {
		t.Fatalf("Create returned %+v, want %+v with a new positive ID", got, want)
	}
	if found, ok := c.state(got.ID); !ok || found != want {
		t.Fatalf("Lookup = %+v, want %+v", found, want)
	}
	member, ok := c.state(existing)
	if !ok || member.State != join.Member || member.Username != Existing || member.Message != "" || member.Nonce != "" || member.JoinedByRequest() || member.Approver != 0 {
		t.Fatalf("Lookup of the ordinary member = %+v, want State member and its username", member)
	}
	if _, ok := c.state(got.ID + 1000); ok {
		t.Fatal("Lookup of an unknown id must give ErrNotFound")
	}
}

func checkUsernames(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	if _, err := c.store.Create(ctx, c.account(Existing, Start), 10); !errors.Is(err, join.ErrTaken) {
		t.Fatalf("a member's username must give ErrTaken, got %v", err)
	}
	first := c.create("joiner1", Start)
	if _, err := c.store.Create(ctx, c.account("joiner1", Start.Add(time.Second)), 10); !errors.Is(err, join.ErrTaken) {
		t.Fatalf("a pending account's username must give ErrTaken, got %v", err)
	}
	if ok, err := c.store.Remove(ctx, first.Key()); err != nil || !ok {
		t.Fatalf("Remove = %v, %v", ok, err)
	}
	if _, err := c.store.Create(ctx, c.account("joiner1", Start.Add(2*time.Second)), 10); err != nil {
		t.Fatalf("declining must free the username, got %v", err)
	}
}

func checkCap(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	for i := range 3 {
		if _, err := c.store.Create(ctx, c.account(fmt.Sprintf("joiner%d", i), Start), 3); err != nil {
			t.Fatalf("Create %d under the cap: %v", i, err)
		}
	}
	if _, err := c.store.Create(ctx, c.account("joiner9", Start), 3); !errors.Is(err, join.ErrPaused) {
		t.Fatalf("a create at the cap must give ErrPaused, got %v", err)
	}
	if _, ok := c.lookupName("joiner9"); ok {
		t.Fatal("a refused create left an account behind")
	}
	// At Start+Lifetime the first three have expired, so they no longer count.
	if _, err := c.store.Create(ctx, c.account("joiner9", Start.Add(join.Lifetime)), 3); err != nil {
		t.Fatalf("expired requests must not count toward the cap, got %v", err)
	}
	if _, err := c.store.Create(ctx, c.account("joiner8", Start.Add(join.Lifetime-time.Second)), 3); !errors.Is(err, join.ErrPaused) {
		t.Fatalf("requests one second from expiry still count toward the cap, got %v", err)
	}
}

// lookupName reports whether an account with the name exists, through the
// app's own sign-in, which answers ErrPending or success for an existing
// account with the right password.
func (c checker) lookupName(name string) (int64, bool) {
	id, err := c.setup.Authenticate(c.t, c.store, name, Password)
	return id, err == nil || errors.Is(err, join.ErrPending)
}

func checkCapAtomic(c checker, _ int64) {
	t := c.t
	const limit, tries = 10, 40
	var wins, paused atomic.Int32
	var wg sync.WaitGroup
	for i := range tries {
		wg.Go(func() {
			_, err := c.store.Create(context.Background(), c.account(fmt.Sprintf("racer%d", i), Start), limit)
			switch {
			case err == nil:
				wins.Add(1)
			case errors.Is(err, join.ErrPaused):
				paused.Add(1)
			default:
				t.Errorf("Create: %v", err)
			}
		})
	}
	wg.Wait()
	if wins.Load() != limit || paused.Load() != tries-limit {
		t.Fatalf("%d concurrent creates under a cap of %d: %d made, %d paused", tries, limit, wins.Load(), paused.Load())
	}
	if n, err := c.store.Count(context.Background(), since); err != nil || n != limit {
		t.Fatalf("Count = %d, %v; want %d", n, err, limit)
	}
}

func checkUsernameRace(c checker, _ int64) {
	t := c.t
	const tries = 20
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range tries {
		wg.Go(func() {
			_, err := c.store.Create(context.Background(), c.account("samename", Start), 1000)
			switch {
			case err == nil:
				wins.Add(1)
			case !errors.Is(err, join.ErrTaken):
				t.Errorf("Create: %v", err)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d concurrent creates of one username made %d accounts", tries, wins.Load())
	}
}

func checkList(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	late := c.create("joiner1", Start.Add(time.Minute))
	early := c.create("joiner2", Start)
	tie := c.create("joiner3", Start)
	got, err := c.store.List(ctx, since)
	if err != nil || len(got) != 3 || got[0].ID != early.ID || got[1].ID != tie.ID || got[2].ID != late.ID {
		t.Fatalf("List = %+v, %v; want oldest first, ties by id, without the ordinary member", got, err)
	}
	if got, err := c.store.List(ctx, Start); err != nil || len(got) != 1 || got[0].ID != late.ID {
		t.Fatalf("List(since = Start) = %+v, %v; want only requests after since", got, err)
	}
	if n, err := c.store.Count(ctx, Start); err != nil || n != 1 {
		t.Fatalf("Count(since = Start) = %d, %v; want 1", n, err)
	}
	if ok, err := c.store.Approve(ctx, early.Key(), c.approver, approvedAt, since); err != nil || !ok {
		t.Fatalf("Approve = %v, %v", ok, err)
	}
	if n, err := c.store.Count(ctx, since); err != nil || n != 2 {
		t.Fatalf("Count after an approval = %d, %v; want 2", n, err)
	}
}

func checkApprove(c checker, existing int64) {
	t := c.t
	ctx := context.Background()
	r := c.create("joiner1", Start)
	refuse := func(name string, key join.Key, since time.Time) {
		t.Helper()
		if ok, err := c.store.Approve(ctx, key, c.approver, approvedAt, since); err != nil || ok {
			t.Fatalf("Approve %s = %v, %v; want false", name, ok, err)
		}
	}
	refuse("with another nonce", join.Key{ID: r.ID, Nonce: join.NewNonce()}, since)
	refuse("with no nonce", join.Key{ID: r.ID}, since)
	refuse("of an unknown id", join.Key{ID: r.ID + 1000, Nonce: r.Nonce}, since)
	refuse("of the ordinary member", join.Key{ID: existing, Nonce: r.Nonce}, since)
	refuse("of the ordinary member with no nonce", join.Key{ID: existing}, since)
	refuse("of an expired request", r.Key(), Start)
	if got, _ := c.state(r.ID); got.State != join.Pending {
		t.Fatalf("a refused approval changed the request: %+v", got)
	}
	if ok, err := c.store.Approve(ctx, r.Key(), c.approver, approvedAt, since); err != nil || !ok {
		t.Fatalf("Approve = %v, %v; want true", ok, err)
	}
	c.checkApproved(r, refuse)
}

// checkApproved checks an account just approved: an ordinary member that
// stays one whatever else is asked of the store.
func (c checker) checkApproved(r join.Request, refuse func(string, join.Key, time.Time)) {
	t := c.t
	ctx := context.Background()
	got, ok := c.state(r.ID)
	want := join.Request{ID: r.ID, Username: r.Username, Message: r.Message, Via: r.Via, Requested: r.Requested,
		State: join.Member, Approved: approvedAt, Approver: c.approver}
	if !ok || got != want || !got.JoinedByRequest() {
		t.Fatalf("after Approve, Lookup = %+v; want %+v: an ordinary member that keeps its message, request time and via, records who approved it and when, and has no nonce", got, want)
	}
	if c.setup.Privileged(t, c.store, r.ID) {
		t.Fatal("an approved account must never be an owner or administrator")
	}
	refuse("a second time", r.Key(), since)
	if ok, err := c.store.Remove(ctx, r.Key()); err != nil || ok {
		t.Fatalf("Remove of an approved member = %v, %v; it must never delete a member", ok, err)
	}
	if n, err := c.store.Expire(ctx, Start.Add(join.Lifetime*10)); err != nil || n != 0 {
		t.Fatalf("Expire after approval = %d, %v; it must never delete a member", n, err)
	}
	if id, err := c.setup.Authenticate(t, c.store, "joiner1", Password); err != nil || id != r.ID {
		t.Fatalf("an approved member must sign in: %d, %v", id, err)
	}
}

func checkRemove(c checker, existing int64) {
	t := c.t
	ctx := context.Background()
	r := c.create("joiner1", Start)
	for name, key := range map[string]join.Key{
		"with another nonce":                   {ID: r.ID, Nonce: join.NewNonce()},
		"with no nonce":                        {ID: r.ID},
		"of the ordinary member":               {ID: existing, Nonce: r.Nonce},
		"of the ordinary member with no nonce": {ID: existing},
		"of an unknown id":                     {ID: r.ID + 1000, Nonce: r.Nonce},
	} {
		if ok, err := c.store.Remove(ctx, key); err != nil || ok {
			t.Fatalf("Remove %s = %v, %v; want false", name, ok, err)
		}
	}
	if m, ok := c.state(existing); !ok || m.State != join.Member {
		t.Fatal("Remove deleted the ordinary member")
	}
	if ok, err := c.store.Remove(ctx, r.Key()); err != nil || !ok {
		t.Fatalf("Remove = %v, %v; want true", ok, err)
	}
	if _, ok := c.state(r.ID); ok {
		t.Fatal("a removed request is still there")
	}
	if ok, err := c.store.Remove(ctx, r.Key()); err != nil || ok {
		t.Fatalf("a replayed Remove = %v, %v; want false", ok, err)
	}
	if ok, err := c.store.Approve(ctx, r.Key(), c.approver, approvedAt, since); err != nil || ok {
		t.Fatalf("Approve after Remove = %v, %v; want false", ok, err)
	}
}

func checkExpire(c checker, existing int64) {
	t := c.t
	ctx := context.Background()
	old := c.create("joiner1", Start)
	edge := c.create("joiner2", Start.Add(time.Hour))
	fresh := c.create("joiner3", Start.Add(time.Hour+time.Second))
	n, err := c.store.Expire(ctx, Start.Add(time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("Expire = %d, %v; want the 2 requests not after the cutoff", n, err)
	}
	for _, gone := range []int64{old.ID, edge.ID} {
		if _, ok := c.state(gone); ok {
			t.Fatalf("Expire kept request %d", gone)
		}
	}
	if r, ok := c.state(fresh.ID); !ok || r.State != join.Pending {
		t.Fatal("Expire deleted a request after the cutoff")
	}
	if _, ok := c.state(existing); !ok {
		t.Fatal("Expire deleted the ordinary member")
	}
}

func checkApproveRemoveRace(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	for round := range c.setup.rounds() {
		r := c.create(fmt.Sprintf("racer%d", round), Start)
		var approved, removed bool
		var wg sync.WaitGroup
		wg.Go(func() {
			var err error
			if approved, err = c.store.Approve(ctx, r.Key(), c.approver, approvedAt, since); err != nil {
				t.Errorf("Approve: %v", err)
			}
		})
		wg.Go(func() {
			var err error
			if removed, err = c.store.Remove(ctx, r.Key()); err != nil {
				t.Errorf("Remove: %v", err)
			}
		})
		wg.Wait()
		got, exists := c.state(r.ID)
		switch {
		case approved == removed:
			t.Fatalf("round %d: Approve %v and Remove %v; exactly one must win", round, approved, removed)
		case approved && (!exists || got.State != join.Member):
			t.Fatalf("round %d: Approve won but the account is %+v (exists %v)", round, got, exists)
		case removed && exists:
			t.Fatalf("round %d: Remove won but the account is still %+v", round, got)
		}
	}
}

func checkApproveExpireRace(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	for round := range c.setup.rounds() {
		r := c.create(fmt.Sprintf("racer%d", round), Start)
		var approved bool
		var expired int
		var wg sync.WaitGroup
		wg.Go(func() {
			var err error
			if approved, err = c.store.Approve(ctx, r.Key(), c.approver, approvedAt, since); err != nil {
				t.Errorf("Approve: %v", err)
			}
		})
		wg.Go(func() {
			var err error
			if expired, err = c.store.Expire(ctx, Start); err != nil {
				t.Errorf("Expire: %v", err)
			}
		})
		wg.Wait()
		got, exists := c.state(r.ID)
		switch {
		case approved == (expired == 1) || expired > 1:
			t.Fatalf("round %d: Approve %v and Expire deleted %d; exactly one must win", round, approved, expired)
		case approved && (!exists || got.State != join.Member):
			t.Fatalf("round %d: Approve won but the account is %+v (exists %v)", round, got, exists)
		case !approved && exists:
			t.Fatalf("round %d: Expire won but the account is still %+v", round, got)
		}
	}
}

func checkSignIn(c checker, existing int64) {
	t := c.t
	r := c.create("joiner1", Start)
	if id, err := c.setup.Authenticate(t, c.store, "joiner1", Password); !errors.Is(err, join.ErrPending) || id != r.ID {
		t.Fatalf("a pending account with the right password must give its id and join.ErrPending, got %d, %v", id, err)
	}
	if _, err := c.setup.Authenticate(t, c.store, "joiner1", "wrong password 1"); err == nil || errors.Is(err, join.ErrPending) {
		t.Fatalf("a pending account with the wrong password must be refused without revealing it is pending, got %v", err)
	}
	if id, err := c.setup.Authenticate(t, c.store, Existing, ExistingPassword); err != nil || id != existing {
		t.Fatalf("the ordinary member must sign in: %d, %v", id, err)
	}
}

func checkIdentity(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	identity := join.Identity{Issuer: "https://id.example", Subject: "subject-1"}
	account := join.NewAccount{Username: "joiner1", Via: "provider", Requested: Start, Identity: identity}
	r, err := c.store.Create(ctx, account, 10)
	if err != nil {
		t.Fatalf("Create with an identity: %v", err)
	}
	if id, ok := c.setup.IdentityOwner(t, c.store, identity); !ok || id != r.ID {
		t.Fatalf("the identity must be linked to the new account in the same transaction, got %d, %v", id, ok)
	}
	for _, pw := range []string{"", Password} {
		if _, err := c.setup.Authenticate(t, c.store, "joiner1", pw); err == nil || errors.Is(err, join.ErrPending) {
			t.Fatalf("an account made through a provider must not sign in with password %q, got %v", pw, err)
		}
	}
	if ok, err := c.store.Remove(ctx, r.Key()); err != nil || !ok {
		t.Fatalf("Remove = %v, %v", ok, err)
	}
	if _, ok := c.setup.IdentityOwner(t, c.store, identity); ok {
		t.Fatal("declining must remove the identity link with the account")
	}
}

// checkReusedID declines the newest request and makes another in the same
// second. A store whose ids repeat, as SQLite's do, may give it the same id;
// either way the first request's key must not act on the second.
func checkReusedID(c checker, _ int64) {
	t := c.t
	ctx := context.Background()
	first := c.create("joiner1", Start)
	if ok, err := c.store.Remove(ctx, first.Key()); err != nil || !ok {
		t.Fatalf("Remove = %v, %v", ok, err)
	}
	second := c.create("joiner2", Start)
	if second.Nonce == first.Nonce {
		t.Fatal("two requests share a nonce")
	}
	stale := join.Key{ID: second.ID, Nonce: first.Nonce}
	if ok, err := c.store.Approve(ctx, stale, c.approver, approvedAt, since); err != nil || ok {
		t.Fatalf("Approve with the declined request's nonce = %v, %v; want false", ok, err)
	}
	if ok, err := c.store.Remove(ctx, stale); err != nil || ok {
		t.Fatalf("Remove with the declined request's nonce = %v, %v; want false", ok, err)
	}
	if got, ok := c.state(second.ID); !ok || got.State != join.Pending || got.Nonce != second.Nonce {
		t.Fatalf("a stale key changed the later request: %+v", got)
	}
}
