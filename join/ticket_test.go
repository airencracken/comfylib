// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

var (
	ticketSecret = []byte(strings.Repeat("t", 32))
	ticketNow    = time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	ticketKey    = Key{ID: 42, Nonce: "00112233445566778899aabbccddeeff"}
)

func TestTicketRoundTrip(t *testing.T) {
	raw := mintTicket(ticketSecret, ticketKey, ticketNow.Add(TicketLifetime))
	if len(raw) != TicketLength {
		t.Fatalf("ticket length %d, want %d", len(raw), TicketLength)
	}
	got, err := ParseTicket(ticketSecret, raw, ticketNow)
	if err != nil || got.Key != ticketKey || !got.Expires.Equal(ticketNow.Add(TicketLifetime)) {
		t.Fatalf("ParseTicket = %+v, %v", got, err)
	}
	if _, err := ParseTicket(ticketSecret, raw, ticketNow.Add(TicketLifetime)); err == nil {
		t.Fatal("a ticket must stop working at the instant it expires")
	}
	if _, err := ParseTicket(ticketSecret, raw, ticketNow.Add(TicketLifetime-time.Second)); err != nil {
		t.Fatal("a ticket works until it expires")
	}
}

func TestTicketRefusesForgeries(t *testing.T) {
	raw := mintTicket(ticketSecret, ticketKey, ticketNow.Add(time.Hour))
	other := []byte(strings.Repeat("u", 32))
	cases := map[string]struct {
		secret []byte
		value  string
	}{
		"other secret":     {other, raw},
		"short secret":     {ticketSecret[:31], raw},
		"empty":            {ticketSecret, ""},
		"truncated":        {ticketSecret, raw[:len(raw)-1]},
		"extended":         {ticketSecret, raw + "A"},
		"padded":           {ticketSecret, raw + "="},
		"standard base64":  {ticketSecret, strings.NewReplacer("-", "+", "_", "/").Replace(raw)},
		"unicode":          {ticketSecret, "\u202e" + raw[3:]},
		"forged by others": {ticketSecret, mintTicket(other, ticketKey, ticketNow.Add(time.Hour))},
		"zero id":          {ticketSecret, mintTicket(ticketSecret, Key{ID: 0, Nonce: ticketKey.Nonce}, ticketNow.Add(time.Hour))},
		"no nonce":         {ticketSecret, mintTicket(ticketSecret, Key{ID: 1}, ticketNow.Add(time.Hour))},
		"upper nonce":      {ticketSecret, mintTicket(ticketSecret, Key{ID: 1, Nonce: strings.ToUpper(ticketKey.Nonce)}, ticketNow.Add(time.Hour))},
		"far future":       {ticketSecret, mintTicket(ticketSecret, ticketKey, time.Unix(1<<41, 0))},
		"negative id":      {ticketSecret, mintTicket(ticketSecret, Key{ID: -1, Nonce: ticketKey.Nonce}, ticketNow.Add(time.Hour))},
	}
	for name, tc := range cases {
		if got, err := ParseTicket(tc.secret, tc.value, ticketNow); err == nil {
			t.Errorf("%s: ParseTicket accepted %+v", name, got)
		}
	}
	// Changing any single byte of the decoded ticket breaks it.
	decoded, _ := base64.RawURLEncoding.DecodeString(raw)
	for i := range decoded {
		tampered := append([]byte(nil), decoded...)
		tampered[i] ^= 1
		if _, err := ParseTicket(ticketSecret, base64.RawURLEncoding.EncodeToString(tampered), ticketNow); err == nil {
			t.Fatalf("a ticket with byte %d changed still works", i)
		}
	}
}

func FuzzParseTicket(f *testing.F) {
	f.Add(mintTicket(ticketSecret, ticketKey, ticketNow.Add(time.Hour)))
	f.Add(strings.Repeat("A", TicketLength))
	f.Add("")
	f.Add("\xff\x00")
	f.Fuzz(func(t *testing.T, presented string) {
		got, err := ParseTicket(ticketSecret, presented, ticketNow)
		if err != nil {
			return
		}
		// Anything accepted must be exactly what minting gives back.
		if again := mintTicket(ticketSecret, got.Key, got.Expires); again != presented {
			t.Fatalf("accepted %q, which mints as %q", presented, again)
		}
		if got.Key.ID <= 0 || !got.Expires.After(ticketNow) {
			t.Fatalf("accepted an impossible ticket %+v", got)
		}
	})
}
