// SPDX-License-Identifier: AGPL-3.0-or-later

package invitation

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultLifetimeDays = 7
	MaxLifetimeDays     = 3650
)

// ParseLifetimeDays interprets a blank field as zero. A positive minimum
// requires an expiry, so apps can enforce tighter bounds on delegated invites.
func ParseLifetimeDays(raw string, minDays, maxDays int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = "0"
	}
	days, err := strconv.Atoi(raw)
	if err != nil || days < minDays || days > maxDays {
		return 0, fmt.Errorf("expiry must be a whole number between %d and %d days", minDays, maxDays)
	}
	return days, nil
}

// ExpiresAt turns a validated lifetime into a UTC deadline. Zero means the
// invitation has no expiry.
func ExpiresAt(now time.Time, days int) *time.Time {
	if days == 0 {
		return nil
	}
	expires := now.UTC().AddDate(0, 0, days)
	return &expires
}
