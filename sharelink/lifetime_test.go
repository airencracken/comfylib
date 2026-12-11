// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"errors"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
)

func TestLifetimeChoicesMatchImvault(t *testing.T) {
	got := sharelink.Lifetimes()
	want := []sharelink.Lifetime{{1, "1 day"}, {7, "1 week"}, {30, "1 month"}, {90, "3 months"}, {365, "1 year"}}
	if len(got) != len(want) {
		t.Fatalf("Lifetimes = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Lifetimes[%d] = %v, want %v", i, got[i], want[i])
		}
	}
	got[0].Days = 9999
	if sharelink.Lifetimes()[0].Days != 1 {
		t.Fatal("callers can change the shared choices")
	}
	if d := sharelink.DefaultLifetime(); d.Days != sharelink.DefaultLifetimeDays || d.Label != "1 week" {
		t.Fatalf("default = %v", d)
	}
	if last := want[len(want)-1]; last.Days != sharelink.MaxLifetimeDays {
		t.Fatalf("longest choice %v is not MaxLifetimeDays", last)
	}
}

func TestParseLifetime(t *testing.T) {
	for raw, days := range map[string]int{"": 7, "  ": 7, "1": 1, "7": 7, " 30 ": 30, "90": 90, "365": 365} {
		l, err := sharelink.ParseLifetime(raw)
		if err != nil || l.Days != days {
			t.Errorf("ParseLifetime(%q) = %v, %v; want %d days", raw, l, err, days)
		}
	}
	for _, raw := range []string{"0", "2", "8", "364", "366", "3650", "-7", "+7", "07", "7.0", "7d", "1e2", "0x7",
		"seven", "٧", "７", "7\x00", "99999999999999999999", "never", "-1", " 1 1"} {
		if l, err := sharelink.ParseLifetime(raw); !errors.Is(err, sharelink.ErrLifetime) {
			t.Errorf("ParseLifetime(%q) = %v, %v; want ErrLifetime", raw, l, err)
		}
	}
}

// Property: ParseLifetime accepts exactly the decimal forms of the choices.
func TestParseLifetimeAcceptsOnlyTheChoices(t *testing.T) {
	allowed := map[int]bool{}
	for _, l := range sharelink.Lifetimes() {
		allowed[l.Days] = true
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 5000 {
		n := r.IntN(2000) - 500
		l, err := sharelink.ParseLifetime(strconv.Itoa(n))
		if allowed[n] != (err == nil) || (err == nil && l.Days != n) {
			t.Fatalf("ParseLifetime(%d) = %v, %v", n, l, err)
		}
	}
	for range 2000 {
		b := make([]byte, r.IntN(6))
		for i := range b {
			const alphabet = "0123456789 +-.x\x00\xff"
			b[i] = alphabet[r.IntN(len(alphabet))]
		}
		l, err := sharelink.ParseLifetime(string(b))
		if err == nil && !allowed[l.Days] {
			t.Fatalf("ParseLifetime(%q) accepted %v", b, l)
		}
	}
}

// Property: every expiry is the creation second plus the lifetime, in UTC,
// never more than a year away.
func TestExpiresAtBoundaries(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	zone := time.FixedZone("UTC+13", 13*3600)
	for range 2000 {
		now := time.Unix(r.Int64N(4e9), r.Int64N(1e9)).In(zone)
		for _, l := range sharelink.Lifetimes() {
			exp := l.ExpiresAt(now)
			if exp.Location() != time.UTC || exp.Nanosecond() != 0 {
				t.Fatalf("ExpiresAt(%v) = %v, want UTC whole seconds", now, exp)
			}
			if d := exp.Sub(now.Truncate(time.Second)); d != l.Duration() || d > sharelink.MaxLifetimeDays*24*time.Hour || d <= 0 {
				t.Fatalf("%v link made at %v lasts %v", l, now, d)
			}
		}
	}
}
