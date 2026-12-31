// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeDatabase is a file whose first line is its schema.
type fakeDatabase struct {
	path     string
	schema   int
	log      *bytes.Buffer
	upgrades int
}

func newDatabase(t *testing.T, schema int) (*fakeDatabase, Upgrade) {
	t.Helper()
	d := &fakeDatabase{path: filepath.Join(t.TempDir(), "live.db"), schema: 9, log: new(bytes.Buffer)}
	d.write(t, schema, "photos and stories")
	return d, d.upgrade(filepath.Join(t.TempDir(), "backups"), "0.36.0")
}

func (d *fakeDatabase) write(t *testing.T, schema int, content string) {
	t.Helper()
	if err := os.WriteFile(d.path, []byte(strconv.Itoa(schema)+"\n"+content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (d *fakeDatabase) read() (int, string, error) {
	data, err := os.ReadFile(d.path)
	if err != nil {
		return 0, "", err
	}
	first, rest, _ := strings.Cut(string(data), "\n")
	n, err := strconv.Atoi(first)
	return n, rest, err
}

func (d *fakeDatabase) upgrade(directory, version string) Upgrade {
	return Upgrade{
		App: "tidings", Directory: directory, Version: version, Command: "tidings upgrade-database --without-backup",
		Logger: slog.New(slog.NewTextHandler(d.log, nil)),
		Pending: func(context.Context) (string, error) {
			n, _, err := d.read()
			if err != nil || n == 0 || n >= d.schema {
				return "", err
			}
			return strconv.Itoa(n), nil
		},
		Snapshot: func(ctx context.Context, dest string, limit int64) error {
			data, err := os.ReadFile(d.path)
			if err != nil {
				return err
			}
			if int64(len(data)) > limit {
				return &LimitError{Limit: limit, Need: int64(len(data))}
			}
			return errors.Join(ctx.Err(), os.Mkdir(dest, 0o700), os.WriteFile(filepath.Join(dest, "live.db"), data, 0o600))
		},
	}
}

func (d *fakeDatabase) migrate(context.Context) error {
	n, rest, err := d.read()
	if err != nil || n == d.schema {
		return err
	}
	d.upgrades++
	return os.WriteFile(d.path, []byte(strconv.Itoa(d.schema)+"\n"+rest), 0o600)
}

func content(t *testing.T, b *UpgradeBackup) string {
	t.Helper()
	out := t.TempDir()
	m := manifest(t, b.Path)
	if text, err := exec.Command("tar", "-xf", filepath.Join(b.Path, m.Archive), "-C", out).CombinedOutput(); err != nil { // #nosec G204 -- test paths
		t.Fatalf("%v: %s", err, text)
	}
	data, err := os.ReadFile(filepath.Join(out, "live.db"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func listed(t *testing.T, u Upgrade) []listedUpgrade {
	t.Helper()
	found, err := listUpgrades(u.App, u.Directory)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return found
}

func stages(t *testing.T, directory string) (found []string) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "-stage-") {
			found = append(found, e.Name())
		}
	}
	return found
}

func TestUpgradeBacksUpBeforeTheFirstChange(t *testing.T) {
	d, u := newDatabase(t, 7)
	err := u.Run(t.Context(), func(ctx context.Context) error {
		found := listed(t, u)
		if len(found) != 1 {
			t.Fatalf("%d backups when the upgrade began", len(found))
		}
		if n, _, _ := d.read(); n != 7 {
			t.Fatal("changed before the upgrade began")
		}
		return d.migrate(ctx)
	})
	if err != nil {
		t.Fatal(err)
	}
	b := lastUpgrade(u.App, u.Directory)
	if b == nil || content(t, b) != "7\nphotos and stories" || b.Schema != "7" || b.To != "0.36.0" || b.From != "" || b.Bytes <= 0 || b.Size() == "" {
		t.Fatalf("%+v", b)
	}
	if name := filepath.Base(b.Path); !strings.HasPrefix(name, "tidings-before-0.36.0-from-schema-7-20") {
		t.Fatal(name)
	}
	for _, p := range []string{u.Directory, b.Path, filepath.Join(b.Path, "manifest.json"), filepath.Join(b.Path, upgradeName), filepath.Join(u.Directory, upgradeLock), filepath.Join(u.Directory, lastStartName)} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is not private: %v", p, err)
		}
	}
	if text := d.log.String(); strings.Contains(text, "photos") || !strings.Contains(text, "backing up the database") || !strings.Contains(text, "database upgraded") {
		t.Fatal(text)
	}
	// The next version knows which one it came from.
	d.schema = 10
	next := d.upgrade(u.Directory, "0.37.0")
	if err := next.Run(t.Context(), d.migrate); err != nil {
		t.Fatal(err)
	}
	if b := lastUpgrade(u.App, u.Directory); b.From != "0.36.0" || !strings.Contains(b.Path, "tidings-before-0.37.0-from-0.36.0-") {
		t.Fatalf("%+v", b)
	}
}

func TestUpgradeLeavesCurrentAndNewDatabasesAlone(t *testing.T) {
	for _, schema := range []int{0, 9} {
		d, u := newDatabase(t, schema)
		u.Snapshot = func(context.Context, string, int64) error { t.Fatal("made a backup"); return nil }
		if err := u.Run(t.Context(), d.migrate); err != nil {
			t.Fatal(err)
		}
		if n, _, _ := d.read(); n != 9 || len(listed(t, u)) != 0 {
			t.Fatal(schema, n)
		}
	}
}

func TestUpgradeChangesNothingWhenTheBackupFails(t *testing.T) {
	broken := errors.New("the database failed its check")
	for name, c := range map[string]struct {
		change func(*testing.T, *Upgrade)
		says   []string
	}{
		"snapshot": {func(_ *testing.T, u *Upgrade) {
			u.Snapshot = func(context.Context, string, int64) error { return broken }
		}, []string{"The cause: the database failed its check"}},
		"partial snapshot": {func(_ *testing.T, u *Upgrade) {
			u.Snapshot = func(_ context.Context, dest string, _ int64) error {
				return errors.Join(os.Mkdir(dest, 0o700), os.WriteFile(filepath.Join(dest, "live.db"), []byte("half"), 0o600), syscall.ENOSPC)
			}
		}, []string{"not enough free space"}},
		"no room": {func(_ *testing.T, u *Upgrade) { u.free = func(string) (int64, error) { return 10, nil } }, []string{"not enough free space", "needs at least 20 bytes", "can use 9 bytes", "Free some space"}},
		"room shrinks": {func(_ *testing.T, u *Upgrade) {
			calls := 0
			u.free = func(string) (int64, error) { calls++; return map[int]int64{1: 1 << 20, 2: 5}[calls], nil }
		}, []string{"not enough free space"}},
		"unknown room": {func(_ *testing.T, u *Upgrade) { u.free = func(string) (int64, error) { return 0, broken } }, []string{"The cause"}},
		"file in the way": {func(t *testing.T, u *Upgrade) {
			if err := os.WriteFile(u.Directory, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, []string{"The cause"}},
		"open directory": {func(t *testing.T, u *Upgrade) {
			if err := errors.Join(os.Mkdir(u.Directory, 0o700), os.Chmod(u.Directory, 0o755)); err != nil { // #nosec G302 -- the mode under test
				t.Fatal(err)
			}
		}, []string{"private directory"}},
		"linked lock": {func(t *testing.T, u *Upgrade) {
			if err := errors.Join(os.Mkdir(u.Directory, 0o700), os.Symlink("/dev/null", filepath.Join(u.Directory, upgradeLock))); err != nil {
				t.Fatal(err)
			}
		}, []string{"The cause"}},
		"not allowed": {func(_ *testing.T, u *Upgrade) {
			u.Snapshot = func(context.Context, string, int64) error { return fmt.Errorf("write: %w", fs.ErrPermission) }
		}, []string{"not allowed to write to", "service account"}},
		"read-only": {func(_ *testing.T, u *Upgrade) {
			u.Snapshot = func(context.Context, string, int64) error { return syscall.EROFS }
		}, []string{"not allowed to write to"}},
	} {
		t.Run(name, func(t *testing.T) {
			d, u := newDatabase(t, 7)
			c.change(t, &u)
			err := u.Run(t.Context(), func(context.Context) error { t.Fatal("upgraded without a backup"); return nil })
			var refused *UpgradeError
			if !errors.As(err, &refused) {
				t.Fatal(err)
			}
			for _, want := range append(c.says, "Tidings could not back up", "the database was not changed", `run "tidings upgrade-database --without-backup" once`, u.Directory) {
				if want != u.Directory && !strings.Contains(err.Error(), want) {
					t.Errorf("%q does not say %q", err, want)
				}
			}
			if n, rest, _ := d.read(); n != 7 || rest != "photos and stories" {
				t.Fatal("the database changed")
			}
			if info, err := os.Lstat(u.Directory); err == nil && info.IsDir() {
				if left := stages(t, u.Directory); len(left) != 0 || len(listed(t, u)) != 0 {
					t.Fatal("left behind", left)
				}
				if last := readLastStart(u.Directory); last.Program != "" {
					t.Fatal("recorded a start that failed")
				}
			}
			// The way out works whatever is wrong with the backups.
			u.WithoutBackup = true
			if err := u.Run(t.Context(), d.migrate); err != nil {
				t.Fatal(err)
			}
			if n, _, _ := d.read(); n != 9 || !strings.Contains(d.log.String(), "without a backup, as asked") {
				t.Fatal("not upgraded", d.log)
			}
		})
	}
}

func TestUpgradeStopsOnErrorsThatAreNotAboutTheBackup(t *testing.T) {
	broken := errors.New("no such file")
	d, u := newDatabase(t, 7)
	pending := u.Pending
	calls := 0
	for failAt := 1; failAt <= 2; failAt++ {
		calls = 0
		u.Pending = func(ctx context.Context) (string, error) {
			if calls++; calls == failAt {
				return "", broken
			}
			return pending(ctx)
		}
		if err := u.Run(t.Context(), d.migrate); !errors.Is(err, broken) {
			t.Fatal(failAt, err)
		}
	}
	u.Pending = pending
	if err := u.Run(t.Context(), func(context.Context) error { return broken }); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if last := readLastStart(u.Directory); !last.At.IsZero() {
		t.Fatal("recorded a start that failed")
	}
	for _, bad := range []Upgrade{{}, {App: "tidings", Directory: "x"}, {App: "Tid/ings", Directory: "x", Pending: u.Pending, Snapshot: u.Snapshot}, {App: "tidings", Pending: u.Pending, Snapshot: u.Snapshot}} {
		if err := bad.Run(t.Context(), func(context.Context) error { t.Fatal("ran"); return nil }); err == nil {
			t.Fatal("accepted", bad.App)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	u.Snapshot = func(context.Context, string, int64) error { cancel(); return context.Canceled }
	u.Directory = filepath.Join(t.TempDir(), "backups")
	if err := u.Run(ctx, d.migrate); !errors.Is(err, context.Canceled) || errors.As(err, new(*UpgradeError)) || !strings.Contains(err.Error(), "not changed") {
		t.Fatal(err)
	}
}

func TestUpgradeThatFailsOverAndOverKeepsItsFirstBackup(t *testing.T) {
	d, u := newDatabase(t, 5)
	var later time.Duration
	u.now = func() time.Time { return time.Now().Add(later) }
	broken := errors.New("migration 6 is wrong")
	fail := func(context.Context) error { return broken }
	for range 20 {
		if err := u.Run(t.Context(), fail); !errors.Is(err, broken) {
			t.Fatal(err)
		}
	}
	if found := listed(t, u); len(found) != 1 {
		t.Fatalf("%d backups from one upgrade", len(found))
	}
	first := listed(t, u)[0].name
	// Later tries, and one that got a step further, never push out the original.
	for i := range 6 {
		later += reuseFor
		if i == 3 {
			d.write(t, 6, "half upgraded")
		}
		if err := u.Run(t.Context(), fail); !errors.Is(err, broken) {
			t.Fatal(err)
		}
		found := listed(t, u)
		if len(found) > upgradeKept+1 || !slices.ContainsFunc(found, func(b listedUpgrade) bool { return b.name == first }) {
			t.Fatalf("%d backups; the original must be among them", len(found))
		}
	}
	if n := len(listed(t, u)); n != upgradeKept+1 {
		t.Fatal(n)
	}
}

func TestUpgradeReusesOnlyAMatchingWholeBackup(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*testing.T, *fakeDatabase, *Upgrade)
		made   int
	}{
		"same":         {func(*testing.T, *fakeDatabase, *Upgrade) {}, 1},
		"other schema": {func(t *testing.T, d *fakeDatabase, _ *Upgrade) { d.write(t, 8, "x") }, 2},
		"other version": {func(_ *testing.T, _ *fakeDatabase, u *Upgrade) {
			u.Version = "0.36.1"
		}, 2},
		"an hour later": {func(_ *testing.T, _ *fakeDatabase, u *Upgrade) {
			u.now = func() time.Time { return time.Now().Add(reuseFor) }
		}, 2},
		"clock set back": {func(_ *testing.T, _ *fakeDatabase, u *Upgrade) {
			u.now = func() time.Time { return time.Now().Add(-time.Hour) }
		}, 2},
		"app ran since": {func(t *testing.T, _ *fakeDatabase, u *Upgrade) {
			data, err := json.Marshal(lastStart{1, "0.35.0", time.Now()})
			if err := errors.Join(err, os.WriteFile(filepath.Join(u.Directory, lastStartName), data, 0o600)); err != nil {
				t.Fatal(err)
			}
		}, 2},
		"damaged archive": {func(t *testing.T, _ *fakeDatabase, u *Upgrade) {
			b := listed(t, *u)[0]
			path := filepath.Join(u.Directory, b.name, b.manifest.Archive)
			if err := os.WriteFile(path, make([]byte, b.manifest.Bytes), 0o600); err != nil {
				t.Fatal(err)
			}
		}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			d, u := newDatabase(t, 7)
			broken := errors.New("no")
			fail := func(context.Context) error { return broken }
			made := 0
			snapshot := u.Snapshot
			u.Snapshot = func(ctx context.Context, dest string, limit int64) error { made++; return snapshot(ctx, dest, limit) }
			if err := u.Run(t.Context(), fail); !errors.Is(err, broken) {
				t.Fatal(err)
			}
			c.change(t, d, &u)
			if err := u.Run(t.Context(), fail); !errors.Is(err, broken) {
				t.Fatal(err)
			}
			if made != c.made {
				t.Fatalf("made %d backups, want %d", made, c.made)
			}
		})
	}
}

func TestDailyRotationAndUpgradeBackupsLeaveEachOtherAlone(t *testing.T) {
	d, u := newDatabase(t, 1)
	c, err := Load(u.App, filepath.Dir(u.Directory), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	c.Keep, u.Directory = 1, c.Directory
	other := filepath.Join(u.Directory, "tidings-before-i-tidied-up")
	for i := 2; i < 6; i++ {
		d.schema = i
		u.Version = fmt.Sprintf("0.%d.0", i)
		if err := u.Run(t.Context(), d.migrate); err != nil {
			t.Fatal(err)
		}
		if i == 2 {
			if err := os.Mkdir(other, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for range 3 {
			if _, err := Create(t.Context(), c, snapshot([]byte("daily"))); err != nil {
				t.Fatal(err)
			}
		}
	}
	found := listed(t, u)
	if len(found) != upgradeKept || found[0].note.To != "0.5.0" || found[1].note.To != "0.4.0" {
		t.Fatalf("%+v", found)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("removed a directory it did not make")
	}
	r, err := New(c, snapshot(nil), nil)
	if err != nil || r.Status().LastUpgrade == nil || r.Status().LastUpgrade.To != "0.5.0" {
		t.Fatal(err, r.Status().LastUpgrade)
	}
}

func TestProcessesStartedTogetherUpgradeOnce(t *testing.T) {
	d, u := newDatabase(t, 7)
	made := 0 // Guarded by the lock under test; -race would show if it were not.
	snapshot := u.Snapshot
	u.Snapshot = func(ctx context.Context, dest string, limit int64) error {
		made++
		time.Sleep(20 * time.Millisecond)
		return snapshot(ctx, dest, limit)
	}
	u.Logger = slog.New(slog.DiscardHandler)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := u.Run(t.Context(), func(ctx context.Context) error {
				if s, err := u.Pending(ctx); err != nil || s == "" {
					return err
				}
				return d.migrate(ctx)
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if made != 1 || d.upgrades != 1 || len(listed(t, u)) != 1 {
		t.Fatal(made, d.upgrades)
	}
}

func TestWaitingForAnotherUpgradeCanBeStopped(t *testing.T) {
	d, u := newDatabase(t, 7)
	if err := os.Mkdir(u.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	held, err := u.openLock()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := u.Run(ctx, d.migrate); !errors.Is(err, context.DeadlineExceeded) || d.upgrades != 0 {
		t.Fatal(err)
	}
	if !strings.Contains(d.log.String(), "waiting for another process") {
		t.Fatal(d.log)
	}
}

// TestUpgradeSurvivesBeingKilled runs the upgrade in a child process that
// kills itself at each stage, and then once more to the end.
func TestUpgradeSurvivesBeingKilled(t *testing.T) {
	if at := os.Getenv("UPGRADE_KILL_AT"); at != "" {
		killedUpgrade(t, at)
		return
	}
	for _, at := range []string{"locked", "copying", "copied", "migrating"} {
		t.Run(at, func(t *testing.T) {
			d, u := newDatabase(t, 7)
			child := exec.Command(os.Args[0], "-test.run=^TestUpgradeSurvivesBeingKilled$") // #nosec G204 -- this test binary
			child.Env = append(os.Environ(), "UPGRADE_KILL_AT="+at, "UPGRADE_DB="+d.path, "UPGRADE_DIR="+u.Directory)
			if text, err := child.CombinedOutput(); err == nil || !strings.Contains(err.Error(), "killed") {
				t.Fatalf("%v: %s", err, text)
			}
			if n, _, _ := d.read(); n != 7 {
				t.Fatal("changed")
			}
			if n := len(listed(t, u)); (n == 1) != (at == "migrating") {
				t.Fatalf("%d backups after stopping at %s", n, at)
			}
			if err := u.Run(t.Context(), d.migrate); err != nil {
				t.Fatal(err)
			}
			if left := stages(t, u.Directory); len(left) != 0 || len(listed(t, u)) != 1 || content(t, lastUpgrade(u.App, u.Directory)) != "7\nphotos and stories" {
				t.Fatal("left behind", left)
			}
		})
	}
}

func killedUpgrade(t *testing.T, at string) {
	die := func() { _ = syscall.Kill(os.Getpid(), syscall.SIGKILL); select {} }
	d := &fakeDatabase{path: os.Getenv("UPGRADE_DB"), schema: 9, log: new(bytes.Buffer)}
	u := d.upgrade(os.Getenv("UPGRADE_DIR"), "0.36.0")
	pending, snapshot, calls := u.Pending, u.Snapshot, 0
	u.Pending = func(ctx context.Context) (string, error) {
		if calls++; at == "locked" && calls == 2 {
			die()
		}
		return pending(ctx)
	}
	u.Snapshot = func(ctx context.Context, dest string, limit int64) error {
		if at == "copying" {
			_ = os.Mkdir(dest, 0o700)
			die()
		}
		return snapshot(ctx, dest, limit)
	}
	asked := 0
	u.free = func(string) (int64, error) {
		if asked++; at == "copied" && asked == 2 {
			die()
		}
		return 1 << 30, nil
	}
	t.Error(u.Run(t.Context(), func(context.Context) error { die(); return nil }))
}

func TestUpgradeIgnoresDamagedAndHostileEntries(t *testing.T) {
	d, u := newDatabase(t, 7)
	if err := u.Run(t.Context(), d.migrate); err != nil {
		t.Fatal(err)
	}
	good := listed(t, u)[0].name
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i, note := range []string{"", "{", "null", `{"version":2,"schema":"7","to":"x","created":"2099-01-01T00:00:00Z"}`, `{"version":1,"schema":"","created":"2099-01-01T00:00:00Z"}`, `{"version":1,"schema":"7","to":"x","created":"2099-01-01T00:00:00Z"}`, strings.Repeat(" ", 5000)} {
		dir := filepath.Join(u.Directory, "tidings-before-"+strconv.Itoa(i))
		if err := errors.Join(os.Mkdir(dir, 0o700), os.WriteFile(filepath.Join(dir, upgradeName), []byte(note), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	linked := filepath.Join(u.Directory, "tidings-before-linked")
	if err := errors.Join(os.Mkdir(linked, 0o700), os.Symlink(secret, filepath.Join(linked, upgradeName)), os.Symlink(good, filepath.Join(u.Directory, "tidings-before-zz"))); err != nil {
		t.Fatal(err)
	}
	if found := listed(t, u); len(found) != 1 || found[0].name != good {
		t.Fatalf("%+v", found)
	}
	for _, text := range []string{"{", "null", `{"version":9}`, `{"version":1,"at":"never"}`, strings.Repeat("a", 5000)} {
		if err := os.WriteFile(filepath.Join(u.Directory, lastStartName), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if s := readLastStart(u.Directory); s != (lastStart{}) {
			t.Fatalf("%q: %+v", text, s)
		}
	}
	if err := errors.Join(os.Remove(filepath.Join(u.Directory, lastStartName)), os.Symlink(secret, filepath.Join(u.Directory, lastStartName))); err != nil {
		t.Fatal(err)
	}
	if s := readLastStart(u.Directory); s != (lastStart{}) {
		t.Fatal("followed a link")
	}
}

func TestUpgradeNamesStayInsideTheirDirectory(t *testing.T) {
	r := rand.New(rand.NewSource(1)) // #nosec G404 -- repeatable test input
	created := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	for range 3000 {
		raw := make([]byte, r.Intn(80))
		for i := range raw {
			raw[i] = byte(r.Intn(256)) // #nosec G115 -- below 256
		}
		name := Upgrade{App: "tidings"}.name(upgradeNote{To: string(raw), From: "../" + string(raw), Schema: "7", Created: created})
		if filepath.Base(name) != name || !strings.HasPrefix(name, "tidings-before-") || len(name) > 200 || strings.ContainsAny(name, " \x00/\n") {
			t.Fatalf("%q", name)
		}
	}
	if got := safeName(""); got != "unknown" {
		t.Fatal(got)
	}
}

func TestUpgradeLeavesRoomOnTheDisk(t *testing.T) {
	for free, want := range map[int64]int64{0: 1, 100: 90, 1 << 30: 1<<30 - (1<<30)/10, 100 << 30: 100<<30 - maxReserve, math.MaxInt64: math.MaxInt64 - maxReserve} {
		u := Upgrade{free: func(string) (int64, error) { return free, nil }}
		if got, err := u.room(); err != nil || got != want {
			t.Errorf("%d free: %d, want %d", free, got, want)
		}
	}
}
