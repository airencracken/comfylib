// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Upgrade changes an app's database to the schema a new version needs, after
// making a verified backup of it as it was. Daily backups do not cover this:
// the last one can be a day old, and people forget to make their own.
//
// The backup goes beside the daily ones under a name that says which version
// it is for. Daily rotation never removes it, and the interval and size limits
// of daily backups do not apply. It only has to fit on the disk.
type Upgrade struct {
	App       string // as in Config.Name
	Directory string // as in Config.Directory
	Version   string // of this program
	// Command upgrades once without a backup. A failure tells the operator to
	// run it, so it should do that and exit, never be a setting.
	Command string
	// Pending returns the schema of a database that needs an upgrade, or "" for
	// a current or empty one. It must not change anything. It can run twice.
	Pending func(context.Context) (schema string, err error)
	// Snapshot copies the database without upgrading it.
	Snapshot Snapshot
	// WithoutBackup goes ahead with no backup. Only Command should set it.
	WithoutBackup bool
	Logger        *slog.Logger

	now  func() time.Time
	free func(string) (int64, error)
}

// UpgradeBackup describes a backup made before an upgrade.
type UpgradeBackup struct {
	Path    string    // private; for owners and operators only
	From    string    // the version that last ran, or "" when not known
	Schema  string    // of the database in the backup
	To      string    // the version that made it
	Created time.Time // in UTC
	Bytes   int64     // of the compressed archive
}

// Size formats the archive's size for an owner page.
func (b UpgradeBackup) Size() string { return formatBytes(b.Bytes) }

// UpgradeError explains why a database was left alone. It names the backup
// directory, so show it to the operator only.
type UpgradeError struct {
	App, Directory, Command string
	// Need and Free are in bytes, or 0 when not known. Need is the least that
	// would do, and Free leaves out what is kept for the rest of the system.
	Need, Free int64
	Err        error
}

func (e *UpgradeError) Unwrap() error { return e.Err }

func (e *UpgradeError) Error() string {
	app := title(e.App)
	text := app + " could not back up its database before upgrading it, so the database was not changed. "
	var limit *LimitError
	switch {
	case errors.As(e.Err, &limit) || diskFull(e.Err.Error()):
		text += "There is not enough free space in " + e.Directory
		if e.Need > 0 {
			text += fmt.Sprintf(": the backup needs at least %s and can use %s", formatBytes(e.Need), formatBytes(e.Free))
		}
		text += ". Free some space, then start " + app + " again."
	case errors.Is(e.Err, fs.ErrPermission) || errors.Is(e.Err, syscall.EROFS):
		text += app + " is not allowed to write to " + e.Directory + ". Let its service account write there, then start " + app + " again."
	default:
		text += "The cause: " + e.Err.Error() + ". Fix that, then start " + app + " again."
	}
	if e.Command != "" {
		text += fmt.Sprintf(" To upgrade without a backup, stop the service and run %q once.", e.Command)
	}
	return text
}

func title(name string) string {
	if name == "" {
		return "The app"
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

const (
	upgradeKept = 2
	// reuseFor covers a service that restarts over and over because the upgrade
	// itself fails. It gets one backup an hour, not one a restart.
	reuseFor        = time.Hour
	upgradeName     = "upgrade.json"
	upgradeLock     = ".upgrade.lock"
	lastStartName   = ".last-start.json"
	maxReserve      = 256 << 20
	progressEvery   = time.Minute
	upgradeLockPoll = 100 * time.Millisecond
)

// Run calls migrate, with a verified backup first when Pending names a schema.
// Nothing is changed unless that backup is complete and on disk. Processes
// started together wait for each other, and only the first one upgrades.
// migrate also runs when nothing is pending, so it can create a new database.
func (u Upgrade) Run(ctx context.Context, migrate func(context.Context) error) error {
	if err := u.prepare(); err != nil {
		return err
	}
	schema, err := u.Pending(ctx)
	if err != nil {
		return err
	}
	if schema != "" {
		release, err := u.lock(ctx)
		if err != nil {
			return err
		}
		defer release()
		if schema, err = u.Pending(ctx); err != nil {
			return err
		}
	}
	if schema != "" {
		if err := u.protect(ctx, schema); err != nil {
			return err
		}
	}
	if err := migrate(ctx); err != nil {
		return err
	}
	if schema != "" {
		u.Logger.Info("database upgraded", "from_schema", schema, "version", u.Version)
	}
	u.recordStart()
	return nil
}

func (u *Upgrade) prepare() error {
	if err := (Config{Name: u.App, Directory: u.Directory, Keep: 1, MaxBytes: 1, CopyMaxBytes: 1}).Validate(); err != nil {
		return err
	}
	if u.Pending == nil || u.Snapshot == nil {
		return errors.New("a database upgrade needs a check and a snapshot callback")
	}
	if u.Logger == nil {
		u.Logger = slog.Default()
	}
	if u.now == nil {
		u.now = time.Now
	}
	if u.free == nil {
		u.free = freeSpace
	}
	return nil
}

func (u Upgrade) refuse(err error) error {
	return &UpgradeError{App: u.App, Directory: u.Directory, Command: u.Command, Err: err}
}

// lock keeps two starting processes from backing up and upgrading together. A
// killed process lets go of it.
func (u Upgrade) lock(ctx context.Context) (release func(), err error) {
	f, err := u.openLock()
	if err != nil {
		if u.WithoutBackup {
			// The usual reason to skip the backup is that this directory is
			// unusable. SQLite still lets only one process change the schema.
			return func() {}, nil
		}
		return nil, u.refuse(err)
	}
	said := false
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil // Closing lets go of the lock.
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return nil, u.refuse(errors.Join(err, f.Close()))
		}
		if !said {
			said = true
			u.Logger.Info("waiting for another process to upgrade the database")
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(ctx.Err(), f.Close())
		case <-time.After(upgradeLockPoll):
		}
	}
}

func (u Upgrade) openLock() (*os.File, error) {
	if err := privateDirectory(u.Directory); err != nil {
		return nil, err
	}
	return os.OpenFile(filepath.Join(u.Directory, upgradeLock), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
}

func (u Upgrade) protect(ctx context.Context, schema string) error {
	if u.WithoutBackup {
		u.Logger.Warn("upgrading the database without a backup, as asked", "from_schema", schema)
		return nil
	}
	if err := cleanupStages(u.Directory, u.stagePrefix()); err != nil {
		return u.refuse(err)
	}
	last := readLastStart(u.Directory)
	if b := u.reusable(ctx, schema, last); b != nil {
		u.Logger.Info("using the backup made by the last try", "path", b.Path)
		return nil
	}
	started := u.now()
	u.Logger.Info("backing up the database before upgrading it; this can take a few minutes", "from_schema", schema)
	stop := u.reportProgress(started)
	b, err := u.create(ctx, schema, last.Program)
	stop()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("stopped while backing up; the database was not changed: %w", ctx.Err())
		}
		return err
	}
	u.Logger.Info("backup before the upgrade verified", "path", b.Path, "bytes", b.Bytes, "took", u.now().Sub(started).Round(time.Millisecond))
	if err := pruneUpgrades(u.App, u.Directory, last.At); err != nil {
		u.Logger.Warn("remove older upgrade backups", "error", err)
	}
	return nil
}

func (u Upgrade) reportProgress(started time.Time) (stop func()) {
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(progressEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				u.Logger.Info("still backing up the database", "elapsed", u.now().Sub(started).Round(time.Second))
			}
		}
	}()
	return func() { close(done); <-finished }
}

func (u Upgrade) stagePrefix() string { return "." + u.App + "-upgrade-stage-" }

// room is how much a backup can use: all but a tenth of what is free, or all
// but 256 MiB, so the upgrade and everything else on the disk can go on.
func (u Upgrade) room() (int64, error) {
	free, err := u.free(u.Directory)
	if err != nil {
		return 0, err
	}
	return max(1, free-min(maxReserve, free/10)), nil
}

type upgradeNote struct {
	Version int       `json:"version"`
	From    string    `json:"from,omitempty"`
	Schema  string    `json:"schema"`
	To      string    `json:"to"`
	Created time.Time `json:"created"`
}

func (u Upgrade) create(ctx context.Context, schema, from string) (_ *UpgradeBackup, err error) {
	defer func() {
		if err != nil {
			err = u.refuse(err)
			u.addSizes(err)
		}
	}()
	room, err := u.room()
	if err != nil {
		return nil, err
	}
	stage, err := os.MkdirTemp(u.Directory, u.stagePrefix())
	if err != nil {
		return nil, err
	}
	// Once published, the stage has been renamed away and this does nothing.
	defer func() { err = errors.Join(err, os.RemoveAll(stage)) }()
	m, err := fillStage(ctx, stage, Config{Name: u.App, CopyMaxBytes: room}, u.Snapshot, u.room)
	if err != nil {
		return nil, err
	}
	if err := checkArchive(ctx, stage, m); err != nil {
		return nil, err
	}
	note := upgradeNote{1, from, schema, u.Version, m.Created}
	encoded, err := json.Marshal(note)
	if err != nil {
		return nil, err
	}
	if err := writePrivate(filepath.Join(stage, upgradeName), encoded); err != nil {
		return nil, err
	}
	if err := syncDirectory(stage); err != nil {
		return nil, err
	}
	output := filepath.Join(u.Directory, u.name(note)+"-"+strings.TrimPrefix(filepath.Base(stage), u.stagePrefix()))
	if err := os.Rename(stage, output); err != nil {
		return nil, err
	}
	if err := syncDirectory(u.Directory); err != nil {
		return nil, err
	}
	return note.backup(output, m), nil
}

func (u Upgrade) addSizes(err error) {
	var limit *LimitError
	var refused *UpgradeError
	if !errors.As(err, &limit) || limit.Need == 0 || !errors.As(err, &refused) {
		return
	}
	refused.Need, refused.Free = limit.Need, limit.Limit
}

func (n upgradeNote) backup(path string, m archiveManifest) *UpgradeBackup {
	return &UpgradeBackup{Path: path, From: n.From, Schema: n.Schema, To: n.To, Created: n.Created, Bytes: m.Bytes}
}

// name says what a backup is to somebody looking through the directory, as in
// tidings-before-0.36.0-from-0.35.0-20261231T090000.000000000Z.
func (u Upgrade) name(n upgradeNote) string {
	from := "schema-" + n.Schema
	if n.From != "" {
		from = n.From
	}
	return upgradePrefix(u.App) + safeName(n.To) + "-from-" + safeName(from) + "-" + n.Created.Format(stampLayout)
}

func upgradePrefix(app string) string { return app + "-before-" }

func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".+_-", r) {
			return r
		}
		return '-'
	}, s)
	if s == "" {
		return "unknown"
	}
	return s[:min(len(s), 48)]
}

func checkArchive(ctx context.Context, directory string, m archiveManifest) (err error) {
	f, err := os.Open(filepath.Join(directory, m.Archive))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	hash := sha256.New()
	n, err := io.Copy(hash, cancelReader{ctx, f})
	if err != nil {
		return err
	}
	if n != m.Bytes || hex.EncodeToString(hash.Sum(nil)) != m.SHA256 {
		return errors.New("the backup on disk does not match what was written")
	}
	return nil
}

type listedUpgrade struct {
	name     string
	note     upgradeNote
	manifest archiveManifest
}

// listUpgrades returns complete upgrade backups, newest first. It skips
// anything else, so nothing a person put there is counted or removed.
func listUpgrades(app, directory string) (found []listedUpgrade, err error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), upgradePrefix(app)) {
			continue
		}
		note, err := readNote(root, entry.Name())
		if err != nil {
			continue
		}
		m, err := readArchive(root, entry, app, note.Created)
		if err != nil {
			continue
		}
		found = append(found, listedUpgrade{entry.Name(), note, m})
	}
	slices.SortFunc(found, func(a, b listedUpgrade) int { return b.note.Created.Compare(a.note.Created) })
	return found, nil
}

func readNote(root *os.Root, directory string) (n upgradeNote, err error) {
	path := filepath.Join(directory, upgradeName)
	if _, err := regularFile(root, path, 4096); err != nil {
		return n, err
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return n, err
	}
	if err := json.Unmarshal(data, &n); err != nil {
		return n, err
	}
	if n.Version != 1 || n.Schema == "" || n.Created.IsZero() {
		return n, errors.New("invalid upgrade note")
	}
	return n, nil
}

func lastUpgrade(app, directory string) *UpgradeBackup {
	found, err := listUpgrades(app, directory)
	if err != nil || len(found) == 0 {
		return nil
	}
	return found[0].note.backup(filepath.Join(directory, found[0].name), found[0].manifest)
}

// reusable finds the backup of an earlier try at this same upgrade. One made
// before the app last ran does not count, since the data may have changed.
func (u Upgrade) reusable(ctx context.Context, schema string, last lastStart) *UpgradeBackup {
	found, err := listUpgrades(u.App, u.Directory)
	if err != nil || len(found) == 0 {
		return nil
	}
	b, age := found[0], u.now().Sub(found[0].note.Created)
	if b.note.Schema != schema || b.note.To != u.Version || age < 0 || age >= reuseFor || !b.note.Created.After(last.At) {
		return nil
	}
	path := filepath.Join(u.Directory, b.name)
	if checkArchive(ctx, path, b.manifest) != nil {
		return nil
	}
	return b.note.backup(path, b.manifest)
}

// pruneUpgrades keeps the newest backups. It also keeps the first one made
// since the app last ran: when an upgrade stops halfway and is tried again,
// that is the only copy from before it began.
func pruneUpgrades(app, directory string, lastRan time.Time) (err error) {
	found, err := listUpgrades(app, directory)
	if err != nil {
		return err
	}
	first := -1
	for i, b := range found {
		if b.note.Created.After(lastRan) {
			first = i
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	for i, b := range found {
		if i >= upgradeKept && i != first {
			if err := root.RemoveAll(b.name); err != nil {
				return err
			}
		}
	}
	return nil
}

// lastStart is the version that last opened the database, and when.
type lastStart struct {
	Version int       `json:"version"`
	Program string    `json:"program"`
	At      time.Time `json:"at"`
}

func readLastStart(directory string) (s lastStart) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return s
	}
	defer func() { _ = root.Close() }()
	if _, err := regularFile(root, lastStartName, 4096); err != nil {
		return s
	}
	data, err := root.ReadFile(lastStartName)
	if err != nil || json.Unmarshal(data, &s) != nil || s.Version != 1 {
		return lastStart{}
	}
	return s
}

// recordStart only helps to name and count backups, so a failure is not fatal.
func (u Upgrade) recordStart() {
	data, err := json.Marshal(lastStart{1, u.Version, u.now().UTC()})
	if err == nil {
		err = privateDirectory(u.Directory)
	}
	if err == nil {
		err = replacePrivate(u.Directory, lastStartName, data)
	}
	if err != nil {
		u.Logger.Warn("note which version opened the database", "error", err)
	}
}
