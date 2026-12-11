// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"fmt"
	"net/http"
	"strings"
	"unicode"
)

// WantsText reports an explicit request for a plain preview. A wildcard
// (including curl's default) keeps the usual browser page.
func WantsText(r *http.Request) bool {
	values := r.Header.Values("Accept")
	return len(values) == 1 && strings.EqualFold(strings.TrimSpace(values[0]), "text/plain")
}

// Only the fields already prepared for a visitor are eligible. Never turn
// HTML into terminal output or print an internal action or media address.
func textPreview(v pageView) string {
	var out strings.Builder
	fmt.Fprintln(&out, v.Title)
	if c := v.Card; c != nil {
		if c.Source != "" {
			fmt.Fprintln(&out, c.Source)
		}
		if c.Date != "" {
			fmt.Fprintln(&out, c.Date)
		}
		if len(c.Note) > 0 {
			fmt.Fprintf(&out, "\nNote from %s\n%s\n", c.Sharer, strings.Join(c.Note, "\n"))
		}
		if len(c.Quotes) > 0 {
			fmt.Fprintf(&out, "\n%s\n- %s\n", c.QuotesLabel, strings.Join(c.Quotes, "\n- "))
		}
		if c.Body == "" && len(c.Summary) > 0 {
			fmt.Fprintf(&out, "\n%s\n", strings.Join(c.Summary, "\n\n"))
		}
		if c.External && c.ActionURL != "" {
			fmt.Fprintf(&out, "\n%s\n%s\n", c.ActionLabel, c.ActionURL)
		}
		fmt.Fprintf(&out, "\nShared by %s\n", c.Sharer)
		if c.ExpiresISO != "" {
			fmt.Fprintln(&out, "Expires", c.ExpiresISO)
		}
	} else {
		fmt.Fprintln(&out, v.Message)
	}
	return strings.Map(func(r rune) rune {
		if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, out.String())
}
