// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/quick"
	"time"
)

var warnNow = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func failing(last time.Duration, err string) Status {
	s := Status{Name: "imvault", Enabled: true, Interval: 24 * time.Hour, MaxBytes: 10 << 30, CopyMaxBytes: 5 << 30, LastAttempt: warnNow, LastError: err}
	if last > 0 {
		s.LastSuccess = warnNow.Add(-last)
	}
	return s
}

func TestWarningOnlyWhenBackupsHaveStopped(t *testing.T) {
	t.Parallel()
	over := (&LimitError{Limit: 5 << 30, Need: 7 << 30}).Error()
	for name, test := range map[string]struct {
		change func(*Status)
		want   bool
	}{
		"working":                 {func(s *Status) { s.LastError = "" }, false},
		"working but old":         {func(s *Status) { s.LastError, s.LastSuccess = "", warnNow.Add(-90*24*time.Hour) }, false},
		"turned off":              {func(s *Status) { s.Enabled = false }, false},
		"not tried yet":           {func(s *Status) { s.LastAttempt = time.Time{} }, false},
		"one brief failure":       {func(s *Status) { s.LastSuccess = warnNow.Add(-25 * time.Hour) }, false},
		"just inside the grace":   {func(s *Status) { s.LastSuccess = warnNow.Add(-26*time.Hour + time.Second) }, false},
		"at the end of the grace": {func(s *Status) { s.LastSuccess = warnNow.Add(-26 * time.Hour) }, true},
		"never worked":            {func(s *Status) { s.LastSuccess = time.Time{} }, true},
		"over the limit at once":  {func(s *Status) { s.LastSuccess, s.LastError = warnNow.Add(-24*time.Hour), over }, true},
		"disk full at once": {func(s *Status) {
			s.LastSuccess, s.LastError = warnNow.Add(-24*time.Hour), "write: no space left on device"
		}, true},
		"the limit was raised since": {func(s *Status) { s.LastError, s.CopyMaxBytes = over, 50<<30 }, false},
		"the limit was lowered":      {func(s *Status) { s.LastError, s.CopyMaxBytes = over, 1<<30 }, true},
	} {
		s := failing(30*24*time.Hour, "unexpected EOF")
		test.change(&s)
		if got := s.Warning(warnNow); (got != nil) != test.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestWarningExplainsWhatToDo(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		status Status
		want   []string
	}{
		"copy": {failing(25*24*time.Hour, (&LimitError{Limit: 5 << 30, Need: 7 << 30}).Error()),
			[]string{"Automatic backups have stopped", "25 days ago, on December 3, 2026", "at least 7 GiB", "is 5 GiB", "set IMVAULT_BACKUP_COPY_MAX_BYTES and IMVAULT_BACKUP_MAX_BYTES to 11811160064 (11 GiB)"}},
		"copy of unknown size": {failing(30*time.Hour, (&LimitError{Limit: 5 << 30}).Error()),
			[]string{"1 day ago, on December 27, 2026", "over the limit of 5 GiB for one backup", "set IMVAULT_BACKUP_COPY_MAX_BYTES to 8589934592 (8 GiB)"}},
		"archive": {failing(2*time.Hour, (&LimitError{Archive: true, Limit: 10 << 30}).Error()),
			[]string{"made on December 28, 2026", "compressed backup is over the limit of 10 GiB", "set IMVAULT_BACKUP_MAX_BYTES to 16106127360 (15 GiB)"}},
		"disk":   {failing(48*time.Hour, "database or disk is full (13)"), []string{"2 days ago", "ran out of space", "Free some space"}},
		"other":  {failing(48*time.Hour, "open /srv/private/file: permission denied"), []string{"The last try failed", "server log"}},
		"first":  {failing(0, "unexpected EOF"), []string{"Automatic backups aren't working", "No backup has been made yet"}},
		"system": {failing(48*time.Hour, fmt.Errorf("copy: %w", syscall.ENOSPC).Error()), []string{"ran out of space"}},
		"quota":  {failing(48*time.Hour, fmt.Errorf("copy: %w", syscall.EDQUOT).Error()), []string{"ran out of space"}},
	} {
		w := test.status.Warning(warnNow)
		if w == nil {
			t.Errorf("%s: no warning", name)
			continue
		}
		text := strings.Join([]string{w.Title, w.Last, w.Cause, w.Fix}, " ")
		for _, want := range append(test.want, "set IMVAULT_BACKUP_INTERVAL to 0") {
			if !strings.Contains(text, want) {
				t.Errorf("%s: %q is missing from %q", name, want, text)
			}
		}
		if strings.Contains(text, "/srv") || strings.Contains(text, "EOF") {
			t.Errorf("%s shows the raw error: %q", name, text)
		}
	}
}

func TestLimitErrorSurvivesBeingSaved(t *testing.T) {
	t.Parallel()
	round := func(archive bool, limit, need uint64) bool {
		e := LimitError{archive, int64(limit >> 1), int64(need >> 1)}
		got := savedLimit("backup: " + e.Error() + "\nremove stage: busy")
		return got != nil && *got == e
	}
	if err := quick.Check(round, nil); err != nil {
		t.Error(err)
	}
	for _, e := range []LimitError{{false, math.MaxInt64, math.MaxInt64}, {true, 0, 0}, {false, 1, 0}} {
		if got := savedLimit(e.Error()); got == nil || *got != e {
			t.Errorf("%+v became %+v", e, got)
		}
	}
	for _, text := range []string{
		"", "over the limit", "backup is over the -5-byte copy limit", "backup is over the 5-byte photo limit",
		"backup is over the 9999999999999999999-byte copy limit", "backup is over the 99999999999999999999999-byte copy limit",
		"backup is over the 5-byte copy limit (needs 9999999999999999999 bytes)", "BACKUP IS OVER THE 5-BYTE COPY LIMIT",
	} {
		if got := savedLimit(text); got != nil {
			t.Errorf("%q became %+v", text, got)
		}
	}
}

func FuzzWarning(f *testing.F) {
	f.Add("backup is over the 5-byte copy limit (needs 7 bytes)", int64(48))
	f.Add("<script>/etc/passwd", int64(-5))
	f.Fuzz(func(t *testing.T, saved string, hours int64) {
		s := failing(0, saved)
		s.LastSuccess = warnNow.Add(time.Duration(hours%100000) * time.Hour)
		w := s.Warning(warnNow)
		if w != nil && (w.Title == "" || w.Last == "" || w.Cause == "" || w.Fix == "") {
			t.Fatalf("%q: incomplete %+v", saved, w)
		}
		if w != nil && len(saved) > 60 && strings.Contains(w.Cause+w.Fix, saved) {
			t.Fatalf("the raw error is shown: %q", saved)
		}
	})
}

// A full disk or a size limit fails the same way every time, often after
// copying gigabytes, so it must not be tried every fifteen minutes.
func TestLastingFailuresWaitForTheNextBackup(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := config(t)
	c.CopyMaxBytes = 4
	// Ignores its limit, so that the check after copying has to notice.
	writes := func(data string) Snapshot {
		return func(_ context.Context, dir string, _ int64) error {
			return errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, "app.db"), []byte(data), 0o600))
		}
	}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, test := range map[string]struct {
		snapshot Snapshot
		max      int64
		soon     bool
	}{
		"copy":    {writes("more than four bytes"), 1 << 20, false},
		"archive": {writes("ok"), 1, false},
		"disk":    {func(context.Context, string, int64) error { return fmt.Errorf("copy: %w", syscall.ENOSPC) }, 1 << 20, false},
		"other":   {func(context.Context, string, int64) error { return errors.New("database is locked") }, 1 << 20, true},
	} {
		c.MaxBytes = test.max
		r, err := New(c, test.snapshot, quiet)
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t.Context())
		s := r.Status()
		wait := time.Until(s.NextAttempt)
		if s.LastError == "" || test.soon != (wait < 16*time.Minute) || !test.soon && wait < c.Interval-time.Minute {
			t.Errorf("%s: retry in %v after %q", name, wait, s.LastError)
		}
		// A restarted server and the command-line check know the same cause.
		saved, err := ReadStatus(c)
		if err != nil {
			t.Fatal(name, err)
		}
		live, again := s.Warning(time.Now()), saved.Warning(time.Now())
		if live == nil || again == nil || *live != *again {
			t.Errorf("%s: %+v became %+v", name, live, again)
		}
	}
}

func TestReadStatusLeavesStateAlone(t *testing.T) {
	t.Parallel()
	c := config(t)
	if s, err := ReadStatus(c); !errors.Is(err, os.ErrNotExist) || !s.Enabled || s.Name != c.Name || !s.LastAttempt.IsZero() {
		t.Fatal(s, err)
	}
	if _, err := os.Stat(c.Directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reading made the directory", err)
	}
	if err := privateDirectory(c.Directory); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Directory, stateName), []byte(`{"version":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := ReadStatus(c); err == nil || s.LastError != "" {
		t.Fatal("accepted a broken state", s)
	}
}

func TestDatabaseLimitSaysHowMuchIsNeeded(t *testing.T) {
	t.Parallel()
	var over *LimitError
	if err := databaseLimit(10, 4096, 100); !errors.As(err, &over) || *over != (LimitError{Limit: 100, Need: 40960}) {
		t.Fatal(err)
	}
	for _, bad := range [][2]int64{{1, 0}, {-1, 4096}, {math.MaxInt64, 4096}} {
		if err := databaseLimit(bad[0], bad[1], 100); err == nil || errors.As(err, &over) {
			t.Error(bad, err)
		}
	}
}

// Following the advice must fix the problem, or the owner gets a second one.
func TestSuggestedLimitsFitTheData(t *testing.T) {
	t.Parallel()
	for _, need := range []int64{1, 1 << 30, 5<<30 + 1, 7 << 30, 900 << 30} {
		if got := roomFor(need); got < need+need/2 || got%(1<<30) != 0 || got-need-need/2 >= 1<<30 {
			t.Errorf("room for %d is %d", need, got)
		}
	}
	if got := roomFor(math.MaxInt64 - 1); got != math.MaxInt64 {
		t.Error("overflow", got)
	}
}
