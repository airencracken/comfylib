// SPDX-License-Identifier: AGPL-3.0-or-later

package jointest

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
)

// broken is Memory with one flaw switched on.
type broken struct {
	*Memory
	racyCap, sharedNames, removeMembers, approveExpired, approveAnyKey,
	approvePromotes, forgetRecord, expireMembers, expireEdge, signInPending, keepIdentity bool
}

func (b *broken) Create(ctx context.Context, a join.NewAccount, limit int) (join.Request, error) {
	switch {
	case b.racyCap:
		n, _ := b.Count(ctx, a.Requested.Add(-join.Lifetime))
		time.Sleep(time.Millisecond)
		if n >= limit {
			return join.Request{}, join.ErrPaused
		}
		return b.Memory.Create(ctx, a, 1<<30)
	case b.sharedNames:
		a.Username += "\x00" + strings.Repeat("x", int(time.Now().UnixNano()%1000))
		r, err := b.Memory.Create(ctx, a, limit)
		r.Username, _, _ = strings.Cut(r.Username, "\x00")
		return r, err
	}
	return b.Memory.Create(ctx, a, limit)
}

func (b *broken) Remove(ctx context.Context, key join.Key) (bool, error) {
	if b.removeMembers {
		b.mu.Lock()
		defer b.mu.Unlock()
		i := b.find(key.ID)
		if i < 0 {
			return false, nil
		}
		b.accounts = slices.Delete(b.accounts, i, i+1)
		return true, nil
	}
	if b.keepIdentity {
		b.mu.Lock()
		defer b.mu.Unlock()
		i := b.pending(key)
		if i < 0 {
			return false, nil
		}
		b.accounts[i].Request.State = join.Member
		b.accounts[i].Username = "\x00gone"
		b.accounts[i].PasswordHash = ""
		return true, nil
	}
	return b.Memory.Remove(ctx, key)
}

func (b *broken) Approve(ctx context.Context, key join.Key, approver int64, at, since time.Time) (bool, error) {
	switch {
	case b.approveExpired:
		since = time.Time{}
	case b.approveAnyKey:
		if r, err := b.Lookup(ctx, key.ID); err == nil {
			key.Nonce = r.Nonce
		}
	}
	if b.forgetRecord {
		approver, at = 0, time.Time{}
	}
	ok, err := b.Memory.Approve(ctx, key, approver, at, since)
	if ok && b.approvePromotes {
		b.mu.Lock()
		b.accounts[b.find(key.ID)].Privileged = true
		b.mu.Unlock()
	}
	return ok, err
}

func (b *broken) Expire(ctx context.Context, before time.Time) (int, error) {
	if b.expireEdge {
		before = before.Add(-time.Second)
	}
	n, err := b.Memory.Expire(ctx, before)
	if b.expireMembers && n > 0 {
		b.mu.Lock()
		b.accounts = slices.DeleteFunc(b.accounts, func(a Account) bool { return a.Username == Existing })
		b.mu.Unlock()
	}
	return n, err
}

// fails runs check in a harness of its own and reports whether it failed.
func fails(check func(t *testing.T)) bool {
	return !testing.RunTests(func(string, string) (bool, error) { return true, nil },
		[]testing.InternalTest{{Name: "inner", F: check}})
}

func brokenSetup(flaw func(*broken)) StoreSetup {
	return StoreSetup{
		Open: func(*testing.T) (join.Store, int64) {
			b := &broken{Memory: NewMemory()}
			flaw(b)
			return b, b.AddMember(Existing, ExistingPassword, false)
		},
		Hash: Hash,
		Authenticate: func(_ *testing.T, s join.Store, username, password string) (int64, error) {
			b := s.(*broken)
			id, err := b.Authenticate(context.Background(), username, password)
			if b.signInPending && errors.Is(err, join.ErrPending) {
				return id, nil
			}
			return id, err
		},
		Privileged: func(_ *testing.T, s join.Store, id int64) bool { return s.(*broken).Privileged(id) },
		IdentityOwner: func(_ *testing.T, s join.Store, identity join.Identity) (int64, bool) {
			return s.(*broken).IdentityOwner(identity)
		},
		Rounds: 5,
	}
}

// CheckStore runs against deliberately broken stores: each flaw must make it
// fail.
func TestCheckStoreCatchesBrokenStores(t *testing.T) {
	for name, flaw := range map[string]func(*broken){
		"cap counted outside the transaction": func(b *broken) { b.racyCap = true },
		"pending usernames not reserved":      func(b *broken) { b.sharedNames = true },
		"remove deletes members":              func(b *broken) { b.removeMembers = true },
		"approve ignores expiry":              func(b *broken) { b.approveExpired = true },
		"approve ignores the nonce":           func(b *broken) { b.approveAnyKey = true },
		"approve grants a role":               func(b *broken) { b.approvePromotes = true },
		"approve forgets who approved":        func(b *broken) { b.forgetRecord = true },
		"expire deletes members":              func(b *broken) { b.expireMembers = true },
		"expire keeps the boundary":           func(b *broken) { b.expireEdge = true },
		"pending accounts sign in":            func(b *broken) { b.signInPending = true },
		"remove keeps the identity":           func(b *broken) { b.keepIdentity = true },
	} {
		t.Run(name, func(t *testing.T) {
			if !fails(func(inner *testing.T) { CheckStore(inner, brokenSetup(flaw)) }) {
				t.Fatal("CheckStore passed a broken store")
			}
		})
	}
}
