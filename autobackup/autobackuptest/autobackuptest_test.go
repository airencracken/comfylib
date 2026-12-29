// SPDX-License-Identifier: AGPL-3.0-or-later

package autobackuptest

import (
	"fmt"
	"html/template"
	"testing"

	"github.com/airencracken/comfylib/admin"
	"github.com/airencracken/comfylib/autobackup"
)

// recorder counts problems instead of failing the test that runs it.
type recorder struct {
	*testing.T
	problems []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.problems = append(r.problems, fmt.Sprintf(format, args...))
}

type fake struct {
	runner                      *autobackup.Runner
	leak, raw, badLink, forgets bool
}

func (f *fake) get(owner bool, path string) string {
	if !owner && !f.leak {
		return "a member's page"
	}
	status := f.runner.Status()
	var html template.HTML
	if path == "/settings" {
		html, _ = admin.BackupDetails(status)
		html = `<h2 id="backups">` + html
	} else if !f.forgets {
		href := "/settings#backups"
		if f.badLink {
			href = "/settings#elsewhere"
		}
		html, _ = admin.BackupNotice(status, href)
	}
	if f.raw {
		html += template.HTML(status.LastError) // #nosec G203 -- the mistake under test.
	}
	return string(html)
}

func TestCheckWarningCatchesEachMistake(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		app fake
		bad bool
	}{
		"right": {fake{}, false}, "members see it": {fake{leak: true}, true}, "raw error": {fake{raw: true}, true},
		"wrong link": {fake{badLink: true}, true}, "no notice": {fake{forgets: true}, true},
	} {
		r := &recorder{T: t}
		CheckWarning(r, App{Name: "tidings", Front: []string{"/"}, Settings: []string{"/settings"}, Use: func(b *autobackup.Runner) { test.app.runner = b }, Get: test.app.get})
		if (len(r.problems) > 0) != test.bad {
			t.Errorf("%s: %q", name, r.problems)
		}
	}
}
