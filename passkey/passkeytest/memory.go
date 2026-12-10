// SPDX-License-Identifier: AGPL-3.0-or-later

package passkeytest

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/airencracken/comfylib/passkey"
)

// Memory is an in-memory passkey.Store and passkey.RecoveryCodes for tests.
// It shows the guarantees an app's SQL store must give.
type Memory struct {
	mu          sync.Mutex
	credentials []saved
	codes       map[int64][]string
}

type saved struct {
	member int64
	c      passkey.Credential
}

// NewMemory returns an empty store.
func NewMemory() *Memory {
	return &Memory{codes: map[int64][]string{}}
}

func clone(c passkey.Credential) passkey.Credential {
	c.ID = bytes.Clone(c.ID)
	c.PublicKey = bytes.Clone(c.PublicKey)
	c.UserHandle = bytes.Clone(c.UserHandle)
	return c
}

// Credentials implements passkey.Store.
func (m *Memory) Credentials(_ context.Context, member int64) ([]passkey.Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []passkey.Credential
	for _, s := range m.credentials {
		if s.member == member {
			out = append(out, clone(s.c))
		}
	}
	return out, nil
}

// Find implements passkey.Store.
func (m *Memory) Find(_ context.Context, id []byte) (int64, passkey.Credential, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.credentials {
		if bytes.Equal(s.c.ID, id) {
			return s.member, clone(s.c), nil
		}
	}
	return 0, passkey.Credential{}, passkey.ErrNotFound
}

// Add implements passkey.Store.
func (m *Memory) Add(_ context.Context, member int64, c passkey.Credential) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.credentials {
		if bytes.Equal(s.c.ID, c.ID) {
			return passkey.ErrDuplicate
		}
	}
	m.credentials = append(m.credentials, saved{member: member, c: clone(c)})
	return nil
}

// RecordUse implements passkey.Store.
func (m *Memory) RecordUse(_ context.Context, id []byte, previous, next uint32, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.credentials {
		c := &m.credentials[i].c
		if bytes.Equal(c.ID, id) && c.SignCount == previous {
			c.SignCount, c.LastUsed = next, at
			return true, nil
		}
	}
	return false, nil
}

// Remove implements passkey.Store.
func (m *Memory) Remove(_ context.Context, member int64, id []byte, keepLast bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, s := range m.credentials {
		if s.member == member {
			count++
		}
	}
	if keepLast && count <= 1 {
		return false, nil
	}
	for i, s := range m.credentials {
		if s.member == member && bytes.Equal(s.c.ID, id) {
			m.credentials = slices.Delete(m.credentials, i, i+1)
			return true, nil
		}
	}
	return false, nil
}

// ReplaceRecoveryCodes implements passkey.RecoveryCodes.
func (m *Memory) ReplaceRecoveryCodes(_ context.Context, member int64, digests []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes[member] = slices.Clone(digests)
	return nil
}

// UseRecoveryCode implements passkey.RecoveryCodes.
func (m *Memory) UseRecoveryCode(_ context.Context, member int64, digest string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	codes := m.codes[member]
	if i := slices.Index(codes, digest); i >= 0 {
		m.codes[member] = slices.Delete(codes, i, i+1)
		return true, nil
	}
	return false, nil
}

// RecoveryCodesLeft implements passkey.RecoveryCodes.
func (m *Memory) RecoveryCodesLeft(_ context.Context, member int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.codes[member]), nil
}
