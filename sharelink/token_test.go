// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/token"
)

func TestNewScheme(t *testing.T) {
	for _, ok := range []string{"tds", "shr", "fw", "a1234567"} {
		if s, err := sharelink.NewScheme(ok); err != nil || string(s) != ok {
			t.Errorf("NewScheme(%q) = %q, %v", ok, s, err)
		}
	}
	for _, bad := range []string{"", "a", "abcdefghi", "1ab", "t_s", "TDS", "td-s", "td s", "tés", "tds\x00"} {
		if _, err := sharelink.NewScheme(bad); !errors.Is(err, sharelink.ErrScheme) {
			t.Errorf("NewScheme(%q) = %v, want ErrScheme", bad, err)
		}
	}
	defer func() {
		if recover() == nil {
			t.Error("MustScheme accepted a bad scheme")
		}
	}()
	sharelink.MustScheme("x_y")
}

var shape = regexp.MustCompile(`^tds_[0-9a-z]{12}_[0-9a-z]{32}$`)

// Property: minted tokens have the fixed shape, parse back to their own key,
// and their digest is token.Hash of the whole token.
func TestTokenRoundTrip(t *testing.T) {
	s := sharelink.MustScheme("tds")
	seen := map[string]bool{}
	for range 2000 {
		tok := s.New()
		if !shape.MatchString(tok.Full) || len(tok.Full) != s.TokenLength() {
			t.Fatalf("token %q has the wrong shape", tok.Full)
		}
		if seen[tok.Full] || seen[tok.Prefix] {
			t.Fatalf("token or prefix repeated: %q", tok.Full)
		}
		seen[tok.Full], seen[tok.Prefix] = true, true
		key, err := s.Parse(tok.Full)
		if err != nil || key != tok.Key {
			t.Fatalf("Parse(%q) = %+v, %v; want %+v", tok.Full, key, err, tok.Key)
		}
		if tok.Digest != token.Hash(tok.Full) || strings.Contains(tok.Digest, tok.Full) {
			t.Fatal("digest is not token.Hash of the token")
		}
		if again, _ := s.Parse(tok.Full); again.Digest != key.Digest {
			t.Fatal("digest is not stable")
		}
	}
}

// Imvault 0.32.0 hands out "shr_<prefix>_<secret>" from token.NewPrefixed and
// stores token.Hash of the whole code. Those links must keep working.
func TestParsesImvaultAlbumLinks(t *testing.T) {
	issued := token.NewPrefixed("shr")
	key, err := sharelink.MustScheme("shr").Parse(issued.Full)
	if err != nil || key.Prefix != issued.Prefix || key.Digest != issued.Hash {
		t.Fatalf("Parse(%q) = %+v, %v; want prefix %q digest %q", issued.Full, key, err, issued.Prefix, issued.Hash)
	}
	if !token.VerifyPrefixed(issued.Full, key.Digest) {
		t.Fatal("digest differs from Imvault's")
	}
}

func TestParseRejectsGarbledTokens(t *testing.T) {
	s := sharelink.MustScheme("tds")
	good := s.New().Full
	bad := []string{
		"", " ", good + " ", " " + good, good[:len(good)-1], good + "a", strings.Repeat(good, 1000),
		strings.ToUpper(good), strings.Replace(good, "_", "-", 1), strings.Replace(good, "_", "＿", 1),
		"\u202e" + good[3:], good[:len(good)-1] + "\x00", good[:len(good)-1] + "é",
		"td_" + good[4:] + "a", "tdsx" + good[4:], "../" + good[3:], "tds__" + good[5:],
		sharelink.MustScheme("shr").New().Full, sharelink.MustScheme("tdss").New().Full,
		sharelink.MustScheme("td").New().Full, "tds_" + strings.Repeat("a", 45),
	}
	for _, presented := range bad {
		if key, err := s.Parse(presented); !errors.Is(err, sharelink.ErrToken) {
			t.Errorf("Parse(%q) = %+v, %v; want ErrToken", presented, key, err)
		}
	}
	if _, err := sharelink.Scheme("").Parse(good); !errors.Is(err, sharelink.ErrToken) {
		t.Error("the empty scheme parsed a token")
	}
}

// Another app's scheme that shares a prefix is still refused.
func TestSchemesDoNotConfuseEachOther(t *testing.T) {
	schemes := []sharelink.Scheme{"td", "tds", "tdsx", "shr", "sh"}
	for _, issuer := range schemes {
		tok := issuer.New().Full
		for _, reader := range schemes {
			_, err := reader.Parse(tok)
			if (err == nil) != (issuer == reader) {
				t.Errorf("%s parsing a %s token: %v", reader, issuer, err)
			}
		}
	}
}

func FuzzParseToken(f *testing.F) {
	s := sharelink.MustScheme("tds")
	f.Add(s.New().Full)
	f.Add("")
	f.Add("tds_" + strings.Repeat("0", 12) + "_" + strings.Repeat("z", 32))
	f.Add("shr_aaaaaaaaaaaa_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	f.Add("tds_éaaaaaaaaaa_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	f.Fuzz(func(t *testing.T, presented string) {
		key, err := s.Parse(presented)
		if err != nil {
			if !errors.Is(err, sharelink.ErrToken) || key != (sharelink.Key{}) {
				t.Fatalf("Parse(%q) = %+v, %v", presented, key, err)
			}
			return
		}
		if !shape.MatchString(presented) || key.Digest != token.Hash(presented) || key.Prefix != presented[4:16] {
			t.Fatalf("Parse accepted %q as %+v", presented, key)
		}
	})
}
