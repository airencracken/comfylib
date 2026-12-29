// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackup

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// LimitError reports that a backup is over one of the configured byte limits.
// Its text is saved with the schedule, and a restarted server reads the cause
// back from it. It holds sizes only, never paths.
type LimitError struct {
	// Archive marks the compressed archive limit, not the uncompressed one.
	Archive bool
	Limit   int64
	// Need is the size the backup would have, or 0 when it is not known.
	Need int64
}

func (e *LimitError) Error() string {
	kind := "copy"
	if e.Archive {
		kind = "archive"
	}
	text := fmt.Sprintf("backup is over the %d-byte %s limit", e.Limit, kind)
	if e.Need > 0 {
		text += fmt.Sprintf(" (needs %d bytes)", e.Need)
	}
	return text
}

var limitText = regexp.MustCompile(`backup is over the (\d{1,19})-byte (copy|archive) limit(?: \(needs (\d{1,19}) bytes\))?`)

func savedLimit(text string) *LimitError {
	m := limitText.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	limit, limitOK := size(m[1])
	need, needOK := int64(0), true
	if m[3] != "" {
		need, needOK = size(m[3])
	}
	if !limitOK || !needOK {
		return nil
	}
	return &LimitError{Archive: m[2] == "archive", Limit: limit, Need: need}
}

func size(digits string) (int64, bool) {
	n, err := strconv.ParseInt(digits, 10, 64)
	return n, err == nil
}

// diskFull recognizes the system's and SQLite's wording for a full disk.
func diskFull(text string) bool {
	return strings.Contains(text, "no space left on device") || strings.Contains(text, "disk is full") || strings.Contains(text, "disk quota exceeded")
}

// lasting reports a failure that trying again soon cannot fix. Each try may
// copy gigabytes first, so these wait for the next scheduled backup.
func lasting(text string) bool { return savedLimit(text) != nil || diskFull(text) }

// overdueGrace leaves time for several retries before a failure is a warning.
const overdueGrace = 2 * time.Hour

// Warning explains to an owner that automatic backups have stopped. Its text
// contains setting names and sizes, never paths or raw errors.
type Warning struct {
	Title string // what is wrong
	Last  string // when the last good backup was made
	Cause string // why, as far as it is known
	Fix   string // what to do about it
}

// Warning returns nil while backups work, are turned off, have not been tried
// yet, or failed only briefly. Show it to owners only.
func (s Status) Warning(now time.Time) *Warning {
	if !s.Enabled || s.LastError == "" || s.LastAttempt.IsZero() {
		return nil
	}
	limit := savedLimit(s.LastError)
	if limit != nil && s.limitFor(limit) > limit.Limit {
		return nil // Raised since that attempt; the next one starts soon.
	}
	if !s.LastSuccess.IsZero() && !lasting(s.LastError) && now.Before(s.LastSuccess.Add(s.Interval+overdueGrace)) {
		return nil
	}
	w := &Warning{Title: "Automatic backups have stopped", Last: "The last good backup was made " + ago(s.LastSuccess, now) + "."}
	if s.LastSuccess.IsZero() {
		w.Title, w.Last = "Automatic backups aren't working", "No backup has been made yet."
	}
	prefix := strings.ToUpper(s.Name) + "_BACKUP_"
	switch {
	case limit != nil:
		w.Cause, w.Fix = s.explainLimit(limit, prefix)
	case diskFull(s.LastError):
		w.Cause = "The disk ran out of space during the last try."
		w.Fix = "Free some space, then restart the service to try again right away."
	default:
		w.Cause = "The last try failed."
		w.Fix = "The error is in the server log."
	}
	w.Fix += " If you don't want automatic backups, set " + prefix + "INTERVAL to 0 and restart."
	return w
}

func (s Status) limitFor(e *LimitError) int64 {
	if e.Archive {
		return s.MaxBytes
	}
	return s.CopyMaxBytes
}

func (s Status) explainLimit(e *LimitError, prefix string) (cause, fix string) {
	allowed := formatBytes(s.limitFor(e))
	room := " The disk needs room for a full copy while a backup runs."
	if e.Archive {
		return "The compressed backup is over the limit of " + allowed + ".",
			"In the service settings, set " + prefix + "MAX_BYTES to " + suggest(s.MaxBytes) + " or more, then restart." + room
	}
	cause = "The data is over the limit of " + allowed + " for one backup."
	if e.Need > 0 {
		cause = "The data needs at least " + formatBytes(e.Need) + ", and the limit for one backup is " + allowed + "."
	}
	value := roomFor(max(e.Need, s.CopyMaxBytes))
	names := prefix + "COPY_MAX_BYTES"
	// Photos hardly compress, so the archive has to be allowed as much.
	if value > s.MaxBytes {
		names += " and " + prefix + "MAX_BYTES"
	}
	return cause, "In the service settings, set " + names + " to " + suggest(max(e.Need, s.CopyMaxBytes)) + " or more, then restart." + room
}

// roomFor leaves space to grow: half as much again, in whole GiB.
func roomFor(n int64) int64 {
	const gib = 1 << 30
	if n > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return (n + n/2 + gib - 1) / gib * gib
}

func suggest(n int64) string {
	value := roomFor(n)
	return fmt.Sprintf("%d (%s)", value, formatBytes(value))
}

func ago(then, now time.Time) string {
	date := then.UTC().Format("January 2, 2006")
	switch days := int(now.Sub(then).Hours() / 24); {
	case days < 1:
		return "on " + date
	case days == 1:
		return "1 day ago, on " + date
	default:
		return fmt.Sprintf("%d days ago, on %s", days, date)
	}
}

// ReadStatus reads the saved result of the last attempt without a Runner, for
// command-line checks. A missing state file means no attempt was recorded.
func ReadStatus(c Config) (Status, error) {
	s := newStatus(c)
	saved, err := loadState(c.Directory)
	if err == nil {
		s.LastAttempt, s.LastSuccess, s.LastError = saved.LastAttempt, saved.LastSuccess, saved.LastError
	}
	return s, err
}
