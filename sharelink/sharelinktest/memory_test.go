// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelinktest_test

import (
	"context"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/sharelink/sharelinktest"
)

func TestMemoryKeepsTheContract(t *testing.T) {
	sharelinktest.CheckStore(t, sharelinktest.StoreSetup{
		Open: func(*testing.T) sharelink.Store { return sharelinktest.NewMemory() },
	})
}

func TestCustomItems(t *testing.T) {
	sharelinktest.CheckStore(t, sharelinktest.StoreSetup{
		Open:    func(*testing.T) sharelink.Store { return sharelinktest.NewMemory() },
		Items:   [3]sharelink.Item{{Kind: "album", ID: "7"}, {Kind: "album", ID: "8"}, {Kind: "post", ID: "7"}},
		Include: []string{"download"},
	})
}

// broken wraps Memory and breaks one promise, to prove CheckStore notices.
type broken struct {
	*sharelinktest.Memory
	racyLimits, anyRevoke, hiddenRevoke, lateRevoke, sloppyRevokeMember bool
	// staleRevokeMember counts working links, then revokes in a second step,
	// so a link made in between is revoked but not counted.
	staleRevokeMember bool
	// greedyRevokeMember counts links already revoked as well as working
	// ones.
	greedyRevokeMember bool
}

func (b *broken) Create(ctx context.Context, l sharelink.Link, limits sharelink.Limits) (sharelink.Link, error) {
	if b.racyLimits {
		// Counts outside any transaction, so sequential creates are refused
		// correctly and concurrent ones slip past.
		working, err := b.List(ctx, sharelink.Filter{WorkingAt: l.Created})
		if err != nil {
			return sharelink.Link{}, err
		}
		perItem, perMember := 0, 0
		for _, w := range working {
			if w.Item == l.Item {
				perItem++
			}
			if w.Member == l.Member {
				perMember++
			}
		}
		if perItem >= limits.PerItem {
			return sharelink.Link{}, sharelink.ErrItemLimit
		}
		if perMember >= limits.PerMember {
			return sharelink.Link{}, sharelink.ErrMemberLimit
		}
		time.Sleep(time.Millisecond)
		limits = sharelink.Limits{PerItem: 1 << 30, PerMember: 1 << 30}
	}
	return b.Memory.Create(ctx, l, limits)
}

func (b *broken) Revoke(ctx context.Context, id, member int64, at time.Time) (bool, error) {
	if b.anyRevoke {
		return b.RevokeAny(ctx, id, at)
	}
	if b.hiddenRevoke {
		// Revokes anyone's link but reports it only for the creator.
		if _, err := b.RevokeAny(ctx, id, at); err != nil {
			return false, err
		}
		return b.Memory.Revoke(ctx, id, member, at)
	}
	if b.lateRevoke {
		// Overwrites an earlier revocation time.
		l, err := b.List(ctx, sharelink.Filter{Member: member})
		if err != nil {
			return false, err
		}
		for _, link := range l {
			if link.ID == id {
				return true, nil
			}
		}
		return false, nil
	}
	return b.Memory.Revoke(ctx, id, member, at)
}

func (b *broken) RevokeMember(ctx context.Context, member int64, at time.Time) (int, error) {
	switch {
	case b.sloppyRevokeMember:
		return b.Memory.RevokeMember(ctx, member+1, at)
	case b.staleRevokeMember:
		counted, err := b.List(ctx, sharelink.Filter{Member: member, WorkingAt: at})
		if err != nil {
			return 0, err
		}
		time.Sleep(time.Millisecond)
		if _, err := b.Memory.RevokeMember(ctx, member, at); err != nil {
			return 0, err
		}
		return len(counted), nil
	case b.greedyRevokeMember:
		links, err := b.List(ctx, sharelink.Filter{Member: member})
		if err != nil {
			return 0, err
		}
		n := 0
		for _, l := range links {
			if l.Expires.After(at) {
				n++
			}
		}
		if _, err := b.Memory.RevokeMember(ctx, member, at); err != nil {
			return 0, err
		}
		return n, nil
	}
	return b.Memory.RevokeMember(ctx, member, at)
}

// CheckStore runs against a deliberately broken store inside a fake testing
// harness: each flaw must make it fail.
func TestCheckStoreCatchesBrokenStores(t *testing.T) {
	for name, flaw := range map[string]func(*broken){
		"limits counted outside a transaction": func(b *broken) { b.racyLimits = true },
		"member revokes others":                func(b *broken) { b.anyRevoke = true },
		"member silently revokes":              func(b *broken) { b.hiddenRevoke = true },
		"revoke does nothing":                  func(b *broken) { b.lateRevoke = true },
		"revoke-all hits wrong user":           func(b *broken) { b.sloppyRevokeMember = true },
		"revoke-all counts in a second step":   func(b *broken) { b.staleRevokeMember = true },
		"revoke-all counts revoked links":      func(b *broken) { b.greedyRevokeMember = true },
	} {
		t.Run(name, func(t *testing.T) {
			if !fails(func(inner *testing.T) {
				sharelinktest.CheckStore(inner, sharelinktest.StoreSetup{Open: func(*testing.T) sharelink.Store {
					b := &broken{Memory: sharelinktest.NewMemory()}
					flaw(b)
					return b
				}})
			}) {
				t.Fatal("CheckStore passed a broken store")
			}
		})
	}
}

// fails runs check in a subtest-free harness and reports whether it failed.
func fails(check func(t *testing.T)) bool {
	result := testing.RunTests(func(string, string) (bool, error) { return true, nil },
		[]testing.InternalTest{{Name: "inner", F: check}})
	return !result
}
