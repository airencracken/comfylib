// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/airencracken/comfylib/autobackup"
)

func main() { os.Exit(exitCode()) }

// exitCode runs the rehearsal and returns the process status, so deferred
// cleanup finishes before main exits.
func exitCode() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

type options struct {
	app, backup, scratch, binary string
	limit                        int64
	timeout                      time.Duration
}

func readOptions(args []string, diagnostics io.Writer) (options, error) {
	var opts options
	flags := flag.NewFlagSet("comfy-rehearse-restore", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	flags.StringVar(&opts.app, "app", "", "backup application (folkweave, imvault, songstead, tidings, witmoot)")
	flags.StringVar(&opts.backup, "backup", "", "path to a completed backup")
	flags.StringVar(&opts.scratch, "scratch-dir", os.TempDir(), "parent of the private rehearsal directory")
	flags.StringVar(&opts.binary, "binary", "", "application binary (defaults to the named app on PATH)")
	flags.Int64Var(&opts.limit, "max-bytes", 5<<30, "maximum compressed and unpacked snapshot size")
	flags.DurationVar(&opts.timeout, "timeout", 30*time.Minute, "time limit for the rehearsal")
	if err := flags.Parse(args); err != nil {
		return opts, err
	}
	switch opts.app {
	case "folkweave", "imvault", "songstead", "tidings", "witmoot":
	default:
		return opts, errors.New("choose --app folkweave, imvault, songstead, tidings, or witmoot")
	}
	if opts.backup == "" || opts.limit < 1024 || opts.limit > 1<<50 || opts.timeout <= 0 || flags.NArg() != 0 {
		return opts, errors.New("provide --backup, a positive timeout and a size limit between 1024 bytes and 1 PiB")
	}
	if opts.binary == "" {
		opts.binary = opts.app
	}
	return opts, nil
}

func run(ctx context.Context, args []string, out, diagnostics io.Writer) error {
	opts, err := readOptions(args, diagnostics)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	// Root administrative commands can re-exec as a service account. Keep
	// the rehearsal under the one identity that owns the disposable files.
	if os.Geteuid() == 0 {
		return errors.New("run as an unprivileged account with read access to the backup")
	}
	if err := rehearse(ctx, opts, diagnostics); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s restore rehearsal passed. Disposable data removed.\n", opts.app)
	return err
}

func rehearse(ctx context.Context, opts options, diagnostics io.Writer) (err error) {
	program, err := exec.LookPath(opts.binary)
	if err != nil {
		return err
	}
	program, err = filepath.Abs(program)
	if err != nil {
		return err
	}
	source, err := filepath.Abs(opts.backup)
	if err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return errors.New("choose a backup directory or regular snapshot file")
	}
	parent, err := filepath.Abs(opts.scratch)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, "comfy-restore-rehearsal-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()

	args, err := appCommand(ctx, opts, source, info.IsDir(), dir)
	if err != nil {
		return err
	}
	target := filepath.Join(dir, "restored")
	command := exec.CommandContext(ctx, program, args...) // #nosec G702 -- the operator names the binary; arguments are a vector, never a shell.
	command.Dir = dir
	command.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + dir,
		"FOLKWEAVE_DATA_DIR=" + target, "IMVAULT_DATA_DIR=" + target, "SONGSTEAD_DATA_DIR=" + target,
		"TIDINGS_DATA_DIR=" + target, "WITMOOT_DATA_DIR=" + target}
	command.Stderr = diagnostics
	command.Cancel = func() error { return command.Process.Signal(syscall.SIGTERM) }
	command.WaitDelay = 2 * time.Second
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s restore rehearsal: %w", opts.app, errors.Join(err, ctx.Err()))
	}
	return nil
}

func appCommand(ctx context.Context, opts options, source string, directory bool, scratch string) ([]string, error) {
	limit := strconv.FormatInt(opts.limit, 10)
	switch opts.app {
	case "tidings":
		if !directory {
			return nil, errors.New("tidings needs a backup directory")
		}
		return []string{"rehearse-restore", "--archive", source, "--scratch-dir", scratch, "--max-bytes", limit}, nil
	case "imvault":
		if !directory {
			return nil, errors.New("imvault needs a backup directory")
		}
		input, err := stageImvaultBackup(ctx, source, scratch, opts.limit)
		if err != nil {
			return nil, err
		}
		return []string{"rehearse-restore", "--input", input, "--scratch-dir", scratch}, nil
	}

	db, err := stageDatabase(ctx, opts, source, directory, scratch)
	if err != nil {
		return nil, err
	}
	if opts.app == "folkweave" {
		return []string{"restore", "--from", db, "--data-dir", filepath.Join(scratch, "restored")}, nil
	}
	return []string{"rehearse-restore", "--input", db, "--scratch-dir", scratch, "--max-bytes", limit}, nil
}

func stageImvaultBackup(ctx context.Context, source, scratch string, limit int64) (string, error) {
	for _, name := range []string{"snapshot.tar.gz", "snapshot.tar.zst"} {
		if _, err := os.Lstat(filepath.Join(source, name)); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", err
		}
		unpacked := filepath.Join(scratch, "snapshot")
		if err := os.Mkdir(unpacked, 0o700); err != nil {
			return "", err
		}
		return unpacked, unpackBackup(ctx, source, unpacked, "imvault", []string{"imvault.db", "manifest.json", "secret.key"}, limit)
	}
	return source, nil
}

func stageDatabase(ctx context.Context, opts options, source string, directory bool, scratch string) (string, error) {
	snapshot := filepath.Join(scratch, "snapshot")
	if err := os.Mkdir(snapshot, 0o700); err != nil {
		return "", err
	}
	name := opts.app + ".db"
	db := filepath.Join(snapshot, name)
	if directory {
		files := []string{name}
		if opts.app == "witmoot" {
			files = append(files, "imvault.key")
		}
		return db, unpackBackup(ctx, source, snapshot, opts.app, files, opts.limit)
	}
	if err := copyDatabase(ctx, source, db, opts.limit); err != nil {
		return "", err
	}
	if opts.app == "witmoot" {
		return db, copyWitmootKey(ctx, filepath.Dir(source), snapshot)
	}
	return db, nil
}

func copyDatabase(ctx context.Context, source, destination string, limit int64) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(source + suffix); !errors.Is(err, os.ErrNotExist) {
			return errors.New("database has SQLite sidecars; use a completed snapshot")
		}
	}
	return autobackup.CopyPrivate(ctx, source, destination, limit)
}

func copyWitmootKey(ctx context.Context, source, dest string) error {
	const key = "imvault.key"
	err := autobackup.CopyPrivate(ctx, filepath.Join(source, key), filepath.Join(dest, key), 32)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
