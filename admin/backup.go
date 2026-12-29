// SPDX-License-Identifier: AGPL-3.0-or-later

package admin

import (
	"bytes"
	"html/template"
	"time"

	"github.com/airencracken/comfylib/autobackup"
)

var backupTemplates = template.Must(template.New("backup").Parse(`
{{define "notice"}}<div class="comfy-notice comfy-notice-error" role="status" data-comfy-backup-warning><p><strong>{{.Warning.Title}}.</strong> {{.Warning.Last}} <a href="{{.Settings}}">See why and what to do</a></p></div>{{end}}
{{define "details"}}<div class="comfy-notice comfy-notice-error" role="alert" data-comfy-backup-warning><p><strong>{{.Title}}.</strong> {{.Last}}</p><p>{{.Cause}} {{.Fix}}</p></div>{{end}}
{{define "brief"}}<p class="comfy-notice" role="status">The last backup failed. It will be tried again soon.</p>{{end}}`))

// BackupNotice returns a short warning for the page an owner opens first, with
// a link to settings, or nothing while backups work. Call it for owners only.
func BackupNotice(status autobackup.Status, settings string) (template.HTML, error) {
	warning := status.Warning(time.Now())
	if warning == nil {
		return "", nil
	}
	return backupHTML("notice", struct {
		Warning  *autobackup.Warning
		Settings string
	}{warning, settings})
}

// BackupDetails returns the whole explanation for a settings page: why backups
// stopped and what to do, or a brief note after a failure that may pass.
func BackupDetails(status autobackup.Status) (template.HTML, error) {
	if warning := status.Warning(time.Now()); warning != nil {
		return backupHTML("details", warning)
	}
	if status.Enabled && status.LastError != "" {
		return backupHTML("brief", nil)
	}
	return "", nil
}

func backupHTML(name string, data any) (template.HTML, error) {
	var out bytes.Buffer
	if err := backupTemplates.ExecuteTemplate(&out, name, data); err != nil {
		return "", err
	}
	return template.HTML(out.String()), nil // #nosec G203 -- values are escaped by html/template above.
}
