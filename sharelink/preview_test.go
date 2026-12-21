// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/quick"

	"github.com/airencracken/comfylib/sharelink"
)

func previewHead(t *testing.T, origin string, card sharelink.Card) string {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := sharelink.WriteCard(rec, httptest.NewRequest(http.MethodGet, "/share/secret-token", nil), sharelink.Page{Origin: origin}, card); err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(rec.Body.String(), "</head>")
	return head
}

func TestLinkPreviewCarriesOnlyTheStory(t *testing.T) {
	card := sharelink.Card{Title: `Rivers "return"`, Source: "The Gazette", Summary: strings.Repeat("word ", 100), Note: "private note",
		Quotes: []string{"private quote"}, Sharer: "alice", Image: sharelink.Image{URL: "/share/abc/image", Alt: "A river"}}
	head := previewHead(t, "https://reader.example", card)
	for _, want := range []string{`property="og:title" content="Rivers &#34;return&#34;"`, `property="og:site_name" content="The Gazette"`,
		`property="og:image" content="https://reader.example/share/abc/image"`, `property="og:image:alt" content="A river"`,
		`content="summary_large_image"`, `property="og:description" content="word word`, `…"`, `content="noindex, nofollow"`} {
		if !strings.Contains(head, want) {
			t.Errorf("preview lacks %s:\n%s", want, head)
		}
	}
	for _, private := range []string{"private note", "private quote", "alice", "secret-token", "og:url"} {
		if strings.Contains(head, private) {
			t.Errorf("preview gives away %q", private)
		}
	}
	if n := strings.Count(head, "word"); n < 70 || n > 90 { // 40 words in each of two tags
		t.Error("preview description is not cut")
	}
	card.Image.URL, card.Summary = "https://images.example.com/a.jpg", ""
	head = previewHead(t, "https://reader.example", card)
	if strings.Contains(head, "og:image") || strings.Contains(head, "og:description") || !strings.Contains(head, `content="summary"`) {
		t.Error("a preview without its own picture or summary:", head)
	}
}

func TestLinkPreviewNeedsABareOrigin(t *testing.T) {
	for _, origin := range []string{"", "reader.example", "//reader.example", "javascript:alert(1)", "https://", "https://reader.example/", "https://reader.example/app",
		"https://u:p@reader.example", "https://reader.example?x=1", "https://reader.example#x", "ftp://reader.example"} {
		if head := previewHead(t, origin, sharelink.Card{Title: "T"}); strings.Contains(head, "og:") {
			t.Errorf("origin %q made a preview", origin)
		}
	}
	rec := httptest.NewRecorder()
	sharelink.WriteUnavailable(rec, httptest.NewRequest(http.MethodGet, "/", nil), sharelink.Page{Origin: "https://reader.example"})
	if strings.Contains(rec.Body.String(), "og:") {
		t.Error("a link that does not work has a preview")
	}
}

func TestLinkPreviewEscapesAnyText(t *testing.T) {
	safe := func(title, summary string) bool {
		head := previewHead(t, "https://reader.example", sharelink.Card{Title: title + `"><script>`, Summary: summary + `"><script>`})
		return !strings.Contains(head, "<script") && strings.Count(head, "og:title") == 1
	}
	if err := quick.Check(safe, nil); err != nil {
		t.Error(err)
	}
}

func TestFullStoryEndsWithTheOriginal(t *testing.T) {
	card := sharelink.Card{Title: "T", Summary: "s", Action: sharelink.Action{Label: "Read the original", URL: "https://news.example.com/a", External: true}}
	if n := strings.Count(string(card.HTML(t0Formatter)), "https://news.example.com/a"); n != 1 {
		t.Error("a short card repeats its action", n)
	}
	card.Body = template.HTML("<p>long</p>")
	if n := strings.Count(string(card.HTML(t0Formatter)), `href="https://news.example.com/a" rel="noopener noreferrer"`); n != 2 {
		t.Error("a full story should link the original at both ends", n)
	}
}
