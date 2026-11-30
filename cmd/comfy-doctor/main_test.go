// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	t.Setenv("TIDINGS_DATA_DIR", t.TempDir())
	t.Setenv("TIDINGS_BASE_URL", "https://alice:private-value@example.org")
	t.Setenv("TIDINGS_BACKUP_INTERVAL", "0")
	for _, tc := range []struct {
		args []string
		code int
		text string
	}{
		{[]string{"--help"}, 0, "Usage"},
		{nil, 2, "Usage"},
		{[]string{"arise"}, 2, "choose imvault"},
		{[]string{"tidings"}, 1, "CHECK  Public URL"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), tc.args, &stdout, &stderr)
		output := stdout.String() + stderr.String()
		if code != tc.code || !strings.Contains(output, tc.text) || strings.Contains(output, "private-value") {
			t.Fatalf("run(%v) = %d, %q", tc.args, code, output)
		}
	}
}
