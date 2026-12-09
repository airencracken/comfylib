// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/autobackup"
)

func TestUnpackAutomaticSnapshot(t *testing.T) {
	ctx := t.Context()
	for _, compressor := range []string{"gzip", "available compressor"} {
		t.Run(compressor, func(t *testing.T) {
			if compressor == "gzip" {
				t.Setenv("PATH", t.TempDir())
			}
			config := autobackup.Config{Name: "witmoot", Directory: filepath.Join(t.TempDir(), "backups"), Keep: 1, MaxBytes: 1 << 20, CopyMaxBytes: 1 << 20}
			archive, err := autobackup.Create(ctx, config, func(_ context.Context, dir string, _ int64) error {
				if err := os.Mkdir(dir, 0o700); err != nil {
					return err
				}
				if err := os.WriteFile(filepath.Join(dir, "witmoot.db"), []byte("sample database"), 0o600); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(dir, "imvault.key"), bytes.Repeat([]byte{42}, 32), 0o600)
			})
			if err != nil {
				t.Fatal(err)
			}
			dst := t.TempDir()
			if err := unpackBackup(ctx, archive, dst, "witmoot", []string{"witmoot.db", "imvault.key"}, 1<<20); err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(dst, "witmoot.db")
			got, err := os.ReadFile(db)
			if err != nil || string(got) != "sample database" {
				t.Fatal(string(got), err)
			}
			got, err = os.ReadFile(filepath.Join(dst, "imvault.key"))
			if err != nil || !bytes.Equal(got, bytes.Repeat([]byte{42}, 32)) {
				t.Fatal("key lost during rehearsal", err)
			}
			fi, err := os.Stat(db)
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatal("snapshot was exposed", err)
			}
			if err := unpackBackup(ctx, archive, t.TempDir(), "songstead", []string{"songstead.db"}, 1<<20); err == nil {
				t.Fatal("wrong application's backup accepted")
			}
		})
	}
}

func TestUnpackRejectsTampering(t *testing.T) {
	ctx := t.Context()
	regular := tar.Header{Name: "songstead.db", Typeflag: tar.TypeReg, Size: 4, Mode: 0o600}
	for _, tc := range []struct {
		name    string
		headers []tar.Header
		tail    []byte
		limit   int64
	}{
		{name: "path traversal", headers: []tar.Header{{Name: "../stolen.db", Typeflag: tar.TypeReg, Size: 4}}},
		{name: "absolute path", headers: []tar.Header{{Name: "/tmp/stolen.db", Typeflag: tar.TypeReg, Size: 4}}},
		{name: "duplicate members", headers: []tar.Header{regular, regular}},
		{name: "missing database"},
		{name: "symlink", headers: []tar.Header{{Name: "songstead.db", Typeflag: tar.TypeSymlink, Linkname: "elsewhere"}}},
		{name: "hardlink", headers: []tar.Header{{Name: "songstead.db", Typeflag: tar.TypeLink, Linkname: "elsewhere"}}},
		{name: "oversized", headers: []tar.Header{regular}, limit: 3},
		{name: "unexpected tail", headers: []tar.Header{regular}, tail: []byte("hidden")},
		{name: "unbounded tail", headers: []tar.Header{regular}, tail: make([]byte, 70<<10), limit: 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := testArchive(t, tc.headers, tc.tail)
			dest := t.TempDir()
			if tc.limit == 0 {
				tc.limit = 1 << 20
			}
			if err := unpackFiles(ctx, bytes.NewReader(archive), dest, []string{"songstead.db"}, false, tc.limit); err == nil {
				t.Fatal("unsafe archive accepted")
			}
		})
	}
	data := testArchive(t, []tar.Header{regular}, nil)
	source := t.TempDir()
	file := filepath.Join(source, "snapshot.tar.gz")
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := z.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(compressed.Bytes())
	manifest, err := json.Marshal(map[string]any{
		"version": 1, "app": "songstead", "created": "2026-01-01T00:00:00Z",
		"archive": "snapshot.tar.gz", "bytes": compressed.Len(), "sha256": fmt.Sprintf("%x", hash),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	compressed.Bytes()[0] ^= 1
	if err := os.WriteFile(file, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := unpackBackup(ctx, source, dest, "songstead", []string{"songstead.db"}, 1<<20); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatal("tampered backup accepted", err)
	}
	if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
		t.Fatal("bytes were extracted before checksum passed", files, err)
	}
}

func testArchive(t *testing.T, headers []tar.Header, tail []byte) []byte {
	t.Helper()
	var data bytes.Buffer
	w := tar.NewWriter(&data)
	for _, header := range headers {
		if err := w.WriteHeader(&header); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(bytes.Repeat([]byte("x"), int(header.Size))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data.Write(tail)
	return data.Bytes()
}

func TestControllerSeparatesLiveConfigurationAndCleansScratch(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("rehearsals require an unprivileged user")
	}
	parent := t.TempDir()
	marker := filepath.Join(parent, "live")
	if err := os.Mkdir(marker, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(parent, "database;with spaces.db")
	if err := os.WriteFile(backup, []byte("original database"), 0o600); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	t.Setenv("SONGSTEAD_DATA_DIR", marker)
	t.Setenv("SONGSTEAD_WITMOOT_URL", "https://production.example.org")
	for _, outcome := range []string{"success", "failure", "timeout"} {
		t.Run(outcome, func(t *testing.T) {
			child := filepath.Join(t.TempDir(), "test-app")
			script := `#!/bin/sh
test "$1" = rehearse-restore && test "$2" = --input && test "$4" = --scratch-dir || exit 4
test -z "$SONGSTEAD_WITMOOT_URL" && test "$SONGSTEAD_DATA_DIR" = "$5/restored" || exit 5
test -f "$3" && test "$(cat "$3")" = 'original database' || exit 6
printf 'child operator diagnostic\n' >&2
printf 'disposable write' > "$3"
`
			switch outcome {
			case "success":
				script += "exit 0\n"
			case "failure":
				script += "exit 7\n"
			case "timeout":
				script += "exec sleep 10\n"
			}
			if err := os.WriteFile(child, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			var output, diagnostics bytes.Buffer
			args := []string{"--app", "songstead", "--backup", backup, "--binary", child, "--scratch-dir", scratch}
			if outcome == "timeout" {
				args = append(args, "--timeout", "300ms")
			}
			err := run(t.Context(), args, &output, &diagnostics)
			if (err == nil) != (outcome == "success") ||
				strings.Contains(output.String(), "passed") != (outcome == "success") ||
				!strings.Contains(diagnostics.String(), "child operator diagnostic") {
				t.Fatalf("%s returned %v (%s, %s)", outcome, err, &output, &diagnostics)
			}
			if outcome == "timeout" && !strings.Contains(err.Error(), "deadline exceeded") {
				t.Fatal("timeout was not detected", err)
			}
			if current, err := os.ReadFile(backup); err != nil || string(current) != "original database" {
				t.Fatal("input was modified", err)
			}
			for _, dir := range []string{scratch, marker} {
				if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
					t.Fatal("live or disposable data directory was left altered", files, err)
				}
			}
		})
	}
	if err := os.WriteFile(backup+"-wal", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), []string{"--app", "songstead", "--backup", backup, "--binary", "true", "--scratch-dir", scratch}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "sidecars") {
		t.Fatal("database with WAL sidecar accepted", err)
	}
}

func TestUnpackImvaultInventoryAndMedia(t *testing.T) {
	cfg := autobackup.Config{
		Name: "imvault", Directory: filepath.Join(t.TempDir(), "backups"),
		Keep: 1, MaxBytes: 1 << 20, CopyMaxBytes: 1 << 20,
	}
	media := filepath.Join("objects", "orig", strings.Repeat("a", 104)+".png")
	files := map[string]string{"manifest.json": "inner manifest", "secret.key": "private key", "imvault.db": "database", media: "private photo"}
	source, err := autobackup.Create(t.Context(), cfg, func(_ context.Context, temp string, _ int64) error {
		for name, content := range files {
			file := filepath.Join(temp, name)
			if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	staged, err := stageImvaultBackup(t.Context(), source, t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(staged, name))
		if err != nil || string(got) != want {
			t.Fatalf("unpacking %s returned %q, %v", name, got, err)
		}
	}
}
