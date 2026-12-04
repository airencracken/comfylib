// SPDX-License-Identifier: AGPL-3.0-or-later

package invitation_test

import (
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/invitation"
)

func TestInvitationLifetime(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		min, max int
		want     int
		valid    bool
	}{
		{"", 0, invitation.MaxLifetimeDays, 0, true},
		{" 0 ", 0, invitation.MaxLifetimeDays, 0, true},
		{" 7 ", 0, invitation.MaxLifetimeDays, invitation.DefaultLifetimeDays, true},
		{"3650", 0, invitation.MaxLifetimeDays, 3650, true},
		{"3651", 0, invitation.MaxLifetimeDays, 0, false},
		{"", 1, 30, 0, false},
		{"0", 1, 30, 0, false},
		{"30", 1, 30, 30, true},
		{"31", 1, 30, 0, false},
		{"-1", 0, invitation.MaxLifetimeDays, 0, false},
		{"1.5", 0, invitation.MaxLifetimeDays, 0, false},
		{strings.Repeat("9", 128), 0, invitation.MaxLifetimeDays, 0, false},
	} {
		got, err := invitation.ParseLifetimeDays(tc.raw, tc.min, tc.max)
		if got != tc.want || (err == nil) != tc.valid {
			t.Errorf("ParseLifetimeDays(%q, %d, %d) = %d, %v", tc.raw, tc.min, tc.max, got, err)
		}
	}

	now := time.Date(2026, time.February, 27, 22, 0, 0, 0, time.FixedZone("Offset", -8*3600))
	if invitation.ExpiresAt(now, 0) != nil {
		t.Fatal("zero days must have no expiry")
	}
	expires := invitation.ExpiresAt(now, 2)
	if expires == nil || expires.Location() != time.UTC || !expires.Equal(now.Add(48*time.Hour)) {
		t.Errorf("expiry should be measured in UTC days: %v", expires)
	}
}

func FuzzInvitationDeadline(f *testing.F) {
	for _, raw := range []string{"0", "7", "3650", "3651", "\x00"} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		days, err := invitation.ParseLifetimeDays(raw, 0, invitation.MaxLifetimeDays)
		if err != nil {
			return
		}
		if days < 0 || days > invitation.MaxLifetimeDays {
			t.Fatalf("parser accepted a lifetime outside its bounds: %d", days)
		}
		start := time.Date(2000, time.February, 28, 22, 0, 0, 0, time.FixedZone("Local", -8*3600))
		end := invitation.ExpiresAt(start, days)
		if days == 0 {
			if end != nil {
				t.Fatal("zero-day invitation acquired a deadline")
			}
			return
		}
		if end == nil || end.Sub(start) != time.Duration(days)*24*time.Hour {
			t.Errorf("%d-day invitation has the wrong deadline: %v", days, end)
		}
	})
}
