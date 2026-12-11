// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/join"
)

func TestParseMode(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		fallback join.Mode
		allowed  []join.Mode
		want     join.Mode
		ok       bool
	}{
		{"open", join.ModeClosed, nil, join.ModeOpen, true},
		{" Requests ", join.ModeClosed, nil, join.ModeRequests, true},
		{"INVITE-ONLY", join.ModeClosed, nil, join.ModeInviteOnly, true},
		{"", join.ModeInviteOnly, nil, join.ModeInviteOnly, true},
		{"  ", join.ModeClosed, nil, join.ModeClosed, true},
		{"closed", join.ModeOpen, nil, join.ModeClosed, true},
		{"requests", join.ModeInviteOnly, []join.Mode{join.ModeInviteOnly, join.ModeRequests}, join.ModeRequests, true},
		{"open", join.ModeInviteOnly, []join.Mode{join.ModeInviteOnly, join.ModeRequests}, "", false},
		{"", join.ModeOpen, []join.Mode{join.ModeInviteOnly}, "", false},
		{"invite", join.ModeClosed, nil, "", false},
		{"invite_only", join.ModeClosed, nil, "", false},
		{"opén", join.ModeClosed, nil, "", false},
		{"OPEN\x00", join.ModeClosed, nil, "", false},
		{strings.Repeat("open", 1000), join.ModeClosed, nil, "", false},
		{"", "nonsense", nil, "", false},
	} {
		got, err := join.ParseMode(tc.raw, tc.fallback, tc.allowed...)
		if got != tc.want || (err == nil) != tc.ok || (err != nil && !errors.Is(err, join.ErrMode)) {
			t.Errorf("ParseMode(%q, %q, %v) = %q, %v; want %q, ok %v", tc.raw, tc.fallback, tc.allowed, got, err, tc.want, tc.ok)
		}
	}
	for _, m := range join.Modes() {
		if !m.Valid() || m.Label() == "" {
			t.Errorf("mode %q has no label", m)
		}
	}
	if join.Mode("other").Valid() {
		t.Error("an unknown mode is valid")
	}
}

func FuzzParseMode(f *testing.F) {
	for _, s := range []string{"open", "Requests", " closed ", "invite-only", "", "\xff", "OPEN\u212a"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		m, err := join.ParseMode(raw, join.ModeInviteOnly)
		if err != nil {
			return
		}
		if !m.Valid() {
			t.Fatalf("ParseMode(%q) accepted %q", raw, m)
		}
		if strings.TrimSpace(raw) != "" && !strings.EqualFold(strings.TrimSpace(raw), string(m)) {
			t.Fatalf("ParseMode(%q) = %q, which the input does not spell", raw, m)
		}
	})
}

func TestCleanMessage(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		err      error
	}{
		{"", "", nil},
		{"  Hello \r\nthere\t \n\n\n\nbye  ", "Hello\nthere\n\nbye", nil},
		{"pay \u202eyelp\u202c now", "pay yelp now", nil},
		{"\u2066isolated\u2069 \u200fmark\u200e", "isolated mark", nil},
		{"ok\x00\x07\u2028\ufeffstill", "okstill", nil},
		{"שלום 漢字 café", "שלום 漢字 café", nil},
		{"<script>alert(1)</script>", "<script>alert(1)</script>", nil},
		{strings.Repeat("é", join.MaxMessage), strings.Repeat("é", join.MaxMessage), nil},
		{strings.Repeat("é", join.MaxMessage+1), "", join.ErrMessage},
		{strings.Repeat("a", 1<<20), "", join.ErrMessage},
		{"bad \xff byte", "", join.ErrMessage},
	} {
		got, err := join.Clean(tc.in)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("Clean(%.40q) = %.40q, %v; want %.40q, %v", tc.in, got, err, tc.want, tc.err)
		}
	}
	if !strings.Contains(join.ErrMessage.Error(), "500") || join.MaxMessage != 500 {
		t.Error("ErrMessage must name MaxMessage")
	}
}

// Property: a cleaned message is valid, within the limit, free of controls
// other than newlines and of every bidirectional control, and cleaning it
// again changes nothing.
func TestCleanProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	alphabet := []rune("ab \n\r\t\x00\u202a\u202e\u2066\u2069\u200f\u061c\ufeff\u2028é漢")
	for range 5000 {
		var b strings.Builder
		for range rng.Intn(80) {
			b.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		checkClean(t, b.String())
	}
}

func checkClean(t *testing.T, in string) {
	t.Helper()
	out, err := join.Clean(in)
	if err != nil {
		if utf8.ValidString(in) && utf8.RuneCountInString(in) <= join.MaxMessage {
			t.Fatalf("Clean(%q) refused a short valid message: %v", in, err)
		}
		return
	}
	if !utf8.ValidString(out) || utf8.RuneCountInString(out) > join.MaxMessage {
		t.Fatalf("Clean(%q) = %q is too long or invalid", in, out)
	}
	for _, r := range out {
		if (unicode.IsControl(r) && r != '\n') || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') ||
			r == '\u200e' || r == '\u200f' || r == '\u061c' || r == '\ufeff' {
			t.Fatalf("Clean(%q) kept %U", in, r)
		}
	}
	if again, err := join.Clean(out); err != nil || again != out {
		t.Fatalf("Clean is not idempotent on %q: %q, %v", out, again, err)
	}
}

func FuzzClean(f *testing.F) {
	for _, s := range []string{"hello", "a\u202eb", "\r\n\r\n", "\xff", strings.Repeat("x", 501)} {
		f.Add(s)
	}
	f.Fuzz(checkClean)
}

func TestValidVia(t *testing.T) {
	for via, want := range map[string]bool{
		"form": true, "provider": true, "board-7": true, strings.Repeat("a", 32): true,
		"": false, "Form": false, "a b": false, "ask_join": false, strings.Repeat("a", 33): false, "é": false,
	} {
		if join.ValidVia(via) != want {
			t.Errorf("ValidVia(%q) = %v", via, !want)
		}
	}
}

func TestRequestLiveUntilTheInstantItExpires(t *testing.T) {
	r := join.Request{ID: 1, Requested: t0, State: join.Pending}
	if !r.Expires().Equal(t0.Add(30 * 24 * time.Hour)) {
		t.Fatalf("Expires = %v", r.Expires())
	}
	if !r.Live(r.Expires().Add(-time.Nanosecond)) || r.Live(r.Expires()) {
		t.Fatal("a request is live until, and not at, Requested plus Lifetime")
	}
	r.State = join.Member
	if r.Live(t0) {
		t.Fatal("a member's request is not live")
	}
	if (join.Identity{}).IsZero() != true || (join.Identity{Issuer: "x"}).IsZero() {
		t.Fatal("Identity.IsZero")
	}
}
