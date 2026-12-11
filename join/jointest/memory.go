// SPDX-License-Identifier: AGPL-3.0-or-later

// Package jointest holds an in-memory join.Store and the checks an app runs
// against its own Store and its routes.
package jointest

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/join"
)

// ErrSignIn is Memory.Authenticate's one answer for every refusal.
var ErrSignIn = errors.New("jointest: wrong username or password")

// Account is one row of Memory's users table.
type Account struct {
	ID           int64
	Username     string
	PasswordHash string
	Privileged   bool
	Request      join.Request
	Identity     join.Identity
}

// Memory is a join.Store in memory over a users table, for tests and as a
// reference for the contract. It reuses the highest id after a delete, as
// SQLite does, so tests meet id reuse. It is safe for concurrent use.
type Memory struct {
	mu       sync.Mutex
	accounts []Account
}

// NewMemory returns an empty Memory.
func NewMemory() *Memory { return &Memory{} }

// Hash is a fast hash for tests only. Never use it for real passwords.
func Hash(password string) (string, error) {
	sum := sha256.Sum256([]byte("jointest:" + password))
	return "test$" + hex.EncodeToString(sum[:]), nil
}

// AddMember adds an ordinary account, or an owner when privileged, as the
// app's other ways of making accounts would, and returns its id.
func (m *Memory) AddMember(username, password string, privileged bool) int64 {
	hash, _ := Hash(password) // Hash never fails
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.maxID() + 1
	m.accounts = append(m.accounts, Account{ID: id, Username: username, PasswordHash: hash, Privileged: privileged,
		Request: join.Request{ID: id, Username: username, State: join.Member}})
	return id
}

// Authenticate is the app's credential check: it refuses pending accounts
// and accounts without a password, as every app's must.
func (m *Memory) Authenticate(_ context.Context, username, password string) (int64, error) {
	hash, _ := Hash(password) // Hash never fails
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		if strings.EqualFold(a.Username, username) {
			if a.PasswordHash == "" || subtle.ConstantTimeCompare([]byte(a.PasswordHash), []byte(hash)) != 1 {
				return 0, ErrSignIn
			}
			if a.Request.State == join.Pending {
				return a.ID, join.ErrPending
			}
			return a.ID, nil
		}
	}
	return 0, ErrSignIn
}

// Privileged reports whether the account is an owner.
func (m *Memory) Privileged(id int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.find(id)
	return i >= 0 && m.accounts[i].Privileged
}

// IdentityOwner returns the account an identity is linked to.
func (m *Memory) IdentityOwner(identity join.Identity) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.accounts {
		if !identity.IsZero() && a.Identity == identity {
			return a.ID, true
		}
	}
	return 0, false
}

// maxID is the highest id in use. Like an SQLite rowid without
// AUTOINCREMENT, a new account takes the next one, so deleting the newest
// account frees its id for the next.
func (m *Memory) maxID() int64 {
	var top int64
	for _, a := range m.accounts {
		top = max(top, a.ID)
	}
	return top
}

func (m *Memory) find(id int64) int {
	return slices.IndexFunc(m.accounts, func(a Account) bool { return a.ID == id })
}

func live(a Account, since time.Time) bool {
	return a.Request.State == join.Pending && a.Request.Requested.After(since)
}

// Create implements join.Store.
func (m *Memory) Create(_ context.Context, account join.NewAccount, limit int) (join.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	since := account.Requested.Add(-join.Lifetime)
	waiting := 0
	for _, a := range m.accounts {
		if strings.EqualFold(a.Username, account.Username) {
			return join.Request{}, join.ErrTaken
		}
		if live(a, since) {
			waiting++
		}
	}
	if waiting >= limit {
		return join.Request{}, join.ErrPaused
	}
	if !account.Identity.IsZero() && slices.ContainsFunc(m.accounts, func(a Account) bool { return a.Identity == account.Identity }) {
		return join.Request{}, join.ErrTaken
	}
	id := m.maxID() + 1
	r := join.Request{ID: id, Username: account.Username, Message: account.Message, Via: account.Via,
		Requested: account.Requested, Nonce: account.Nonce, State: join.Pending}
	m.accounts = append(m.accounts, Account{ID: r.ID, Username: r.Username, PasswordHash: account.PasswordHash, Request: r, Identity: account.Identity})
	return r, nil
}

// Lookup implements join.Store.
func (m *Memory) Lookup(_ context.Context, id int64) (join.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := m.find(id); i >= 0 {
		return m.accounts[i].Request, nil
	}
	return join.Request{}, join.ErrNotFound
}

// List implements join.Store.
func (m *Memory) List(_ context.Context, since time.Time) ([]join.Request, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []join.Request
	for _, a := range m.accounts {
		if live(a, since) {
			out = append(out, a.Request)
		}
	}
	slices.SortFunc(out, func(a, b join.Request) int {
		return cmp.Or(a.Requested.Compare(b.Requested), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Count implements join.Store.
func (m *Memory) Count(_ context.Context, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, a := range m.accounts {
		if live(a, since) {
			n++
		}
	}
	return n, nil
}

func (m *Memory) pending(key join.Key) int {
	i := m.find(key.ID)
	if i < 0 || m.accounts[i].Request.State != join.Pending || m.accounts[i].Request.Nonce != key.Nonce {
		return -1
	}
	return i
}

// Approve implements join.Store.
func (m *Memory) Approve(_ context.Context, key join.Key, approver int64, at, since time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.pending(key)
	if i < 0 || !live(m.accounts[i], since) {
		return false, nil
	}
	a := &m.accounts[i]
	a.Privileged = false
	a.Request.State = join.Member
	a.Request.Nonce = ""
	a.Request.Approved, a.Request.Approver = at, approver
	return true, nil
}

// Remove implements join.Store.
func (m *Memory) Remove(_ context.Context, key join.Key) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.pending(key)
	if i < 0 {
		return false, nil
	}
	m.accounts = slices.Delete(m.accounts, i, i+1)
	return true, nil
}

// Expire implements join.Store.
func (m *Memory) Expire(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(m.accounts)
	m.accounts = slices.DeleteFunc(m.accounts, func(a Account) bool {
		return a.Request.State == join.Pending && !a.Request.Requested.After(before)
	})
	return n - len(m.accounts), nil
}
