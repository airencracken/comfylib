// SPDX-License-Identifier: AGPL-3.0-or-later

package diagnostics

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInspectRedactsSettingsAndReadsBackupWithoutWrites(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDINGS_DATA_DIR", dir)
	t.Setenv("TIDINGS_BASE_URL", "https://operator:secret@example.com")
	t.Setenv("TIDINGS_ADDR", "127.0.0.1:8085")
	t.Setenv("TIDINGS_BACKUP_INTERVAL", "24h")
	backup := filepath.Join(dir, "backups")
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(backup, ".automatic-backup.json")
	const data = `{"version":1,"last_success":"2026-01-02T03:04:05Z","last_error":"secret-bearing failure"}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	checks, err := Inspect(t.Context(), "tidings", false)
	if err != nil || len(checks) != 4 || !checks[0].OK || !checks[1].OK || checks[2].OK || !checks[3].OK {
		t.Fatal(checks, err)
	}
	report := fmt.Sprint(checks)
	if strings.Contains(report, "secret") || strings.Contains(report, dir) || !strings.Contains(report, "2026-01-02T03:04:05Z") {
		t.Fatal("unexpected report", report)
	}
	given, err := os.ReadFile(path)
	if err != nil || string(given) != data {
		t.Fatal("the check modified backup state", err)
	}
}

func TestStoppedBackupsFailTheCheck(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	backup := filepath.Join(dir, "backups")
	if err := os.MkdirAll(backup, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIDINGS_DATA_DIR", dir)
	t.Setenv("TIDINGS_BASE_URL", "https://example.com")
	for data, want := range map[string]string{
		`{"version":1,"last_attempt":"2026-03-02T03:04:05Z","last_success":"2026-01-02T03:04:05Z","last_error":"/srv/secret failure"}`: "Automatic backups have stopped. The last good backup was made",
		`{"version":1,"last_attempt":"2026-03-02T03:04:05Z","last_error":"/srv/secret failure"}`:                                       "Automatic backups aren't working. No backup has been made yet.",
		`{"version":1,"last_attempt":"2026-01-02T03:04:05Z","last_success":"2026-01-02T03:04:05Z"}`:                                    "",
		`{"version":7}`: "Could not read the saved backup status.",
	} {
		if err := os.WriteFile(filepath.Join(backup, ".automatic-backup.json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		checks, err := Inspect(t.Context(), "tidings", false)
		if err != nil {
			t.Fatal(err)
		}
		got := checks[len(checks)-1]
		if got.OK != (want == "") || !strings.Contains(got.Note, want) || strings.Contains(got.Note, "secret") {
			t.Errorf("%s: %+v", data, got)
		}
	}
}

func TestProbeChecksOnlyHealthAndNeverFollowsRedirect(t *testing.T) {
	paths := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
		_, _ = fmt.Fprintln(w, "ok")
	}))
	defer server.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+"/other", http.StatusFound)
	}))
	defer redirect.Close()
	if !checkOrigin(t.Context(), server.URL, true).OK || checkOrigin(t.Context(), redirect.URL, true).OK {
		t.Fatal("health check or redirect handling failed")
	}
	close(paths)
	var visited []string
	for path := range paths {
		visited = append(visited, path)
	}
	if !reflect.DeepEqual(visited, []string{"/healthz"}) {
		t.Fatal("probe tried unexpected paths", visited)
	}
}

func TestHealthProbeRejectsAnOversizeReply(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "ok"+strings.Repeat(" ", 31))
	}))
	defer server.Close()
	if checkOrigin(t.Context(), server.URL, true).OK {
		t.Fatal("health probe accepted an oversized response")
	}
}

func FuzzOriginCheck(f *testing.F) {
	for _, raw := range []string{"", "https://example.com", "https://user:password@example.com", "file:///etc"} {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		report := checkOrigin(t.Context(), raw, false)
		if report.Name != "Public URL" || !strings.HasSuffix(report.Note, ".") {
			t.Fatal("unstructured outcome", report)
		}
	})
}
