// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sharelinktest holds an in-memory sharelink.Store and the checks an
// app runs against its own Store and public share link route.
package sharelinktest

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/airencracken/comfylib/sharelink"
)

// Memory is a sharelink.Store in memory, for tests and as a reference for
// the contract. It is safe for concurrent use.
type Memory struct {
	mu     sync.Mutex
	links  []sharelink.Link
	nextID int64
}

// NewMemory returns an empty Memory.
func NewMemory() *Memory { return &Memory{} }

func clone(l sharelink.Link) sharelink.Link {
	l.Include = slices.Clone(l.Include)
	return l
}

func working(l sharelink.Link, at time.Time) bool { return l.Revoked.IsZero() && l.Expires.After(at) }

// Create implements sharelink.Store.
func (m *Memory) Create(_ context.Context, link sharelink.Link, limits sharelink.Limits) (sharelink.Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	perItem, perMember := 0, 0
	for _, l := range m.links {
		if !working(l, link.Created) {
			continue
		}
		if l.Item == link.Item {
			perItem++
		}
		if l.Member == link.Member {
			perMember++
		}
	}
	if perItem >= limits.PerItem {
		return sharelink.Link{}, sharelink.ErrItemLimit
	}
	if perMember >= limits.PerMember {
		return sharelink.Link{}, sharelink.ErrMemberLimit
	}
	m.nextID++
	link.ID = m.nextID
	link.Revoked = time.Time{}
	m.links = append(m.links, clone(link))
	return clone(link), nil
}

// Lookup implements sharelink.Store.
func (m *Memory) Lookup(_ context.Context, key sharelink.Key) (sharelink.Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.links {
		if l.Digest == key.Digest {
			return clone(l), nil
		}
	}
	return sharelink.Link{}, sharelink.ErrNotFound
}

// List implements sharelink.Store.
func (m *Memory) List(_ context.Context, f sharelink.Filter) ([]sharelink.Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sharelink.Link
	for i := len(m.links) - 1; i >= 0; i-- {
		l := m.links[i]
		if (f.Member > 0 && l.Member != f.Member) || (f.Item.Kind != "" && l.Item != f.Item) ||
			(!f.WorkingAt.IsZero() && !working(l, f.WorkingAt)) {
			continue
		}
		out = append(out, clone(l))
	}
	slices.SortStableFunc(out, func(a, b sharelink.Link) int {
		if c := b.Created.Compare(a.Created); c != 0 {
			return c
		}
		return cmp.Compare(b.ID, a.ID)
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (m *Memory) revoke(id int64, member int64, at time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.links {
		l := &m.links[i]
		if l.ID != id || (member > 0 && l.Member != member) {
			continue
		}
		if l.Revoked.IsZero() {
			l.Revoked = at.UTC()
		}
		return true
	}
	return false
}

// Revoke implements sharelink.Store.
func (m *Memory) Revoke(_ context.Context, id, member int64, at time.Time) (bool, error) {
	if member <= 0 {
		return false, nil
	}
	return m.revoke(id, member, at), nil
}

// RevokeAny implements sharelink.Store.
func (m *Memory) RevokeAny(_ context.Context, id int64, at time.Time) (bool, error) {
	return m.revoke(id, 0, at), nil
}

// RevokeMember implements sharelink.Store.
func (m *Memory) RevokeMember(_ context.Context, member int64, at time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for i := range m.links {
		l := &m.links[i]
		if l.Member == member && working(*l, at) {
			l.Revoked = at.UTC()
			n++
		}
	}
	return n, nil
}
