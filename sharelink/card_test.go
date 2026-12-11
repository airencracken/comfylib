// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"html/template"
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/sharelink"
)

func render(c sharelink.Card) string { return string(c.HTML(displaytime.Formatter{})) }

func TestCardMarkup(t *testing.T) {
	html := render(sharelink.Card{Title: "Rivers return", Source: "The Gazette", Date: t0, Summary: "First.\n\nSecond.",
		Quotes: []string{"One", "", "Two"}, QuotesLabel: "Passages", Note: "Read this", Sharer: "Alice", Expires: t0.AddDate(0, 0, 7),
		Action: sharelink.Action{Label: "Open in Witmoot", URL: "/threads/9?from=share#top"}})
	for _, want := range []string{
		`<article class="comfy-share-card" aria-labelledby="comfy-share-title">`,
		`<h2 id="comfy-share-title" dir="auto">Rivers return</h2>`, `<h3 id="comfy-share-quotes">Passages</h3>`,
		`<p class="comfy-share-source" dir="auto">The Gazette</p>`, `<time datetime="2026-12-10T09:30:15Z">Dec 10, 2026</time>`,
		`<p dir="auto">First.</p><p dir="auto">Second.</p>`, `<li><blockquote><p dir="auto">One</p></blockquote></li><li><blockquote><p dir="auto">Two</p></blockquote></li>`,
		`<a class="comfy-share-button" href="/threads/9?from=share#top">Open in Witmoot</a>`,
		"Note from <bdi>Alice</bdi>", "This link works until",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("card lacks %q:\n%s", want, html)
		}
	}
	if strings.Contains(html, "noopener") {
		t.Error("an in-app action is marked as outbound")
	}
	bare := render(sharelink.Card{})
	for _, want := range []string{"Shared item", "Shared by <bdi>a member</bdi>."} {
		if !strings.Contains(bare, want) {
			t.Errorf("an empty card lacks %q: %s", want, bare)
		}
	}
	for _, unwanted := range []string{"<img", "comfy-share-note", "comfy-share-quotes", "comfy-share-summary", "comfy-share-body", "<time", "<a "} {
		if strings.Contains(bare, unwanted) {
			t.Errorf("an empty card has %q", unwanted)
		}
	}
}

func TestCardTimesUseTheFormatter(t *testing.T) {
	c := sharelink.Card{Title: "x", Date: t0, Expires: t0}
	tokyo := string(c.HTML(displaytime.New("Asia/Tokyo")))
	if !strings.Contains(tokyo, "Dec 10, 2026 · 18:30 JST") || !strings.Contains(tokyo, `datetime="2026-12-10T09:30:15Z"`) {
		t.Fatalf("formatted card = %s", tokyo)
	}
}

func TestCardURLs(t *testing.T) {
	for _, tc := range []struct {
		action sharelink.Action
		want   string
	}{
		{sharelink.Action{Label: "Go", URL: "https://news.example.com/a?b=1", External: true}, `href="https://news.example.com/a?b=1" rel="noopener noreferrer"`},
		{sharelink.Action{Label: "Go", URL: "HTTP://News.Example.com", External: true}, `href="http://news.example.com/" rel="noopener noreferrer"`},
		{sharelink.Action{Label: "Go", URL: "/stories/1"}, `href="/stories/1">`},
	} {
		if html := render(sharelink.Card{Action: tc.action}); !strings.Contains(html, tc.want) {
			t.Errorf("%+v: card lacks %q:\n%s", tc.action, tc.want, html)
		}
	}
	for _, bad := range []sharelink.Action{
		{Label: "Go", URL: "javascript:alert(1)", External: true},
		{Label: "Go", URL: "JaVaScRiPt:alert(1)"},
		{Label: "Go", URL: "data:text/html,<script>alert(1)</script>", External: true},
		{Label: "Go", URL: "vbscript:x", External: true},
		{Label: "Go", URL: "http://192.168.1.10/admin", External: true},
		{Label: "Go", URL: "http://127.0.0.1/", External: true},
		{Label: "Go", URL: "http://[::1]/", External: true},
		{Label: "Go", URL: "http://localhost/", External: true},
		{Label: "Go", URL: "http://nas.local/", External: true},
		{Label: "Go", URL: "http://169.254.169.254/latest", External: true},
		{Label: "Go", URL: "https://user:pass@example.com/", External: true},
		{Label: "Go", URL: "https://example.com:8443/", External: true},
		{Label: "Go", URL: "//evil.example.com/"},
		{Label: "Go", URL: "/\\evil.example.com"},
		{Label: "Go", URL: "https://news.example.com/"},
		{Label: "Go", URL: "/stories/../admin"},
		{Label: "Go", URL: "/a\u202e"},
		{Label: "Go", URL: "https://news.example.com/\x00", External: true},
		{Label: "Go", URL: ""},
		{Label: "", URL: "https://news.example.com/", External: true},
		{Label: "\u202e\u200b ", URL: "https://news.example.com/", External: true},
	} {
		if html := render(sharelink.Card{Action: bad}); strings.Contains(html, "<a ") || strings.Contains(html, "comfy-share-action") {
			t.Errorf("%+v rendered a link:\n%s", bad, html)
		}
	}
	for _, tc := range []struct {
		image sharelink.Image
		ok    bool
	}{
		{sharelink.Image{URL: "/thumbs/1.jpg", Alt: "A river"}, true},
		{sharelink.Image{URL: "https://images.example.com/1.jpg"}, true},
		{sharelink.Image{URL: "javascript:alert(1)"}, false},
		{sharelink.Image{URL: "data:image/png;base64,AAAA"}, false},
		{sharelink.Image{URL: "http://10.0.0.5/1.jpg"}, false},
		{sharelink.Image{URL: "//evil.example.com/1.jpg"}, false},
	} {
		html := render(sharelink.Card{Image: tc.image})
		if strings.Contains(html, "<img") != tc.ok {
			t.Errorf("%+v: image shown = %v:\n%s", tc.image, !tc.ok, html)
		}
		if tc.ok && !strings.Contains(html, `referrerpolicy="no-referrer"`) {
			t.Errorf("%+v: image sends a referrer", tc.image)
		}
	}
}

func TestCardEscapesAdversarialText(t *testing.T) {
	evil := "<script>alert(1)</script><img src=x onerror=alert(1)>\"'&"
	html := render(sharelink.Card{Title: evil, Source: evil, Summary: evil, Quotes: []string{evil}, Note: evil, Sharer: evil,
		QuotesLabel: evil, Action: sharelink.Action{Label: evil, URL: "/x"}, Image: sharelink.Image{URL: "/i.png", Alt: evil}})
	for _, unwanted := range []string{"<script", "<img src=x", "\" onerror"} {
		if strings.Contains(html, unwanted) {
			t.Fatalf("card contains %q:\n%s", unwanted, html)
		}
	}
	if !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("HTML in text fields must show as text:\n%s", html)
	}
	// Bidi overrides, isolates and control characters never reach the page.
	tricky := "Alice\u202e\u2066\u0000\u0007\u200f\ufeff evil.exe\r\nline"
	html = render(sharelink.Card{Title: tricky, Source: tricky, Summary: tricky, Quotes: []string{tricky}, Note: tricky, Sharer: tricky})
	for _, r := range []rune{'\u202e', '\u2066', '\u0000', '\u0007', '\ufeff', '\r'} {
		if strings.ContainsRune(html, r) {
			t.Errorf("card contains %U", r)
		}
	}
	if strings.Contains(html, "\xff") || !utf8.ValidString(render(sharelink.Card{Title: "bad \xff\xfe utf8", Summary: "\xff"})) {
		t.Error("card is not valid UTF-8")
	}
}

func TestCardCapsLongFields(t *testing.T) {
	long := strings.Repeat("\u00e9", 5000)
	quotes := make([]string, 50)
	for i := range quotes {
		quotes[i] = "q"
	}
	html := render(sharelink.Card{Title: long, Summary: long + "\n" + long, Quotes: quotes, Note: long})
	if n := strings.Count(html, "<li>"); n != sharelink.MaxQuotes {
		t.Errorf("card shows %d quotes, want %d", n, sharelink.MaxQuotes)
	}
	start := strings.Index(html, `<div class="comfy-share-summary">`)
	summary := html[start : strings.Index(html[start:], "</div>")+start]
	if n := strings.Count(summary, "\u00e9"); n != sharelink.MaxSummary-1 || !strings.Contains(summary, "\u2026") {
		t.Errorf("summary keeps %d runes, want %d and an ellipsis", n, sharelink.MaxSummary-1)
	}
	if strings.Count(summary, "<p") != 1 {
		t.Error("a paragraph past the summary limit was kept")
	}
	h := html[strings.Index(html, "<h2"):strings.Index(html, "</h2>")]
	if n := strings.Count(h, "\u00e9"); n != sharelink.MaxTitle {
		t.Errorf("the title keeps %d runes, want %d", n, sharelink.MaxTitle)
	}
}

var cardTags = map[string]bool{"article": true, "header": true, "div": true, "p": true, "h2": true, "h3": true, "time": true,
	"figure": true, "blockquote": true, "figcaption": true, "bdi": true, "section": true, "ul": true, "li": true, "footer": true}

var anyTag = regexp.MustCompile(`<(/?)([^ >]*)`)

// Property: whatever text the app passes, the card holds only its own
// elements and keeps no bidi override.
func TestCardTextNeverBecomesMarkup(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	pieces := []string{"<", ">", "&", "\"", "'", "<x-evil>", "</article>", "<p>", "javascript:", "\u202e", "\u2067", "\n", "\x00", "\u00e9", "a", " ", "]]>", "<!--"}
	for range 1000 {
		var b strings.Builder
		for range r.IntN(30) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		s := b.String()
		html := render(sharelink.Card{Title: s, Source: s, Summary: s, Quotes: []string{s}, Note: s, Sharer: s, QuotesLabel: s})
		for _, m := range anyTag.FindAllStringSubmatch(html, -1) {
			if !cardTags[m[2]] {
				t.Fatalf("text %q made the element %q:\n%s", s, m[0], html)
			}
		}
		if strings.ContainsRune(html, '\u202e') || strings.ContainsRune(html, '\u2067') || strings.ContainsRune(html, 0) {
			t.Fatalf("text %q left a control character in:\n%s", s, html)
		}
	}
}

func TestCardBodyIsTheAppsMarkup(t *testing.T) {
	html := render(sharelink.Card{Title: "x", Summary: "Preview text", Quotes: []string{"Q"},
		Body: template.HTML(`<p>Already <strong>sanitized</strong></p>`)})
	if !strings.Contains(html, `<div class="comfy-share-body"><p>Already <strong>sanitized</strong></p></div>`) {
		t.Fatalf("body missing:\n%s", html)
	}
	if strings.Contains(html, "Preview text") || !strings.Contains(html, "Q") {
		t.Fatal("with a body the summary goes and the highlights stay")
	}
	if strings.Index(html, "comfy-share-quotes") > strings.Index(html, "comfy-share-body") {
		t.Fatal("highlights should come before the full text")
	}
}
