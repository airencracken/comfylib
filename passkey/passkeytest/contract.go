// SPDX-License-Identifier: AGPL-3.0-or-later

package passkeytest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/passkey"
)

// Members are the member IDs the contract checks use. An app whose
// passkeys table references its users table must create these first.
const (
	MemberA int64 = 1
	MemberB int64 = 2
)

func credential(id byte, handle byte) passkey.Credential {
	return passkey.Credential{ID: []byte{id, id, id}, PublicKey: []byte{0xa1, 1, 2}, UserHandle: bytes.Repeat([]byte{handle}, 32),
		Name: fmt.Sprintf("Key %d", id), Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

// CheckStore proves an app's Store keeps the promises the passkey package
// relies on: unique credential IDs across members, faithful round trips, a
// compare-and-set counter and a last-passkey guard that holds under races.
// open must return an empty store each time it is called.
func CheckStore(t *testing.T, open func(t *testing.T) passkey.Store) {
	t.Helper()
	ctx := context.Background()
	t.Run("round trip and uniqueness", func(t *testing.T) {
		s := open(t)
		want := credential(1, 9)
		mustAdd(t, s, MemberA, want)
		mustAdd(t, s, MemberA, credential(2, 9))
		if err := s.Add(ctx, MemberB, credential(1, 8)); !errors.Is(err, passkey.ErrDuplicate) {
			t.Fatalf("a credential ID saved for another member must be refused with ErrDuplicate, got %v", err)
		}
		member, got, err := s.Find(ctx, want.ID)
		if err != nil || member != MemberA || !same(got, want) {
			t.Fatalf("Find = %d %+v %v", member, got, err)
		}
		if _, _, err := s.Find(ctx, []byte{7}); !errors.Is(err, passkey.ErrNotFound) {
			t.Fatalf("unknown ID must give ErrNotFound, got %v", err)
		}
		list, err := s.Credentials(ctx, MemberA)
		if err != nil || len(list) != 2 || !bytes.Equal(list[0].ID, want.ID) {
			t.Fatalf("Credentials = %+v %v", list, err)
		}
		if list, err := s.Credentials(ctx, MemberB); err != nil || len(list) != 0 {
			t.Fatalf("other member sees %+v %v", list, err)
		}
	})
	t.Run("counter compare and set", func(t *testing.T) { checkCounter(t, open(t)) })
	t.Run("removal guard", func(t *testing.T) { checkRemoval(t, open(t)) })
}

func same(a, b passkey.Credential) bool {
	return bytes.Equal(a.ID, b.ID) && bytes.Equal(a.PublicKey, b.PublicKey) && bytes.Equal(a.UserHandle, b.UserHandle) &&
		a.SignCount == b.SignCount && a.Name == b.Name && a.Created.Equal(b.Created) && a.LastUsed.Equal(b.LastUsed)
}

func mustAdd(t *testing.T, s passkey.Store, member int64, c passkey.Credential) {
	t.Helper()
	if err := s.Add(context.Background(), member, c); err != nil {
		t.Fatal(err)
	}
}

func checkCounter(t *testing.T, s passkey.Store) {
	ctx := context.Background()
	c := credential(3, 9)
	mustAdd(t, s, MemberA, c)
	at := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	if ok, err := s.RecordUse(ctx, c.ID, 5, 6, at); err != nil || ok {
		t.Fatalf("a stale previous counter must not update: %v %v", ok, err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ok, err := s.RecordUse(ctx, c.ID, 0, 1, at)
			if err != nil {
				t.Error(err)
			}
			if ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d racing sign-ins advanced the same counter; exactly one may", wins.Load())
	}
	_, got, err := s.Find(ctx, c.ID)
	if err != nil || got.SignCount != 1 || !got.LastUsed.Equal(at) {
		t.Fatalf("after use: %+v %v", got, err)
	}
}

func checkRemoval(t *testing.T, s passkey.Store) {
	ctx := context.Background()
	first, second := credential(4, 9), credential(5, 9)
	mustAdd(t, s, MemberA, first)
	mustAdd(t, s, MemberA, second)
	mustAdd(t, s, MemberB, credential(6, 8))
	if ok, err := s.Remove(ctx, MemberB, first.ID, false); err != nil || ok {
		t.Fatalf("a member removed another member's passkey: %v %v", ok, err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for _, c := range []passkey.Credential{first, second} {
		for range 4 {
			wg.Go(func() {
				ok, err := s.Remove(ctx, MemberA, c.ID, true)
				if err != nil {
					t.Error(err)
				}
				if ok {
					wins.Add(1)
				}
			})
		}
	}
	wg.Wait()
	left, err := s.Credentials(ctx, MemberA)
	if err != nil || wins.Load() != 1 || len(left) != 1 {
		t.Fatalf("racing removals with keepLast left %d passkeys after %d removals (%v); exactly one must remain", len(left), wins.Load(), err)
	}
	if ok, err := s.Remove(ctx, MemberA, left[0].ID, false); err != nil || !ok {
		t.Fatalf("without keepLast the last passkey must be removable: %v %v", ok, err)
	}
}

// CheckRecovery proves an app's RecoveryCodes store replaces codes as one
// set and lets each code work exactly once, even when requests race.
func CheckRecovery(t *testing.T, open func(t *testing.T) passkey.RecoveryCodes) {
	t.Helper()
	ctx := context.Background()
	s := open(t)
	digest := func(i int) string { return fmt.Sprintf("%064x", i) }
	if err := s.ReplaceRecoveryCodes(ctx, MemberA, []string{digest(1), digest(2)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceRecoveryCodes(ctx, MemberA, []string{digest(3), digest(4), digest(5)}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceRecoveryCodes(ctx, MemberB, []string{digest(3)}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.UseRecoveryCode(ctx, MemberA, digest(1)); err != nil || ok {
		t.Fatalf("a replaced code still works: %v %v", ok, err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ok, err := s.UseRecoveryCode(ctx, MemberA, digest(3))
			if err != nil {
				t.Error(err)
			}
			if ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("one recovery code worked %d times", wins.Load())
	}
	if n, err := s.RecoveryCodesLeft(ctx, MemberA); err != nil || n != 2 {
		t.Fatalf("codes left = %d %v", n, err)
	}
	if n, err := s.RecoveryCodesLeft(ctx, MemberB); err != nil || n != 1 {
		t.Fatalf("another member's codes changed: %d %v", n, err)
	}
}
