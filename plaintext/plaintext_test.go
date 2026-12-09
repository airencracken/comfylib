// SPDX-License-Identifier: AGPL-3.0-or-later

package plaintext

import (
	"errors"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestLineCleansDisplayText(t *testing.T) {
	for _, tc := range []struct {
		in    string
		limit int
		want  string
	}{
		{"  Summer \t trip\r\n2026  ", 80, "Summer trip 2026"},
		{"a\x00b\x1bc\x7fd\u0085e\u009bf", 80, "a b c d e f"},
		{"line\u2028separated\u2029text", 80, "line separated text"},
		{"no\u00a0break\u2003em\u3000ideographic", 80, "no break em ideographic"},
		{"\ufeffbom", 80, "bom"},
		{"evil\u202egnp.exe", 80, "evilgnp.exe"},
		{"iso\u2066late\u2069d \u202aemb\u202c", 80, "isolated emb"},
		{"caf\u00e9 \U0001f600 \u65e5\u672c", 80, "caf\u00e9 \U0001f600 \u65e5\u672c"},
		{"abcdef", 3, "abc"},
		{"ab cd", 3, "ab"},
		{"ab cd", 4, "ab c"},
		{"ab   cd", 5, "ab cd"},
		{"\u00e9\u00e9\u00e9\u00e9", 2, "\u00e9\u00e9"},
		{"bad\xffbytes\xc3", 80, "badbytes"},
		{"   ", 10, ""},
		{"text", 0, ""},
		{"text", -1, ""},
		{"text", math.MaxInt, "text"},
	} {
		if got := Line(tc.in, tc.limit); got != tc.want {
			t.Errorf("Line(%q, %d) = %q, want %q", tc.in, tc.limit, got, tc.want)
		}
	}
}

// cardText is Folkweave's album card cleaner, which Line replaces.
func cardText(value string, limit int) string {
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "")
	}
	value = strings.Join(strings.FieldsFunc(value, func(r rune) bool {
		return r < 0x20 || r == 0x7f || r == ' ' || r == '\u2028' || r == '\u2029' || r >= 0x80 && r <= 0x9f
	}), " ")
	if runes := []rune(value); len(runes) > limit {
		value = strings.TrimSpace(string(runes[:limit]))
	}
	return value
}

func randomText(r *rand.Rand, alphabet []string, pieces int) string {
	var b strings.Builder
	for range pieces {
		b.WriteString(alphabet[r.IntN(len(alphabet))])
	}
	return b.String()
}

// On text that Folkweave's cleaner understands, Line gives the same answer,
// so Folkweave can switch without changing a card.
func TestLinePropertyMatchesFolkweaveCardText(t *testing.T) {
	alphabet := []string{"a", "B", "7", " ", "  ", "\t", "\n", "\r\n", "\x00", "\x1f", "\x7f", "\u0085", "\u0090",
		"\u2028", "\u2029", "\u00e9", "\u65e5", "\U0001f600", "\xff", ".", "-"}
	r := rand.New(rand.NewPCG(21, 22))
	for range 50000 {
		in := randomText(r, alphabet, r.IntN(30))
		limit := 1 + r.IntN(20)
		if got, want := Line(in, limit), cardText(in, limit); got != want {
			t.Fatalf("Line(%q, %d) = %q; Folkweave gave %q", in, limit, got, want)
		}
	}
}

func TestLinePropertyInvariants(t *testing.T) {
	alphabet := []string{"a", "Z", "0", " ", "\t", "\n", "\x00", "\u0085", "\u00a0", "\u2028", "\u202e", "\u2067",
		"\ufeff", "\u00e9", "\U0001f600", "\xff", "\xc3", "\u200b"}
	r := rand.New(rand.NewPCG(23, 24))
	for range 50000 {
		in := randomText(r, alphabet, r.IntN(40))
		limit := r.IntN(25)
		got := Line(in, limit)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > max(limit, 0) || got != strings.TrimSpace(got) ||
			strings.Contains(got, "  ") || Line(got, limit) != got || !strings.HasPrefix(Line(in, 1000), got) {
			t.Fatalf("Line(%q, %d) = %q", in, limit, got)
		}
		for _, c := range got {
			if c != ' ' && (unicode.IsSpace(c) || unicode.IsControl(c) || removed(c)) {
				t.Fatalf("Line(%q, %d) kept %U", in, limit, c)
			}
		}
	}
}

func TestNoteKeepsLineBreaksAndRefusesWhatDoesNotFit(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		limit    int
	}{
		{"  Remember\r\nthe milk  \r\n", "Remember\nthe milk", 100},
		{"one\rtwo", "one\ntwo", 100},
		{"tab\there", "tab here", 100},
		{"a\x00b\x1bc\x7fd\u0085e", "abcde", 100},
		{"line\u2028sep\u2029x\ufeff", "linesepx", 100},
		{"para one\n\n\n\n\npara two", "para one\n\npara two", 100},
		{"trailing   \nspaces\t\n", "trailing\nspaces", 100},
		{"\u202bRTL\u202c kept", "\u202bRTL\u202c kept", 100},
		{"   ", "", 100},
		{"", "", 0},
		{"\u00e9\u00e9\u00e9", "\u00e9\u00e9\u00e9", 3},
		{"x  ", "x", 1},
	} {
		got, err := Note(tc.in, tc.limit)
		if err != nil || got != tc.want {
			t.Errorf("Note(%q, %d) = %q, %v; want %q", tc.in, tc.limit, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		in    string
		limit int
		want  error
	}{
		{"\u00e9\u00e9\u00e9\u00e9", 3, ErrTooLong},
		{"x", 0, ErrTooLong},
		{"x", -5, ErrTooLong},
		{strings.Repeat(" ", 10000) + "x", 10, ErrTooLong},
		{"bad\xff", 100, ErrInvalid},
		{"\xc3", 100, ErrInvalid},
	} {
		if got, err := Note(tc.in, tc.limit); !errors.Is(err, tc.want) || got != "" {
			t.Errorf("Note(%q, %d) = %q, %v; want %v", tc.in, tc.limit, got, err, tc.want)
		}
	}
	if got, err := Note("big limit", math.MaxInt); err != nil || got != "big limit" {
		t.Fatal(got, err)
	}
}

// cleanShareNote is Tidings' note cleaner, which Note replaces.
func cleanShareNote(raw string, limit int) (string, bool) {
	if !utf8.ValidString(raw) || len(raw) > limit*8 {
		return "", false
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, raw)
	raw = strings.TrimSpace(raw)
	return raw, utf8.RuneCountInString(raw) <= limit
}

func TestNotePropertyInvariantsAndTidingsAgreement(t *testing.T) {
	alphabet := []string{"a", "Z", " ", "\t", "\n", "\r\n", "\r", "\x00", "\u0085", "\u2028", "\ufeff", "\u202e",
		"\u00e9", "\U0001f600", "x\n\ny"}
	r := rand.New(rand.NewPCG(25, 26))
	agreed := 0
	for range 50000 {
		in := randomText(r, alphabet, r.IntN(30))
		limit := r.IntN(30)
		got, err := Note(in, limit)
		if err != nil {
			if !errors.Is(err, ErrTooLong) {
				t.Fatalf("Note(%q) = %v", in, err)
			}
			continue
		}
		again, err := Note(got, limit)
		if err != nil || again != got || utf8.RuneCountInString(got) > limit || strings.Contains(got, "\n\n\n") ||
			strings.Contains(got, " \n") || got != strings.TrimSpace(got) {
			t.Fatalf("Note(%q, %d) = %q", in, limit, got)
		}
		for _, c := range got {
			if c != '\n' && (unicode.IsControl(c) || c == '\u2028' || c == '\u2029' || c == '\ufeff') {
				t.Fatalf("Note(%q) kept %U", in, c)
			}
		}
		// Where Tidings and Note differ by design (lone CR, the byte order
		// mark, trailing spaces and blank-line runs), skip the comparison.
		if !strings.ContainsAny(in, "\r\ufeff") && !strings.Contains(in, " \n") && !strings.Contains(in, "\t\n") &&
			!strings.Contains(strings.ReplaceAll(in, "\r\n", "\n"), "\n\n\n") {
			if tidings, ok := cleanShareNote(in, limit); ok && tidings != got && !strings.ContainsAny(in, "\x00\u0085\u2028") {
				t.Fatalf("Note(%q) = %q; Tidings gave %q", in, got, tidings)
			}
			agreed++
		}
	}
	if agreed < 1000 {
		t.Fatalf("only %d inputs compared with Tidings", agreed)
	}
}

func FuzzLine(f *testing.F) {
	for _, seed := range []string{"Summer trip", "a\u202eb", "\xff\xfe", "  x  y  "} {
		f.Add(seed, 10)
	}
	f.Fuzz(func(t *testing.T, s string, limit int) {
		limit %= 1000
		got := Line(s, limit)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > max(limit, 0) || Line(got, limit) != got {
			t.Fatalf("Line(%q, %d) = %q", s, limit, got)
		}
	})
}

func FuzzNote(f *testing.F) {
	for _, seed := range []string{"note\r\nline", "\x00", "a\n\n\n\nb"} {
		f.Add(seed, 100)
	}
	f.Fuzz(func(t *testing.T, s string, limit int) {
		limit %= 1000
		got, err := Note(s, limit)
		if err != nil {
			return
		}
		if again, err := Note(got, limit); err != nil || again != got || utf8.RuneCountInString(got) > max(limit, 0) {
			t.Fatalf("Note(%q, %d) = %q", s, limit, got)
		}
	})
}
