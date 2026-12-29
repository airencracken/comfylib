// SPDX-License-Identifier: AGPL-3.0-or-later

// Package autobackuptest checks that an app warns its owners, and only them,
// when automatic backups stop.
package autobackuptest

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/autobackup"
)

// App is the app under test.
type App struct {
	Name string
	// Front pages carry the short warning; Settings pages the explanation.
	// The first Settings page is where the short warning links to.
	Front, Settings []string
	// Use attaches a runner to the running app.
	Use func(*autobackup.Runner)
	// Get returns a page's HTML for an owner or for an ordinary member.
	Get func(owner bool, path string) string
}

const (
	marker   = "data-comfy-backup-warning"
	rawError = "open /srv/private-backup-path: <b>permission denied</b>"
)

// Runner returns a runner whose last attempt failed with err, or worked when
// err is "", and whose last good backup was made age ago, or never when 0.
func Runner(t testing.TB, app, err string, age time.Duration) *autobackup.Runner {
	t.Helper()
	c, loadErr := autobackup.Load(app, t.TempDir(), func(string) string { return "" })
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	state := map[string]any{"version": 1, "last_attempt": time.Now().UTC(), "last_error": err}
	if age > 0 {
		state["last_success"] = time.Now().UTC().Add(-age)
	}
	data, jsonErr := json.Marshal(state)
	if jsonErr != nil {
		t.Fatal(jsonErr)
	}
	if err := os.Mkdir(c.Directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Directory, ".automatic-backup.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	r, newErr := autobackup.New(c, func(context.Context, string, int64) error { return nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if newErr != nil {
		t.Fatal(newErr)
	}
	return r
}

// CheckWarning checks the app's pages while backups have stopped, have failed
// once, are over the size limit and work.
func CheckWarning(t testing.TB, app App) {
	t.Helper()
	month := 30 * 24 * time.Hour
	over := (&autobackup.LimitError{Limit: 5 << 30, Need: 7 << 30}).Error()
	for _, test := range []struct {
		name, err string
		age       time.Duration
		stopped   bool
		explains  string
	}{
		{"stopped", rawError, month, true, "30 days ago"},
		{"never worked", rawError, 0, true, "No backup has been made yet"},
		{"over the limit", over, 24 * time.Hour, true, strings.ToUpper(app.Name) + "_BACKUP_COPY_MAX_BYTES"},
		{"failed once", rawError, time.Hour, false, "tried again soon"},
		{"working", "", time.Hour, false, ""},
	} {
		app.Use(Runner(t, app.Name, test.err, test.age))
		want := 0
		if test.stopped {
			want = 1
		}
		for _, path := range append(append([]string{}, app.Front...), app.Settings...) {
			html := app.Get(true, path)
			if got := strings.Count(html, marker); got != want {
				t.Errorf("%s, owner, %s: %d warnings, want %d", test.name, path, got, want)
			}
			if strings.Contains(html, "private-backup-path") {
				t.Errorf("%s, owner, %s shows the raw error", test.name, path)
			}
			html = app.Get(false, path)
			if strings.Contains(html, marker) || strings.Contains(html, "private-backup-path") || strings.Contains(html, "tried again soon") {
				t.Errorf("%s: a member sees it on %s", test.name, path)
			}
		}
		for _, path := range app.Settings {
			if !strings.Contains(app.Get(true, path), test.explains) {
				t.Errorf("%s: %s does not say %q", test.name, path, test.explains)
			}
		}
	}
	app.Use(Runner(t, app.Name, rawError, month))
	for _, path := range app.Front {
		checkLink(t, app, path)
	}
}

func checkLink(t testing.TB, app App, path string) {
	t.Helper()
	_, notice, _ := strings.Cut(app.Get(true, path), marker)
	_, link, _ := strings.Cut(notice, `href="`)
	link, _, _ = strings.Cut(link, `"`)
	page, id, ok := strings.Cut(link, "#")
	if !ok || page != app.Settings[0] || !strings.Contains(app.Get(true, page), `id="`+id+`"`) {
		t.Errorf("the warning on %s links to %q, which is not the backup section", path, link)
	}
}
