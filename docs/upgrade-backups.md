# Backups before an upgrade

`autobackup.Upgrade` makes a verified backup of an app's database before the app
changes its schema. If it cannot, nothing is changed and the app stops with a
message that says why and what to do.

```go
u := autobackup.Upgrade{
	App: "tidings", Directory: filepath.Join(dataDir, "backups"), Version: version,
	Command:       "tidings upgrade-database --without-backup",
	Pending:       pendingSchema, // reads only
	Snapshot:      snapshot,      // as for daily backups
	WithoutBackup: withoutBackup,
	Logger:        logger,
}
err := u.Run(ctx, migrate)
```

- `Pending` returns the schema an older database has, or `""` for a current or new
  one. It must not change anything.
- `Snapshot` copies and checks the database without migrating it. Leave out what
  a migration does not change. Imvault copies its database but not its photos.
- `migrate` runs whether or not anything was pending, so it can also create a new
  database.

Use it wherever the app opens its live database, account commands included,
because any of them can be the first to run after an upgrade. Restores,
rehearsals and tests open disposable copies and do not need it.

## What an app adds

- A command for `Command` that sets `WithoutBackup`, upgrades and exits. Do not
  make it a setting: a setting stays on for the next upgrade. The command should
  refuse to run beside the server.
- Signal handling before the database opens, so a stop during the backup is clean.
- Time in the container's health check. Docker counts failures after
  `--start-period`; `15m` leaves room, and the first success ends it. A systemd
  unit with `Type=simple` and the OpenRC scripts do not wait for the app to answer.
- `Status.LastUpgrade` on the owner's backup page.

## What it promises

- The backup is complete, read back, checked and on disk before `migrate` starts.
- Its name says which version it is for and which one it came from, such as
  `tidings-before-0.37.0-from-0.36.0-20270110T090000.000000000Z-123`. When the
  version it came from was not recorded, the name has the schema instead.
- `snapshot.tar.zst` (or `.gz`) and `manifest.json` are the same as in a daily
  backup, so versions from before this existed can restore it. `upgrade.json` has
  the versions and schema.
- It is made even when daily backups are off, and their size limits do not apply.
  Those stop routine copies from growing without anybody noticing. This is one
  copy, and refusing it would stop the app. It may use the free space on the disk
  except the smaller of 256 MiB and a tenth.
- The newest two are kept. The first one since the app last ran is kept too, so
  repeated failures never remove the only copy from before the upgrade. Daily
  rotation leaves them all alone.
- A service that keeps restarting makes at most one an hour.
- A process killed at any point leaves the database as it was or as `migrate` left
  it. The next start removes the unfinished copy.
- Processes that start together wait for each other. One backs up and upgrades.
- Logs have paths, sizes and versions, never content. Files are private.

An app whose migrations run in several transactions can stop halfway through an
upgrade. The backup is still from before the first of them.
