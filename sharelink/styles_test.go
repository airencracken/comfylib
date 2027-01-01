// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"html/template"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/ui"
)

// Every comfy-share class the templates write has a rule in components.css,
// and the styles stay usable on phones and in both themes.
func TestEveryShareClassIsStyled(t *testing.T) {
	data, err := fs.ReadFile(ui.Assets(), "components.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(data)
	rec := httptest.NewRecorder()
	sharelink.WriteUnavailable(rec, httptest.NewRequest(http.MethodGet, "/", nil), sharelink.Page{})
	full := sharelink.Card{Title: "t", Source: "s", Date: t0, Summary: "x", Quotes: []string{"q"}, Note: "n", Sharer: "a", Expires: t0,
		Action: sharelink.Action{Label: "Go", URL: "/x"}, Image: sharelink.Image{URL: "/i.png"}, Join: sharelink.JoinLine{URL: "/ask"}, Body: template.HTML("<p>b</p>")}
	markup := rec.Body.String() + string(full.HTML(t0Formatter)) +
		string(sharelink.Card{Summary: "x"}.HTML(t0Formatter)) +
		string(sharelink.Form{Action: "/f", Join: sharelink.JoinChoice{Ask: true, Invite: true}, Options: []sharelink.Option{{Value: "a", Label: "A"}}}.HTML()) +
		string(sharelink.CopyPanel("https://x.example/s")) +
		string(sharelink.List{Rows: []sharelink.Row{{Link: sharelink.Link{Expires: t0.AddDate(1, 0, 0)}, RevokeURL: "/r", ItemURL: "/i"}}}.HTML()) +
		string(sharelink.List{}.HTML()) + string(sharelink.Switch{Action: "/s"}.HTML()) +
		string(sharelink.MemberLinks{RevokeAll: sharelink.RevokeAll{Action: "/r", Working: 2, Notice: "n", Error: "e"}}.HTML())
	classes := map[string]bool{}
	for _, attr := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(markup, -1) {
		for _, c := range strings.Fields(attr[1]) {
			classes[c] = true
		}
	}
	for c := range classes {
		if strings.HasPrefix(c, "comfy-share") && !strings.Contains(css, "."+c) {
			t.Errorf("class %s has no style in components.css", c)
		}
	}
	for _, want := range []string{"comfy-share-card", "comfy-share-body", "comfy-share-summary", "comfy-share-form", "comfy-share-links", "comfy-share-switch", "comfy-share-gone", "comfy-share-mine", "comfy-share-joining", "comfy-share-join", "comfy-share-places", "comfy-share-revoke-all", "comfy-share-revoke-all-form"} {
		if !classes[want] {
			t.Errorf("no template writes %s", want)
		}
	}
	for _, rule := range []string{"@media(max-width: 30rem)", ".comfy-share-page {", "color-scheme: light dark", "min-height: 44px", "unicode-bidi: isolate"} {
		if !strings.Contains(css, rule) {
			t.Errorf("components.css lacks %q", rule)
		}
	}
}

// An app's own button rule must not win over a revoke button's: red text on
// the app's accent color is unreadable.
func TestRevokeButtonsKeepTheirOwnColors(t *testing.T) {
	data, err := fs.ReadFile(ui.Assets(), "components.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`button\.comfy-share-revoke, button\.comfy-share-revoke:hover \{[^}]*background: var\(--comfy-raised\); color: var\(--comfy-danger\);`).Match(data) {
		t.Error("revoke buttons leave their background or hover to the app")
	}
}

// t0Formatter formats in UTC.
var t0Formatter = displaytime.Formatter{}
