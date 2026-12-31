# Rehearse a Comfyware restore

Run the application version you plan to use for recovery or an upgrade. The
rehearsal opens the backup, applies that binary's migrations to a disposable
copy, and checks that the result is readable. It starts no servers. It leaves
the backup in place and removes the temporary data after success or failure.

Build the command from this checkout:

```sh
go build ./cmd/comfy-rehearse-restore
```

Run it as an unprivileged account that can read the backup. The application
binary comes from `PATH` unless you pass `--binary`.

```sh
./comfy-rehearse-restore --app tidings --backup /private/backups/tidings-snapshot
./comfy-rehearse-restore --app imvault --backup /private/backups/imvault-snapshot \
  --scratch-dir /private/rehearsals
```

| App | Input | Checks |
| --- | --- | --- |
| Folkweave | Completed automatic backup directory, manual backup directory, or snapshot database | Database migrations, initialized group and integrity |
| Imvault | Completed automatic or manual backup directory | Database migrations, media inventory and checksums, and decryption of stored secrets |
| Imvault, before an upgrade | The `imvault-before-…` directory | Database migrations, integrity and references; it holds no media |
| Songstead | Completed automatic backup directory or manual snapshot database | Database migrations, integrity, references and recommendation reads |
| Tidings | Completed automatic or manual backup directory | Archive and database checksums, migrations, integrity and active owner |
| Witmoot | Completed automatic backup directory or snapshot database with a sibling `imvault.key` if connections are configured | Database migrations, integrity and decryption of stored Imvault connections |

A zstd-compressed backup needs the `zstd` command. Choose a scratch filesystem
with room for the expanded backup and its restored copy. `--max-bytes` defaults
to 5 GiB for compressed archives and SQLite snapshot inputs. An unpacked
Imvault backup uses the file sizes recorded in its own verified inventory.
Folkweave's native restore accepts database snapshots up to 5 GiB. The default
time limit is 30 minutes. Increase it with `--timeout` for large rehearsals.

A backup made [before an upgrade](upgrade-backups.md) is rehearsed like any other.

Use completed backups. A standalone copy of a running SQLite database can omit
changes in its write-ahead log. This command checks the application data stored
in the backup. To verify a full recovery, also check your service configuration
and any external credentials and storage. Overlook and ComfySSO are outside
the supported backup formats.
