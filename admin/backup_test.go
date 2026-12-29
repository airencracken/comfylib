// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/autobackup"
)

func TestBackupWarningPages(t *testing.T) {
	t.Parallel()
	stopped := autobackup.Status{Name: "imvault", Enabled: true, Interval: 24 * time.Hour, CopyMaxBytes: 5 << 30, LastAttempt: time.Now(),
		LastSuccess: time.Now().Add(-25 * 24 * time.Hour), LastError: "open /srv/<script>: permission denied"}
	brief := stopped
	brief.LastSuccess = time.Now().Add(-time.Hour)
	fine := stopped
	fine.LastError = ""

	notice, err := BackupNotice(stopped, `/admin/settings"><script>`)
	if err != nil {
		t.Fatal(err)
	}
	details, err := BackupDetails(stopped)
	if err != nil {
		t.Fatal(err)
	}
	for html, wants := range map[string][]string{
		string(notice):  {"Automatic backups have stopped.", "25 days ago", `href="/admin/settings`, `role="status"`, "what to do"},
		string(details): {"Automatic backups have stopped.", "25 days ago", "server log", "IMVAULT_BACKUP_INTERVAL", `role="alert"`},
	} {
		for _, want := range wants {
			if !strings.Contains(html, want) {
				t.Errorf("%q is missing from %s", want, html)
			}
		}
		if strings.Contains(html, "<script>") || strings.Contains(html, "/srv") {
			t.Errorf("unsafe: %s", html)
		}
	}
	if html, err := BackupNotice(brief, "/settings"); err != nil || html != "" {
		t.Error("a brief failure is on the front page", html, err)
	}
	if html, err := BackupDetails(brief); err != nil || !strings.Contains(string(html), "tried again soon") || strings.Contains(string(html), "/srv") {
		t.Error("settings hide a brief failure", html, err)
	}
	for _, status := range []autobackup.Status{{}, fine, {LastError: "old", LastAttempt: time.Now()}} {
		notice, err := BackupNotice(status, "/settings")
		details, err2 := BackupDetails(status)
		if notice != "" || details != "" || err != nil || err2 != nil {
			t.Error("a warning without a reason", notice, details, err, err2)
		}
	}
}
