// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"html/template"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/navigation"
	"github.com/airencracken/comfylib/plaintext"
	"github.com/airencracken/comfylib/publicweb"
)

// Longest card fields, in runes. Longer text is cut, with an ellipsis for
// the summary.
const (
	MaxTitle   = 300
	MaxSource  = 120
	MaxSharer  = 80
	MaxSummary = 2000
	MaxQuote   = 1000
	MaxQuotes  = 20
)

// Card is what a visitor sees through a link: a summary of one item, never
// the app's private content wholesale. Every text field is plain text: it is
// cleaned with plaintext and escaped, so HTML in a feed summary shows as
// text. Only Body carries markup.
type Card struct {
	// Title is the item's headline. Required.
	Title string
	// Source is a subtitle such as the publisher or the album's owner.
	Source string
	// Date is when the item was published or made; zero leaves it out.
	Date time.Time
	// Summary is plain text such as a feed's own summary. Line breaks
	// separate paragraphs.
	Summary string
	// QuotesLabel heads the quotes; blank means "Highlights".
	QuotesLabel string
	// Quotes are short passages the sharer chose to include.
	Quotes []string
	// Note is the sharer's note. The public handler fills it from the link.
	Note string
	// Sharer is the display name of the member who made the link.
	Sharer string
	// Expires is when the link stops working. The public handler fills it
	// from the link.
	Expires time.Time
	// Action is the one primary action, such as "Read the original article".
	Action Action
	// Join optionally offers the visitor a way to join, or to ask to, at the
	// foot of the page. Set it only for a link whose maker chose it
	// (Link.Asks, Link.Places) and while it would work. Chat previews and the plain-text preview never
	// carry it.
	Join JoinLine
	// Image is an optional picture beside the header. Most cards leave it
	// empty.
	Image Image
	// Body is optional full content, shown in an article layout below the
	// header instead of the summary. comfylib does not sanitize it: it must
	// be markup the app's own sanitizer produced, the same the app shows
	// signed-in members. Leave it empty for a preview card.
	Body template.HTML
	// Allow widens the public page's Content-Security-Policy for this
	// response only, for what Body needs, such as img-src for article
	// images the app serves. See Allowance.
	Allow []Allowance
}

// Action is a card's primary link.
type Action struct {
	// Label is the link text, such as "Read the original article".
	Label string
	// URL is a public web address when External is set, and a root-relative
	// path in the app otherwise. An address that fails publicweb.Parse or
	// navigation.Local renders no link.
	URL      string
	External bool
}

// JoinLine is the line at the foot of a card offering a way to join.
type JoinLine struct {
	// Text comes before the link, such as "Want to read here too?".
	Text string
	// Label is the link text; blank means "Ask to join".
	Label string
	// URL is a root-relative path in the app. Anything else, or blank,
	// renders no line.
	URL string
}

// Image is a card's optional picture. URL is a root-relative path in the app
// or a public web address; anything else renders no image. The page's
// Content-Security-Policy allows only the app's own images unless the card
// widens img-src.
type Image struct {
	URL, Alt string
}

// cardView is a Card ready for the template.
type cardView struct {
	Heading                  int
	Title, Source, Sharer    string
	QuotesLabel, ActionLabel string
	Date, DateISO            string
	Expires, ExpiresISO      string
	Summary, Note, Quotes    []string
	ActionURL, ImageURL, Alt string
	JoinText, JoinLabel      string
	JoinURL                  string
	External                 bool
	Body                     template.HTML
}

func (c Card) view(times displaytime.Formatter, heading int) cardView {
	v := cardView{
		Heading: heading,
		Title:   plaintext.Line(c.Title, MaxTitle),
		Source:  plaintext.Line(c.Source, MaxSource),
		Sharer:  plaintext.Line(c.Sharer, MaxSharer),
		Summary: paragraphs(c.Summary, MaxSummary),
		Note:    paragraphs(c.Note, MaxNote),
		Body:    c.Body,
	}
	if blank(v.Title) {
		v.Title = "Shared item"
	}
	if blank(v.Sharer) {
		v.Sharer = "a member"
	}
	v.QuotesLabel = plaintext.Line(c.QuotesLabel, MaxSource)
	if v.QuotesLabel == "" {
		v.QuotesLabel = "Highlights"
	}
	for _, q := range c.Quotes {
		if len(v.Quotes) == MaxQuotes {
			break
		}
		if q = plaintext.Line(q, MaxQuote); q != "" {
			v.Quotes = append(v.Quotes, q)
		}
	}
	if !c.Date.IsZero() {
		v.Date, v.DateISO = times.Date(c.Date), displaytime.ISO(c.Date)
	}
	if !c.Expires.IsZero() {
		v.Expires, v.ExpiresISO = times.Stamp(c.Expires), displaytime.ISO(c.Expires)
	}
	if label := plaintext.Line(c.Action.Label, MaxSource); !blank(label) {
		if u, ok := safeURL(c.Action.URL, c.Action.External); ok {
			v.ActionLabel, v.ActionURL, v.External = label, u, c.Action.External
		}
	}
	if u, ok := safeURL(c.Join.URL, false); ok {
		v.JoinURL, v.JoinText, v.JoinLabel = u, plaintext.Line(c.Join.Text, MaxSource), plaintext.Line(c.Join.Label, MaxSource)
		if blank(v.JoinLabel) {
			v.JoinLabel = "Ask to join"
		}
	}
	if u, ok := safeURL(c.Image.URL, !strings.HasPrefix(c.Image.URL, "/")); ok {
		v.ImageURL, v.Alt = u, plaintext.Line(c.Image.Alt, MaxTitle)
	}
	return v
}

// blank reports whether s shows nothing: only spaces and invisible format
// characters such as zero-width spaces.
func blank(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) }) == ""
}

// safeURL returns raw normalized if it is a public web address (external) or
// a clean root-relative path, and false otherwise.
func safeURL(raw string, external bool) (string, bool) {
	if raw == "" {
		return "", false
	}
	if external {
		u, err := publicweb.String(raw)
		return u, err == nil
	}
	u := navigation.Local(raw)
	if u == nil {
		return "", false
	}
	return u.String(), true
}

// paragraphs splits text into cleaned lines, dropping empty ones, and cuts
// the total to limit runes, ending a cut with an ellipsis.
func paragraphs(text string, limit int) []string {
	text = strings.ToValidUTF8(text, "")
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", " ", "\n", " ", "\n").Replace(text)
	var out []string
	left := limit
	for line := range strings.SplitSeq(text, "\n") {
		if left <= 0 {
			break
		}
		clean := plaintext.Line(line, left+1)
		if clean == "" {
			continue
		}
		if n := utf8.RuneCountInString(clean); n > left {
			clean = strings.TrimSpace(plaintext.Line(clean, left-1)) + "…"
			left = 0
		} else {
			left -= n
		}
		out = append(out, clean)
	}
	return out
}

var cardTemplate = template.Must(template.New("card").Parse(cardMarkup))

const cardMarkup = `{{define "rel"}}{{if .External}} rel="noopener noreferrer"{{end}}{{end}}` +
	`{{define "heading"}}{{if eq .Heading 1}}<h1 id="comfy-share-title" dir="auto">{{.Title}}</h1>{{else}}<h2 id="comfy-share-title" dir="auto">{{.Title}}</h2>{{end}}{{end}}` +
	`{{define "subheading"}}{{if eq .Heading 1}}<h2 id="comfy-share-quotes">{{.QuotesLabel}}</h2>{{else}}<h3 id="comfy-share-quotes">{{.QuotesLabel}}</h3>{{end}}{{end}}` +
	`<article class="comfy-share-card{{if .Body}} comfy-share-full{{end}}" aria-labelledby="comfy-share-title">` +
	`<header class="comfy-share-header">` +
	`{{if .ImageURL}}<img class="comfy-share-image" src="{{.ImageURL}}" alt="{{.Alt}}" loading="lazy" decoding="async" referrerpolicy="no-referrer">{{end}}` +
	`<div class="comfy-share-heading">` +
	`{{if .Source}}<p class="comfy-share-source" dir="auto">{{.Source}}</p>{{end}}` +
	`{{template "heading" .}}` +
	`{{if .Date}}<p class="comfy-share-date"><time datetime="{{.DateISO}}">{{.Date}}</time></p>{{end}}` +
	`{{if .ActionURL}}<p class="comfy-share-action"><a class="comfy-share-button" href="{{.ActionURL}}"{{template "rel" .}}>{{.ActionLabel}}</a></p>{{end}}` +
	`</div></header>` +
	`{{if .Note}}<figure class="comfy-share-note"><blockquote>{{range .Note}}<p dir="auto">{{.}}</p>{{end}}</blockquote><figcaption>Note from <bdi>{{.Sharer}}</bdi></figcaption></figure>{{end}}` +
	`{{if .Quotes}}<section class="comfy-share-quotes" aria-labelledby="comfy-share-quotes">{{template "subheading" .}}<ul>{{range .Quotes}}<li><blockquote><p dir="auto">{{.}}</p></blockquote></li>{{end}}</ul></section>{{end}}` +
	`{{if .Body}}<div class="comfy-share-body">{{.Body}}</div>{{else if .Summary}}<div class="comfy-share-summary">{{range .Summary}}<p dir="auto">{{.}}</p>{{end}}</div>{{end}}` +
	`<footer class="comfy-share-meta"><p>Shared by <bdi>{{.Sharer}}</bdi>.{{if .Expires}} This link works until <time datetime="{{.ExpiresISO}}">{{.Expires}}</time>.{{end}}</p>{{if and .Body .ActionURL}}<p><a href="{{.ActionURL}}"{{template "rel" .}}>{{.ActionLabel}}</a></p>{{end}}` +
	`{{if .JoinURL}}<p class="comfy-share-joining">{{if .JoinText}}{{.JoinText}} {{end}}<a href="{{.JoinURL}}">{{.JoinLabel}}</a></p>{{end}}</footer>` +
	`</article>`

// HTML renders the card to embed in an app page, such as a preview on the
// create form, with an h2 heading. times formats the dates; its zero value
// uses UTC.
func (c Card) HTML(times displaytime.Formatter) template.HTML {
	var out strings.Builder
	if err := cardTemplate.Execute(&out, c.view(times, 2)); err != nil {
		return ""
	}
	return template.HTML(out.String()) // #nosec G203 -- escaped by html/template; Body is the app's sanitized markup.
}
