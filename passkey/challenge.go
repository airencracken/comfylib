// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"sync"
	"time"
)

// purpose keeps a challenge issued for one ceremony from being redeemed in
// another.
type purpose uint8

const (
	purposeRegister purpose = iota + 1
	purposeStep
	purposeSignIn
	purposeTicket
)

const (
	challengeTTL   = 5 * time.Minute
	ticketTTL      = 5 * time.Minute
	ticketAttempts = 5
	pendingLimit   = 4096
)

var errBusy = errors.New("passkey: too many sign-ins in progress")

type pending struct {
	purpose   purpose
	binding   [32]byte
	member    int64
	handle    []byte
	expires   time.Time
	remaining int
}

// ledger holds short-lived secrets in memory: ceremony challenges and the
// tickets that carry a verified password to the second step. Every entry is
// bound to the browser that asked for it, expires, and is bounded in number.
// A restart forgets them, which only means starting sign-in again.
type ledger struct {
	mu      sync.Mutex
	entries map[[32]byte]*pending
	limit   int
}

func newLedger(limit int) *ledger {
	return &ledger{entries: make(map[[32]byte]*pending), limit: limit}
}

func digest(value string) [32]byte { return sha256.Sum256([]byte(value)) }

func (l *ledger) prune(now time.Time) {
	for key, p := range l.entries {
		if !now.Before(p.expires) {
			delete(l.entries, key)
		}
	}
}

// issue stores entry under a new random secret, bound to the browser, and
// returns the secret.
func (l *ledger) issue(entry pending, binding string, ttl time.Duration, now time.Time) ([]byte, error) {
	if binding == "" {
		return nil, errBusy
	}
	secret := make([]byte, challengeLength)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) >= l.limit {
		l.prune(now)
		if len(l.entries) >= l.limit {
			return nil, errBusy
		}
	}
	entry.binding, entry.expires = digest(binding), now.Add(ttl)
	l.entries[sha256.Sum256(secret)] = &entry
	return secret, nil
}

func (l *ledger) match(key [32]byte, p purpose, binding string, now time.Time) (*pending, bool) {
	entry, ok := l.entries[key]
	if !ok {
		return nil, false
	}
	want := digest(binding)
	if entry.purpose != p || subtle.ConstantTimeCompare(entry.binding[:], want[:]) != 1 || !now.Before(entry.expires) {
		return nil, false
	}
	return entry, true
}

// take redeems a challenge once. The challenge is deleted whether or not it
// matches, so a guess also burns it.
func (l *ledger) take(secret []byte, p purpose, binding string, now time.Time) (pending, bool) {
	key := sha256.Sum256(secret)
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.match(key, p, binding, now)
	delete(l.entries, key)
	if !ok {
		return pending{}, false
	}
	return *entry, true
}

// peek reports a ticket's member without spending an attempt.
func (l *ledger) peek(secret []byte, p purpose, binding string, now time.Time) (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.match(sha256.Sum256(secret), p, binding, now)
	if !ok || entry.remaining <= 0 {
		return 0, false
	}
	return entry.member, true
}

// spend uses one of a ticket's attempts.
func (l *ledger) spend(secret []byte, p purpose, binding string, now time.Time) (int64, bool) {
	key := sha256.Sum256(secret)
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, ok := l.match(key, p, binding, now)
	if !ok || entry.remaining <= 0 {
		delete(l.entries, key)
		return 0, false
	}
	entry.remaining--
	return entry.member, true
}

// forget deletes a secret, used once a ticket has led to a session.
func (l *ledger) forget(secret []byte) {
	key := sha256.Sum256(secret)
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}
