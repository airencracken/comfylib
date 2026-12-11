// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/sharelink"
)

func TestParseForm(t *testing.T) {
	in, err := sharelink.ParseForm(url.Values{"lifetime": {"30"}, "note": {" Hi\r\nthere "}, "include": {"h:1", "h:3"}})
	if err != nil || in.Lifetime.Days != 30 || in.Note != "Hi\nthere" || strings.Join(in.Include, ",") != "h:1,h:3" {
		t.Fatalf("ParseForm = %+v, %v", in, err)
	}
	if in, err := sharelink.ParseForm(url.Values{}); err != nil || in.Lifetime != sharelink.DefaultLifetime() || in.Note != "" || in.Include != nil {
		t.Fatalf("an empty form = %+v, %v", in, err)
	}
	for name, tc := range map[string]struct {
		values url.Values
		want   error
	}{
		"lifetime between choices": {url.Values{"lifetime": {"14"}, "note": {"kept"}}, sharelink.ErrLifetime},
		"lifetime never":           {url.Values{"lifetime": {"0"}}, sharelink.ErrLifetime},
		"note too long":            {url.Values{"note": {strings.Repeat("x", sharelink.MaxNote+1)}}, sharelink.ErrNote},
		"note not utf8":            {url.Values{"note": {"\xff"}}, sharelink.ErrNote},
		"include garbled":          {url.Values{"include": {"<script>"}}, sharelink.ErrInclude},
		"include repeated":         {url.Values{"include": {"a", "a"}}, sharelink.ErrInclude},
		"include flood":            {url.Values{"include": manyIncludes(sharelink.MaxInclude + 1)}, sharelink.ErrInclude},
	} {
		in, err := sharelink.ParseForm(tc.values)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: ParseForm = %v, want %v", name, err, tc.want)
		}
		if name == "lifetime between choices" && in.Note != "kept" {
			t.Errorf("a form with an error lost the note: %+v", in)
		}
	}
}

func TestFormMarkup(t *testing.T) {
	html := string(sharelink.Form{Action: "/stories/42/links", CSRFField: "csrf", CSRF: "tok\"en", Note: "<b>hi</b>",
		OptionsLegend: "Highlights to include", Options: []sharelink.Option{{Value: "h:1", Label: "First <quote>", Checked: true}, {Value: "h:2", Label: "Second"}},
		Error: "This story already has 10 working links."}.HTML())
	for _, want := range []string{
		`<form class="comfy-share-form" action="/stories/42/links" method="post">`,
		`<input type="hidden" name="csrf" value="tok&#34;en">`,
		`<option value="7" selected>1 week</option>`, `<option value="365">1 year</option>`,
		`maxlength="500"`, `&lt;b&gt;hi&lt;/b&gt;</textarea>`,
		`<legend>Highlights to include</legend>`,
		`<input type="checkbox" name="include" value="h:1" checked> <span dir="auto">First &lt;quote&gt;</span>`,
		`value="h:2"> <span dir="auto">Second</span>`,
		`role="alert">This story already has 10 working links.</p>`, `<button type="submit">Make a link</button>`,
		`<label for="comfy-share-lifetime">`, `<label for="comfy-share-note">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("form lacks %q:\n%s", want, html)
		}
	}
	if strings.Count(html, "<option") != 5 || strings.Contains(html, "never") {
		t.Error("the form must offer exactly the five lifetimes and no 'never'")
	}
	selected := string(sharelink.Form{Action: "/l", Lifetime: 365, Submit: "Share"}.HTML())
	if !strings.Contains(selected, `<option value="365" selected>`) || strings.Count(selected, "selected") != 1 ||
		!strings.Contains(selected, ">Share</button>") || strings.Contains(selected, "fieldset") || strings.Contains(selected, `type="hidden"`) {
		t.Fatalf("form with a year selected:\n%s", selected)
	}
	if odd := string(sharelink.Form{Action: "/l", Lifetime: 12}.HTML()); !strings.Contains(odd, `<option value="7" selected>`) {
		t.Fatal("an unknown lifetime must select the default")
	}
	for _, bad := range []string{"", "https://evil.example/", "//evil.example/", "javascript:alert(1)", "/a/../b"} {
		if html := (sharelink.Form{Action: bad}).HTML(); html != "" {
			t.Errorf("Form with action %q rendered %s", bad, html)
		}
	}
}

func TestCopyPanel(t *testing.T) {
	link := "https://reader.example/share/tds_abc"
	html := string(sharelink.CopyPanel(link))
	for _, want := range []string{`readonly data-comfy-copy value="https://reader.example/share/tds_abc"`, "Copy this link now", "shown only once", `<label for="comfy-share-copy-url">`} {
		if !strings.Contains(html, want) {
			t.Errorf("panel lacks %q:\n%s", want, html)
		}
	}
	if html := sharelink.CopyPanel("http://192.168.1.4:8080/share/tds_x"); html == "" {
		t.Error("a household LAN address must be allowed: the link is the app's own")
	}
	for _, bad := range []string{"", "/share/x", "javascript:alert(1)", "https://u:p@reader.example/x", "https://reader.example/a b", "https://reader.example/\u202e", "ftp://x/y"} {
		if html := sharelink.CopyPanel(bad); html != "" {
			t.Errorf("CopyPanel(%q) = %s", bad, html)
		}
	}
}

func TestListMarkup(t *testing.T) {
	now := t0.Add(time.Hour)
	working := sharelink.Link{ID: 1, Key: sharelink.Key{Prefix: "abc123def456"}, Note: "for <Mum>", Created: t0, Expires: t0.AddDate(0, 0, 7)}
	expired := sharelink.Link{ID: 2, Key: sharelink.Key{Prefix: "zzz"}, Created: t0.AddDate(0, 0, -9), Expires: t0.AddDate(0, 0, -2)}
	revoked := sharelink.Link{ID: 3, Key: sharelink.Key{Prefix: "yyy"}, Created: t0, Expires: t0.AddDate(0, 0, 7), Revoked: t0.Add(time.Minute)}
	html := string(sharelink.List{Now: now, CSRFField: "csrf", CSRF: "c", Rows: []sharelink.Row{
		{Link: working, Title: "Rivers <return>", ItemURL: "/stories/42", Member: "Bob\u202e", RevokeURL: "/links/1/revoke"},
		{Link: expired, Title: "Old", RevokeURL: "/links/2/revoke"},
		{Link: revoked, Title: "", ItemURL: "javascript:alert(1)", RevokeURL: "/links/3/revoke"},
	}}.HTML())
	for _, want := range []string{
		`data-status="working"`, `data-status="expired"`, `data-status="revoked"`,
		`<a href="/stories/42" dir="auto">Rivers &lt;return&gt;</a>`, "made by <bdi>Bob</bdi>", "Works until", "Expired", "Revoked",
		`<code>abc123def456…</code>`, "for &lt;Mum&gt;", `<form action="/links/1/revoke" method="post"><input type="hidden" name="csrf" value="c">`,
		`aria-label="Revoke the link to Rivers &lt;return&gt; made Dec 10, 2026"`, `<span dir="auto">Shared item</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("list lacks %q:\n%s", want, html)
		}
	}
	if strings.Count(html, "<form") != 1 || strings.Contains(html, "/links/2/revoke") || strings.Contains(html, "javascript:") || strings.ContainsRune(html, '\u202e') {
		t.Fatalf("only the working link may have a revoke button, and bad URLs go:\n%s", html)
	}
	if empty := string(sharelink.List{}.HTML()); !strings.Contains(empty, "No share links yet.") {
		t.Fatal(empty)
	}
	if empty := string(sharelink.List{Empty: "Nothing shared"}.HTML()); !strings.Contains(empty, "Nothing shared") {
		t.Fatal(empty)
	}
	if html := string(sharelink.List{Rows: []sharelink.Row{{Link: working, RevokeURL: "//evil.example/x"}}}.HTML()); strings.Contains(html, "<form") {
		t.Fatal("an off-site revoke URL rendered a form")
	}
}

func TestSwitch(t *testing.T) {
	on := string(sharelink.Switch{Action: "/admin/sharing", CSRFField: "csrf", CSRF: "c", Enabled: true, Notice: "Saved."}.HTML())
	for _, want := range []string{`name="enabled" value="1" checked`, "stops every existing link working", `role="status">Saved.`, `name="csrf" value="c"`} {
		if !strings.Contains(on, want) {
			t.Errorf("switch lacks %q:\n%s", want, on)
		}
	}
	if off := string(sharelink.Switch{Action: "/admin/sharing", Error: "No."}.HTML()); strings.Contains(off, "checked") || !strings.Contains(off, `role="alert">No.`) {
		t.Fatal(off)
	}
	if (sharelink.Switch{Action: "https://evil.example/"}).HTML() != "" {
		t.Fatal("off-site action rendered")
	}
	if !sharelink.ParseSwitch(url.Values{"enabled": {"1"}}) || sharelink.ParseSwitch(url.Values{}) || sharelink.ParseSwitch(url.Values{"enabled": {"on"}}) {
		t.Fatal("ParseSwitch")
	}
}
