// SPDX-License-Identifier: AGPL-3.0-or-later

package displaytime

import (
	"errors"
	"time"
)

var (
	// ErrLocalTime reports a value that is not an HTML datetime-local value.
	ErrLocalTime = errors.New("enter a date and time such as 2026-12-24T18:00")
	// ErrNotFuture reports a time that is not after now.
	ErrNotFuture = errors.New("choose a time in the future")
	// ErrBeyondHorizon reports a time further ahead than allowed.
	ErrBeyondHorizon = errors.New("choose a time closer to today")
)

// localLayouts are the forms a datetime-local input submits: minutes by
// default, seconds when its step is below 60.
var localLayouts = [...]string{"2006-01-02T15:04", "2006-01-02T15:04:05"}

// ParseLocal reads an HTML datetime-local value, such as "2026-12-24T18:00"
// or "2026-12-24T18:00:30", as a wall-clock time in location and returns the
// instant it names. A nil location means UTC. Fractional seconds, time zone
// suffixes, spaces, unpadded fields, year 0 and out-of-range fields return
// ErrLocalTime.
//
// Daylight saving changes are resolved the way RFC 5545 calendars resolve
// them, so a member gets the same answer here as in their calendar app:
//
//   - A wall time skipped by a spring-forward change, such as 02:30 on the
//     night clocks jump from 02:00 to 03:00, is read with the offset in force
//     before the change. It names the instant one gap later on the clock:
//     03:30.
//   - A wall time that occurs twice when clocks fall back names the first
//     occurrence, the earlier instant.
//
// Go's time.Date leaves both choices unspecified, so they are made here
// explicitly and tested.
func ParseLocal(value string, location *time.Location) (time.Time, error) {
	if location == nil {
		location = time.UTC
	}
	if !localShape(value) {
		return time.Time{}, ErrLocalTime
	}
	wall, err := time.Parse(localLayouts[(len(value)-len(localLayouts[0]))/3], value)
	if err != nil || wall.Year() < 1 {
		return time.Time{}, ErrLocalTime
	}
	return resolveWall(wall, location), nil
}

// localShape reports whether value is laid out exactly as YYYY-MM-DDTHH:MM
// with optional :SS, every field zero-padded. time.Parse alone would also
// accept a one-digit hour.
func localShape(value string) bool {
	const shape = "dddd-dd-ddTdd:dd:dd"
	if len(value) != len(localLayouts[0]) && len(value) != len(localLayouts[1]) {
		return false
	}
	for i := 0; i < len(value); i++ {
		if shape[i] == 'd' && (value[i] < '0' || value[i] > '9') || shape[i] != 'd' && value[i] != shape[i] {
			return false
		}
	}
	return true
}

// ParseFuture is ParseLocal for scheduling: the time must lie after now, or
// it returns ErrNotFuture, and no later than now plus horizon, or it returns
// ErrBeyondHorizon. A horizon that is not positive accepts nothing.
func ParseFuture(value string, location *time.Location, now time.Time, horizon time.Duration) (time.Time, error) {
	at, err := ParseLocal(value, location)
	if err != nil {
		return time.Time{}, err
	}
	if !at.After(now) {
		return time.Time{}, ErrNotFuture
	}
	if at.After(now.Add(horizon)) {
		return time.Time{}, ErrBeyondHorizon
	}
	return at, nil
}

// resolveWall returns the instant whose wall clock in location reads like
// wall, whose fields are given in UTC.
func resolveWall(wall time.Time, location *time.Location) time.Time {
	// Every offset in force within a day either side is a candidate. Zone
	// changes are months apart, so this covers both sides of any change
	// that could affect wall.
	var offsets []int
	for _, probe := range []time.Duration{-26 * time.Hour, 0, 26 * time.Hour} {
		_, offset := wall.Add(probe).In(location).Zone()
		offsets = appendUnique(offsets, offset)
	}
	var first time.Time
	for _, offset := range offsets {
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if sameWall(candidate.In(location), wall) && (first.IsZero() || candidate.Before(first)) {
			first = candidate
		}
	}
	if !first.IsZero() {
		return first.In(location)
	}
	// No offset reproduces wall, so it falls in a gap. Read it with the
	// offset before the change: the one in force a day earlier.
	_, before := wall.Add(-26 * time.Hour).In(location).Zone()
	return wall.Add(-time.Duration(before) * time.Second).In(location)
}

func appendUnique(values []int, value int) []int {
	for _, v := range values {
		if v == value {
			return values
		}
	}
	return append(values, value)
}

func sameWall(t, wall time.Time) bool {
	y1, m1, d1 := t.Date()
	y2, m2, d2 := wall.Date()
	return y1 == y2 && m1 == m2 && d1 == d2 && t.Hour() == wall.Hour() && t.Minute() == wall.Minute() &&
		t.Second() == wall.Second()
}
