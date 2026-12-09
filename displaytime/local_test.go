// SPDX-License-Identifier: AGPL-3.0-or-later

package displaytime

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

func zone(t *testing.T, name string) *time.Location {
	t.Helper()
	location, err := Parse(name)
	if err != nil {
		t.Fatal(err)
	}
	return location
}

func utc(year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, time.UTC)
}

func TestParseLocalReadsWallClockInTheMembersZone(t *testing.T) {
	berlin := zone(t, "Europe/Berlin")
	for _, tc := range []struct {
		value string
		want  time.Time
	}{
		{"2026-12-24T18:00", utc(2026, 12, 24, 17, 0, 0)},
		{"2027-07-01T18:00", utc(2027, 7, 1, 16, 0, 0)},
		{"2027-07-01T18:00:30", utc(2027, 7, 1, 16, 0, 30)},
		{"2028-02-29T00:00", utc(2028, 2, 28, 23, 0, 0)},
	} {
		got, err := ParseLocal(tc.value, berlin)
		if err != nil || !got.Equal(tc.want) || got.Location() != berlin {
			t.Errorf("ParseLocal(%q) = %v, %v; want %v", tc.value, got.UTC(), err, tc.want)
		}
	}
	got, err := ParseLocal("2026-12-24T18:00", nil)
	if err != nil || !got.Equal(utc(2026, 12, 24, 18, 0, 0)) {
		t.Fatal("nil location must read UTC", got, err)
	}
}

// Both daylight saving choices are deliberate; see ParseLocal.
func TestParseLocalResolvesDaylightSavingGapsForwardAndOverlapsToTheFirst(t *testing.T) {
	for _, tc := range []struct {
		name, zone, value string
		want              time.Time
		reads             string
	}{
		// Berlin springs forward 02:00 -> 03:00 on 28 March 2027.
		{"gap", "Europe/Berlin", "2027-03-28T02:30", utc(2027, 3, 28, 1, 30, 0), "2027-03-28T03:30"},
		{"gap start", "Europe/Berlin", "2027-03-28T02:00", utc(2027, 3, 28, 1, 0, 0), "2027-03-28T03:00"},
		{"before gap", "Europe/Berlin", "2027-03-28T01:59", utc(2027, 3, 28, 0, 59, 0), "2027-03-28T01:59"},
		{"after gap", "Europe/Berlin", "2027-03-28T03:00", utc(2027, 3, 28, 1, 0, 0), "2027-03-28T03:00"},
		// Berlin falls back 03:00 -> 02:00 on 31 October 2027: 02:30 happens twice.
		{"overlap", "Europe/Berlin", "2027-10-31T02:30", utc(2027, 10, 31, 0, 30, 0), "2027-10-31T02:30"},
		{"overlap start", "Europe/Berlin", "2027-10-31T02:00", utc(2027, 10, 31, 0, 0, 0), "2027-10-31T02:00"},
		{"after overlap", "Europe/Berlin", "2027-10-31T03:00", utc(2027, 10, 31, 2, 0, 0), "2027-10-31T03:00"},
		// New York: 2027-03-14 02:00 -> 03:00 and 2027-11-07 02:00 -> 01:00.
		{"us gap", "America/New_York", "2027-03-14T02:15", utc(2027, 3, 14, 7, 15, 0), "2027-03-14T03:15"},
		{"us overlap", "America/New_York", "2027-11-07T01:30", utc(2027, 11, 7, 5, 30, 0), "2027-11-07T01:30"},
		// Southern hemisphere, half-hour shift: Lord Howe 02:00 -> 02:30 on 4 October 2026.
		{"half-hour gap", "Australia/Lord_Howe", "2026-10-04T02:15", utc(2026, 10, 3, 15, 45, 0), "2026-10-04T02:45"},
		// Lord Howe 02:00 -> 01:30 on 4 April 2027.
		{"half-hour overlap", "Australia/Lord_Howe", "2027-04-04T01:45", utc(2027, 4, 3, 14, 45, 0), "2027-04-04T01:45"},
		// Samoa skipped 30 December 2011 entirely, moving from -10:00 to +14:00.
		{"skipped day", "Pacific/Apia", "2011-12-30T12:00", utc(2011, 12, 30, 22, 0, 0), "2011-12-31T12:00"},
	} {
		location := zone(t, tc.zone)
		got, err := ParseLocal(tc.value, location)
		if err != nil || !got.Equal(tc.want) || got.In(location).Format("2006-01-02T15:04") != tc.reads {
			t.Errorf("%s: ParseLocal(%q) = %v (reads %s), %v; want %v reading %s", tc.name, tc.value,
				got.UTC(), got.In(location).Format("2006-01-02T15:04"), err, tc.want, tc.reads)
		}
	}
}

func TestParseLocalRefusesAnythingButADatetimeLocalValue(t *testing.T) {
	for _, value := range []string{"", "2026-12-24", "18:00", "2026-12-24 18:00", "2026-12-24t18:00", "2026-12-24T18:00Z",
		"2026-12-24T18:00+01:00", "2026-12-24T18:00:00.000", "2026-12-24T18:00:00.5", " 2026-12-24T18:00",
		"2026-12-24T18:00 ", "2026-12-24T18:00\x00", "2026-13-01T10:00", "2026-02-29T10:00", "2026-12-32T10:00",
		"2026-12-24T24:00", "2026-12-24T18:60", "2026-12-24T18:00:60", "26-12-24T18:00", "+2026-12-24T18:00",
		"\uff12\uff10\uff12\uff16-12-24T18:00", "2026-12-24T18", "2026-1-2T3:04", strings.Repeat("9", 4096), "2026-12-24T18:00:00:00",
		"2026\u221212-24T18:00", "2026-12-24T8:00", "2026-12-24T08:0", "0000-01-01T00:00", "2026-12-24T08:00:0",
		"2026-12-24T08:00:000"} {
		if got, err := ParseLocal(value, time.UTC); !errors.Is(err, ErrLocalTime) {
			t.Errorf("ParseLocal(%q) = %v, %v; want ErrLocalTime", value, got, err)
		}
		if _, err := ParseFuture(value, time.UTC, time.Time{}, time.Hour); !errors.Is(err, ErrLocalTime) {
			t.Errorf("ParseFuture(%q) = %v; want ErrLocalTime", value, err)
		}
	}
}

func TestParseFutureEnforcesTheFutureAndTheHorizon(t *testing.T) {
	berlin := zone(t, "Europe/Berlin")
	now := utc(2026, 12, 9, 12, 0, 0) // 13:00 in Berlin
	horizon := 30 * 24 * time.Hour    // up to 2027-01-08T13:00 in Berlin
	for _, tc := range []struct {
		value string
		want  error
	}{
		{"2026-12-09T13:00", ErrNotFuture}, // exactly now
		{"2026-12-09T12:59", ErrNotFuture},
		{"2026-12-09T13:00:01", nil},
		{"2026-12-09T13:01", nil},
		{"2027-01-08T13:00", nil}, // exactly at the horizon
		{"2027-01-08T13:00:01", ErrBeyondHorizon},
		{"2028-01-01T00:00", ErrBeyondHorizon},
		{"1999-01-01T00:00", ErrNotFuture},
	} {
		got, err := ParseFuture(tc.value, berlin, now, horizon)
		if !errors.Is(err, tc.want) || (err == nil) == got.IsZero() {
			t.Errorf("ParseFuture(%q) = %v, %v; want %v", tc.value, got, err, tc.want)
		}
	}
	for _, horizon := range []time.Duration{0, -time.Hour} {
		if _, err := ParseFuture("2026-12-09T14:00", berlin, now, horizon); !errors.Is(err, ErrBeyondHorizon) {
			t.Errorf("horizon %v accepted a time: %v", horizon, err)
		}
	}
	// The member's zone decides: 12:30 has passed in Berlin, where it is
	// already 13:00, but is still ahead in UTC and in New York.
	if _, err := ParseFuture("2026-12-09T12:30", berlin, now, horizon); !errors.Is(err, ErrNotFuture) {
		t.Fatal("Berlin reading", err)
	}
	for _, location := range []*time.Location{nil, zone(t, "America/New_York")} {
		if _, err := ParseFuture("2026-12-09T12:30", location, now, horizon); err != nil {
			t.Fatal(location, err)
		}
	}
}

var propertyZones = []string{"UTC", "Europe/Berlin", "America/New_York", "Australia/Lord_Howe", "Pacific/Apia",
	"America/Sao_Paulo", "Asia/Kolkata", "Pacific/Chatham", "America/St_Johns", "Africa/Casablanca"}

// Formatting any instant as a member's wall clock and reading it back gives
// the same wall clock, and never a later instant: a repeated wall time names
// its first occurrence.
func TestParseLocalPropertyRoundTripsEveryInstant(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 8))
	start := utc(1990, 1, 1, 0, 0, 0).Unix()
	span := utc(2040, 1, 1, 0, 0, 0).Unix() - start
	for range 20000 {
		location := zone(t, propertyZones[r.IntN(len(propertyZones))])
		instant := time.Unix(start+r.Int64N(span), 0)
		value := instant.In(location).Format("2006-01-02T15:04:05")
		got, err := ParseLocal(value, location)
		if err != nil || got.In(location).Format("2006-01-02T15:04:05") != value || got.After(instant) {
			t.Fatalf("%s %s: got %v, %v (instant %v)", location, value, got.UTC(), err, instant.UTC())
		}
		if difference := instant.Sub(got); difference != 0 && difference > 3*time.Hour {
			t.Fatalf("%s %s: first occurrence %v is too far before %v", location, value, got.UTC(), instant.UTC())
		}
	}
}

// Any valid wall time resolves, and a time that does not exist moves later on
// the clock, never earlier.
func TestParseLocalPropertyNeverMovesAWallTimeBackwards(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 3))
	for range 20000 {
		location := zone(t, propertyZones[r.IntN(len(propertyZones))])
		wall := utc(1990+r.IntN(50), time.Month(1+r.IntN(12)), 1+r.IntN(28), r.IntN(24), r.IntN(60), 0)
		value := wall.Format("2006-01-02T15:04")
		got, err := ParseLocal(value, location)
		if err != nil {
			t.Fatal(value, err)
		}
		reads := got.In(location).Format("2006-01-02T15:04")
		if reads < value {
			t.Fatalf("%s %s resolved to %s, earlier on the clock", location, value, reads)
		}
		if reads != value && time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, location).
			In(location).Format("2006-01-02T15:04") == value {
			t.Fatalf("%s %s exists but resolved to %s", location, value, reads)
		}
	}
}

func FuzzParseLocal(f *testing.F) {
	for _, seed := range []string{"2026-12-24T18:00", "2027-03-28T02:30:00", "2011-12-30T12:00", "x", "2026-12-24T18:00Z"} {
		f.Add(seed)
	}
	locations := []*time.Location{time.UTC}
	for _, name := range []string{"Europe/Berlin", "Pacific/Apia", "Australia/Lord_Howe"} {
		if location, err := Parse(name); err == nil {
			locations = append(locations, location)
		}
	}
	f.Fuzz(func(t *testing.T, value string) {
		for _, location := range locations {
			got, err := ParseLocal(value, location)
			if err != nil {
				if !errors.Is(err, ErrLocalTime) || !got.IsZero() {
					t.Fatalf("ParseLocal(%q) = %v, %v", value, got, err)
				}
				continue
			}
			if len(value) != len("2006-01-02T15:04") && len(value) != len("2006-01-02T15:04:05") {
				t.Fatalf("ParseLocal accepted %q", value)
			}
		}
	})
}
