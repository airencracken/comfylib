// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/sharelink/sharelinktest"
)

var (
	t0    = time.Date(2026, 12, 10, 9, 30, 15, 0, time.UTC)
	story = sharelink.Item{Kind: "story", ID: "42"}
	other = sharelink.Item{Kind: "story", ID: "43"}
)

const (
	alice int64 = 1
	bob   int64 = 2
)

// fixture is an app around a Memory store with a clock, the owner's switch,
// a set of gone items and suspended members.
type fixture struct {
	mu        sync.Mutex
	now       time.Time
	enabled   bool
	gone      map[sharelink.Item]bool
	suspended map[int64]bool
	fail      error
	store     *sharelinktest.Memory
	links     *sharelink.Links
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{now: t0, enabled: true, gone: map[sharelink.Item]bool{}, suspended: map[int64]bool{}, store: sharelinktest.NewMemory()}
	links, err := sharelink.New(sharelink.Config{
		Scheme: "tds",
		Store:  f.store,
		Enabled: func(context.Context) (bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.enabled, f.fail
		},
		Available: func(_ context.Context, l sharelink.Link) (bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return !f.gone[l.Item] && !f.suspended[l.Member], nil
		},
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.links = links
	return f
}

func (f *fixture) set(change func(f *fixture)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fixture) create(t *testing.T, member int64, item sharelink.Item) sharelink.Created {
	t.Helper()
	c, err := f.links.Create(t.Context(), sharelink.Request{Member: member, Item: item, Lifetime: sharelink.DefaultLifetime(), Note: "Worth a read"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func mustUnavailable(t *testing.T, f *fixture, token, why string) {
	t.Helper()
	if l, err := f.links.Resolve(t.Context(), token); !errors.Is(err, sharelink.ErrUnavailable) {
		t.Fatalf("%s: Resolve = %+v, %v; want ErrUnavailable", why, l, err)
	}
}
