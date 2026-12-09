// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func unpackBackup(ctx context.Context, source, dest, app string, files []string, limit int64) (err error) {
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	manifest, err := openBackupFile(root, "manifest.json", 2048)
	if errors.Is(err, os.ErrNotExist) && (app == "folkweave" || app == "witmoot") {
		if err := copyDatabase(ctx, filepath.Join(source, files[0]), filepath.Join(dest, files[0]), limit); err != nil {
			return err
		}
		if app == "witmoot" {
			return copyWitmootKey(ctx, source, dest)
		}
		return nil
	}
	if err != nil {
		return err
	}
	m, err := decodeManifest(manifest, app, limit)
	err = errors.Join(err, manifest.Close())
	if err != nil {
		return err
	}
	verified, err := verifyArchive(ctx, root, m, filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, verified.Close(), os.Remove(verified.Name())) }()
	return unpackCompressed(ctx, verified, m.Archive, dest, files, app == "imvault", limit)
}

type archiveManifest struct {
	Version int       `json:"version"`
	App     string    `json:"app"`
	Created time.Time `json:"created"`
	Archive string    `json:"archive"`
	Bytes   int64     `json:"bytes"`
	SHA256  string    `json:"sha256"`
}

func decodeManifest(input io.Reader, app string, limit int64) (archiveManifest, error) {
	var m archiveManifest
	d := json.NewDecoder(io.LimitReader(input, 2049))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil {
		return m, fmt.Errorf("decode backup manifest: %w", err)
	}
	if d.Decode(new(any)) != io.EOF || m.App != app || m.Version != 1 || m.Created.IsZero() || m.Bytes < 1 || m.Bytes > limit ||
		(m.Archive != "snapshot.tar.gz" && m.Archive != "snapshot.tar.zst") {
		return m, errors.New("invalid manifest or snapshot byte cap exceeded")
	}
	return m, nil
}

func verifyArchive(ctx context.Context, root *os.Root, m archiveManifest, scratch string) (_ *os.File, err error) {
	input, err := openBackupFile(root, m.Archive, m.Bytes)
	if err != nil {
		return nil, err
	}
	verified, err := os.CreateTemp(scratch, "compressed-backup-")
	if err != nil {
		return nil, errors.Join(err, input.Close())
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, verified.Close(), os.Remove(verified.Name()))
		}
	}()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(verified, hash), io.LimitReader(rehearsalReader{ctx, input}, m.Bytes+1))
	if err = errors.Join(err, input.Close()); err != nil {
		return nil, err
	}
	if n != m.Bytes || hex.EncodeToString(hash.Sum(nil)) != m.SHA256 {
		return nil, errors.New("snapshot checksum mismatch")
	}
	if _, err := verified.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}

	return verified, nil
}

func unpackCompressed(ctx context.Context, verified *os.File, format, dest string, files []string, objects bool, limit int64) (err error) {
	if format == "snapshot.tar.gz" {
		gz, err := gzip.NewReader(verified)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, gz.Close()) }()
		return unpackFiles(ctx, gz, dest, files, objects, limit)
	}
	decompress, cancel := context.WithCancel(ctx)
	defer cancel()
	zstd, err := exec.LookPath("zstd")
	if err != nil {
		return err
	}
	command := exec.CommandContext(decompress, zstd, "-q", "-dc")
	command.Stdin = verified
	pipe, err := command.StdoutPipe()
	if err != nil {
		return err
	}
	if err := command.Start(); err != nil {
		return err
	}
	err = unpackFiles(ctx, pipe, dest, files, objects, limit)
	if err != nil {
		cancel()
	}
	return errors.Join(err, command.Wait())
}

func openBackupFile(root *os.Root, name string, limit int64) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > limit {
		return nil, fmt.Errorf("invalid backup file %s", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, errors.Join(fmt.Errorf("backup file changed while opening %s", name), f.Close())
	}
	return f, nil
}

type rehearsalReader struct {
	context.Context
	io.Reader
}

func (r rehearsalReader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func unpackFiles(ctx context.Context, input io.Reader, dest string, allowed []string, objects bool, limit int64) error {
	// tar.Reader may consume extension records and padding outside the file
	// sizes in the manifest. Bound those bytes as well as the payload.
	overhead := int64(64 << 10)
	if objects {
		overhead = 384 << 20
	}
	unpacked := &io.LimitedReader{R: rehearsalReader{ctx, input}, N: limit + overhead}
	archive := tar.NewReader(unpacked)
	seen := make(map[string]bool, len(allowed))
	remaining := limit
	for {
		h, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if seen[name] || len(seen) >= 250000 {
			return errors.New("duplicate member or too many backup members")
		}
		if err := copyMember(archive, h, dest, name, allowed, objects, remaining); err != nil {
			return err
		}
		remaining -= h.Size
		seen[name] = true
	}
	if !seen[allowed[0]] {
		return errors.New("backup does not contain its application database")
	}
	return checkArchiveTail(unpacked)
}

func copyMember(input io.Reader, h *tar.Header, dest, name string, allowed []string, objects bool, remaining int64) error {
	if !validMember(h, name, remaining) {
		return errors.New("unexpected or oversized backup member")
	}
	path := filepath.Join(dest, name)
	media := objects && (strings.HasPrefix(name, "objects/") || name == "objects")
	switch {
	case h.Typeflag == tar.TypeDir && media && h.Size == 0:
		return os.MkdirAll(path, 0o700)
	case h.Typeflag == tar.TypeReg && (slices.Contains(allowed, name) || (media && name != "objects")):
		return writeMember(input, path, h.Size)
	default:
		return errors.New("backup contains an unexpected file, directory or link")
	}
}

func validMember(h *tar.Header, name string, remaining int64) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00") || len(name) > 1024 || h.Size < 0 || h.Size > remaining {
		return false
	}
	for key := range h.PAXRecords {
		switch key {
		case "path", "size", "mtime", "atime", "ctime":
		default:
			return false
		}
	}
	return true
}

func writeMember(input io.Reader, path string, size int64) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(file, input, size)
	return errors.Join(copyErr, file.Close())
}

func checkArchiveTail(unpacked *io.LimitedReader) error {
	// Consume through EOF so gzip/zstd checks trailers as well. Tar streams
	// can end in block-alignment padding, which must be all zero.
	var tail [4096]byte
	for {
		n, err := unpacked.Read(tail[:])
		for _, b := range tail[:n] {
			if b != 0 {
				return errors.New("unexpected data after backup members")
			}
		}
		if err == io.EOF {
			if unpacked.N == 0 {
				return errors.New("backup exceeds its expanded byte limit")
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}
