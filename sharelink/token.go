// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"errors"

	"github.com/airencracken/comfylib/token"
)

// Scheme is an app's recognisable token prefix, such as "tds" for Tidings or
// "shr" for Imvault's album links. Tokens look like
// "<scheme>_<12 base36>_<32 base36>", the shape of token.NewPrefixed, so a
// token carries about 165 bits of randomness in its secret part alone, and
// Imvault's album links ("shr") parse unchanged.
type Scheme string

// ErrScheme reports a scheme NewScheme refuses.
var ErrScheme = errors.New("sharelink: a scheme is 2 to 8 lowercase letters or digits, starting with a letter")

// NewScheme validates a scheme: 2 to 8 characters of a to z and 0 to 9,
// starting with a letter. Underscores would make tokens ambiguous.
func NewScheme(name string) (Scheme, error) {
	if len(name) < 2 || len(name) > 8 || name[0] < 'a' || name[0] > 'z' {
		return "", ErrScheme
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return "", ErrScheme
		}
	}
	return Scheme(name), nil
}

// MustScheme is NewScheme for a constant; it panics on error.
func MustScheme(name string) Scheme {
	s, err := NewScheme(name)
	if err != nil {
		panic(err)
	}
	return s
}

// Key is what a store needs to find a link: the digest of the whole token and,
// for stores that index it, the token's clear lookup prefix.
type Key struct {
	// Prefix is the 12-character lookup component, safe to store in the
	// clear and to show to the link's creator to tell links apart.
	Prefix string
	// Digest is token.Hash of the whole token: 64 lowercase hex digits.
	Digest string
}

// Token is a freshly minted link token.
type Token struct {
	// Full is put in the link and shown once. It is never stored.
	Full string
	Key
}

// ErrToken reports presented text that cannot be a token of this scheme.
var ErrToken = errors.New("sharelink: not a share link token")

// TokenLength returns the length of every token of the scheme.
func (s Scheme) TokenLength() int { return len(s) + 2 + token.PrefixLen + token.SecretLen }

// New mints a token.
func (s Scheme) New() Token {
	p := token.NewPrefixed(string(s))
	return Token{Full: p.Full, Key: Key{Prefix: p.Prefix, Digest: p.Hash}}
}

// Parse checks a presented token's shape before any lookup, and returns the
// key to look it up by. Text of the wrong length is refused before it is
// split, so oversized input costs nothing; text with the wrong scheme,
// separators or characters, including another app's tokens, returns ErrToken.
func (s Scheme) Parse(presented string) (Key, error) {
	if s == "" || len(presented) != s.TokenLength() {
		return Key{}, ErrToken
	}
	prefix, ok := token.SplitPrefixed(string(s), presented)
	if !ok {
		return Key{}, ErrToken
	}
	return Key{Prefix: prefix, Digest: token.Hash(presented)}, nil
}
