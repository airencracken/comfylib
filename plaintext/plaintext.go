// SPDX-License-Identifier: AGPL-3.0-or-later

// Package plaintext cleans short text that members write or that arrives
// from another service, before it is stored or shown. It removes characters
// that cannot be seen but change how text displays: control characters,
// Unicode line and paragraph separators, and the byte order mark.
// Templates still escape the result; cleaning is not escaping.
package plaintext

import (
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrTooLong reports text longer than the limit after cleaning.
	ErrTooLong = errors.New("the text is too long")
	// ErrInvalid reports text that is not valid UTF-8.
	ErrInvalid = errors.New("the text contains characters that cannot be read")
)

// Line returns one line of display text, such as a title, a name or a
// caption from another service, cut to at most limit runes:
//
//   - invalid UTF-8 is dropped;
//   - control characters, line and paragraph separators and every kind of
//     whitespace become spaces, and runs of spaces collapse to one;
//   - the byte order mark and bidirectional embedding, override and isolate
//     controls (U+202A to U+202E, U+2066 to U+2069) are removed, so a title
//     cannot reverse the text displayed after it;
//   - leading and trailing spaces are trimmed, also after cutting.
//
// Line never fails: it is for text the app shows whatever it holds. A limit
// of zero or less returns "".
func Line(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	if limit < len(s) {
		b.Grow(min(len(s), limit*utf8.UTFMax))
	} else {
		b.Grow(len(s))
	}
	runes, space := 0, false
	for _, r := range s {
		switch {
		case removed(r):
			continue
		case unicode.IsSpace(r) || unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			space = runes > 0
			continue
		}
		if space {
			if runes+1 >= limit {
				break
			}
			b.WriteByte(' ')
			runes++
			space = false
		}
		if runes >= limit {
			break
		}
		b.WriteRune(r)
		runes++
	}
	return b.String()
}

// Note returns multi-line text a member wrote, such as a note or a message,
// or an error when it does not fit:
//
//   - text that is not valid UTF-8 returns ErrInvalid, so nothing a member
//     typed is silently lost;
//   - CRLF and lone CR become LF, and tabs become a space;
//   - other control characters, line and paragraph separators and the byte
//     order mark are removed;
//   - spaces at the end of each line, and blank lines beyond one in a row,
//     are removed, and the whole note is trimmed;
//   - a result longer than limit runes returns ErrTooLong. A limit of zero or
//     less accepts only empty text.
//
// Bidirectional controls are kept: a note is shown as its own block, and a
// member writing in more than one script may need them.
func Note(s string, limit int) (string, error) {
	if !utf8.ValidString(s) {
		return "", ErrInvalid
	}
	// Cleaning only removes characters, so an input far beyond the limit
	// fails before any work, whatever it contains.
	limit = max(limit, 0)
	if limit < (math.MaxInt-64)/(2*utf8.UTFMax) && len(s) > limit*utf8.UTFMax*2+64 {
		return "", ErrTooLong
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\ufeff':
			return -1
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	kept := lines[:0]
	blank := 0
	for _, line := range lines {
		line = strings.TrimRightFunc(line, unicode.IsSpace)
		if line == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		kept = append(kept, line)
	}
	s = strings.TrimSpace(strings.Join(kept, "\n"))
	if utf8.RuneCountInString(s) > limit {
		return "", ErrTooLong
	}
	return s, nil
}

func removed(r rune) bool {
	return r == '\ufeff' || (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069')
}
