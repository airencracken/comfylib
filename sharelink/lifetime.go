// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"errors"
	"strconv"
	"strings"
	"time"
)

// Lifetime is one of the fixed choices for how long a link works. Every link
// expires; there is no "never".
type Lifetime struct {
	// Days is the lifetime in whole days of 24 hours. It is also the value
	// the create form sends.
	Days int
	// Label names the choice in the form, such as "1 week".
	Label string
}

// The default and longest lifetimes, in days. They match Imvault's album
// share links.
const (
	DefaultLifetimeDays = 7
	MaxLifetimeDays     = 365
)

// ErrLifetime reports a lifetime that is not one of the choices.
var ErrLifetime = errors.New("choose how long the link works: 1 day, 1 week, 1 month, 3 months or 1 year")

var lifetimes = [...]Lifetime{
	{1, "1 day"},
	{7, "1 week"},
	{30, "1 month"},
	{90, "3 months"},
	{365, "1 year"},
}

// Lifetimes returns the choices, shortest first.
func Lifetimes() []Lifetime { return append([]Lifetime(nil), lifetimes[:]...) }

// DefaultLifetime returns the one-week choice.
func DefaultLifetime() Lifetime { return lifetimes[1] }

// ParseLifetime reads the create form's lifetime value: the number of days of
// one of the choices, written in plain decimal digits. A blank value means the
// default. Anything else, including a number between two choices, a sign, a
// leading zero or surrounding text, returns ErrLifetime.
func ParseLifetime(raw string) (Lifetime, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultLifetime(), nil
	}
	if len(raw) > 3 || raw[0] == '0' || strings.Trim(raw, "0123456789") != "" {
		return Lifetime{}, ErrLifetime
	}
	days, err := strconv.Atoi(raw)
	if err != nil {
		return Lifetime{}, ErrLifetime
	}
	for _, l := range lifetimes {
		if l.Days == days {
			return l, nil
		}
	}
	return Lifetime{}, ErrLifetime
}

// Duration returns the lifetime as a duration.
func (l Lifetime) Duration() time.Duration { return time.Duration(l.Days) * 24 * time.Hour }

// ExpiresAt returns the deadline for a link made at now: now in UTC, cut to
// whole seconds so a store that keeps Unix seconds round-trips it, plus the
// lifetime.
func (l Lifetime) ExpiresAt(now time.Time) time.Time {
	return now.UTC().Truncate(time.Second).Add(l.Duration())
}

// valid reports whether l is exactly one of the choices.
func (l Lifetime) valid() bool {
	for _, choice := range lifetimes {
		if choice == l {
			return true
		}
	}
	return false
}
