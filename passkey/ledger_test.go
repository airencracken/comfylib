// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"errors"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var epoch = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func TestChallengeIsSingleUse(t *testing.T) {
	l := newLedger(16)
	secret, err := l.issue(pending{purpose: purposeSignIn, member: 7}, "browser", challengeTTL, epoch)
	if err != nil || len(secret) != challengeLength {
		t.Fatal(secret, err)
	}
	entry, ok := l.take(secret, purposeSignIn, "browser", epoch)
	if !ok || entry.member != 7 {
		t.Fatal("first redemption failed")
	}
	if _, ok := l.take(secret, purposeSignIn, "browser", epoch); ok {
		t.Fatal("a challenge was redeemed twice")
	}
}

func TestChallengeRefusesWrongBrowserPurposeAndExpiry(t *testing.T) {
	for _, fixture := range []struct {
		name    string
		purpose purpose
		binding string
		at      time.Time
	}{
		{"other browser", purposeSignIn, "other", epoch},
		{"other ceremony", purposeRegister, "browser", epoch},
		{"expired", purposeSignIn, "browser", epoch.Add(challengeTTL)},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			l := newLedger(16)
			secret, err := l.issue(pending{purpose: purposeSignIn}, "browser", challengeTTL, epoch)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := l.take(secret, fixture.purpose, fixture.binding, fixture.at); ok {
				t.Fatal("mismatched challenge accepted")
			}
			if _, ok := l.take(secret, purposeSignIn, "browser", epoch); ok {
				t.Fatal("a failed redemption must burn the challenge")
			}
		})
	}
}

func TestChallengeNeedsABrowserBinding(t *testing.T) {
	if _, err := newLedger(4).issue(pending{purpose: purposeSignIn}, "", challengeTTL, epoch); err == nil {
		t.Fatal("issued a challenge bound to no browser")
	}
}

func TestLedgerIsBoundedAndPrunesExpired(t *testing.T) {
	l := newLedger(2)
	for range 2 {
		if _, err := l.issue(pending{purpose: purposeSignIn}, "b", challengeTTL, epoch); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.issue(pending{purpose: purposeSignIn}, "b", challengeTTL, epoch); !errors.Is(err, errBusy) {
		t.Fatalf("full ledger accepted another entry: %v", err)
	}
	if _, err := l.issue(pending{purpose: purposeSignIn}, "b", challengeTTL, epoch.Add(challengeTTL)); err != nil {
		t.Fatalf("expired entries were not pruned: %v", err)
	}
	if len(l.entries) != 1 {
		t.Fatalf("ledger holds %d entries", len(l.entries))
	}
}

func TestTicketAttemptsRunOut(t *testing.T) {
	l := newLedger(4)
	ticket, err := l.issue(pending{purpose: purposeTicket, member: 3, remaining: ticketAttempts}, "b", ticketTTL, epoch)
	if err != nil {
		t.Fatal(err)
	}
	for i := range ticketAttempts {
		if member, ok := l.spend(ticket, purposeTicket, "b", epoch); !ok || member != 3 {
			t.Fatalf("attempt %d refused", i)
		}
	}
	if _, ok := l.peek(ticket, purposeTicket, "b", epoch); ok {
		t.Fatal("an exhausted ticket still looks usable")
	}
	if _, ok := l.spend(ticket, purposeTicket, "b", epoch); ok {
		t.Fatal("a ticket allowed more than its attempts")
	}
}

func TestRacingRedemptionsHaveOneWinner(t *testing.T) {
	l := newLedger(16)
	secret, err := l.issue(pending{purpose: purposeStep}, "b", challengeTTL, epoch)
	if err != nil {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if _, ok := l.take(secret, purposeStep, "b", epoch); ok {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("%d redemptions won", wins.Load())
	}
}

// Property: over random sequences of issue and take, each issued challenge
// is redeemed at most once, only with its own binding and purpose, and only
// before it expires.
func TestLedgerPropertySingleUse(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	for round := range 200 {
		l := newLedger(64)
		type issued struct {
			secret  []byte
			purpose purpose
			binding string
			expires time.Time
			used    bool
		}
		var all []*issued
		now := epoch
		for range 60 {
			now = now.Add(time.Duration(random.Intn(90)) * time.Second)
			if random.Intn(2) == 0 || len(all) == 0 {
				p := []purpose{purposeRegister, purposeStep, purposeSignIn}[random.Intn(3)]
				binding := []string{"a", "b"}[random.Intn(2)]
				secret, err := l.issue(pending{purpose: p}, binding, challengeTTL, now)
				if err != nil {
					continue
				}
				all = append(all, &issued{secret: secret, purpose: p, binding: binding, expires: now.Add(challengeTTL)})
				continue
			}
			pick := all[random.Intn(len(all))]
			p := []purpose{purposeRegister, purposeStep, purposeSignIn}[random.Intn(3)]
			binding := []string{"a", "b"}[random.Intn(2)]
			_, ok := l.take(pick.secret, p, binding, now)
			want := !pick.used && p == pick.purpose && binding == pick.binding && now.Before(pick.expires)
			if ok != want {
				t.Fatalf("round %d: take = %v, want %v", round, ok, want)
			}
			pick.used = true
		}
	}
}
