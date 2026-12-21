// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/airencracken/comfylib/csp"
	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/navigation"
	"github.com/airencracken/comfylib/ui"
)

// basePolicy allows the app's own stylesheets and images and nothing else:
// no script, no frames, no forms, no connections.
var basePolicy = csp.MustParse("default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")

// BasePolicy returns the strict Content-Security-Policy of the public pages.
// An app serving its own visitor page, such as a gallery, can widen a copy
// with csp.Policy.With.
func BasePolicy() csp.Policy { return basePolicy }

// SetHeaders sets the headers every public share link response carries: no
// caching, no Referer for anything the page links to, no indexing, no MIME
// sniffing, and policy as the Content-Security-Policy.
func SetHeaders(h http.Header, policy csp.Policy) {
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("X-Content-Type-Options", "nosniff")
	policy.Set(h)
}

// Allowance adds sources to one directive of the public page's policy, for
// one response. Only img-src, media-src, font-src and style-src can be
// widened, and csp.Policy.With refuses unsafe sources such as
// 'unsafe-inline' or wildcards, so a card can never allow script.
type Allowance struct {
	Directive string
	Sources   []string
}

// ErrAllowance reports an Allowance for a directive a card may not widen.
var ErrAllowance = errors.New("sharelink: a card may widen only img-src, media-src, font-src or style-src")

var widenable = map[string]bool{"img-src": true, "media-src": true, "font-src": true, "style-src": true}

// Policy returns BasePolicy widened by the allowances.
func Policy(allow []Allowance) (csp.Policy, error) {
	policy := basePolicy
	for _, a := range allow {
		if !widenable[a.Directive] {
			return csp.Policy{}, ErrAllowance
		}
		var err error
		if policy, err = policy.With(a.Directive, a.Sources...); err != nil {
			return csp.Policy{}, fmt.Errorf("sharelink: %s: %w", a.Directive, err)
		}
	}
	return policy, nil
}

// Page is how the public pages look. It carries nothing about the household:
// no site name, members or navigation.
type Page struct {
	// Lang is the page language; blank means "en".
	Lang string
	// Stylesheets are root-relative paths loaded in order, such as the
	// app's stylesheet and /static/comfyware/components.css. Anything else
	// is left out.
	Stylesheets []string
	// Palette is the site palette, or blank for none.
	Palette ui.Palette
	// Times formats dates; the zero value uses UTC, which suits visitors
	// whose timezone the app does not know.
	Times displaytime.Formatter
	// Origin is the app's public address, such as https://reader.example.
	// When it is set, pages carry the tags chat apps read to preview a link:
	// the title, source, summary and picture, never the note, the quotes,
	// the sharer or the link itself. Blank, or anything that is not a bare
	// http or https origin, leaves them out.
	Origin string
}

type pageView struct {
	Lang        string
	Attrs       template.HTMLAttr
	Stylesheets []string
	Title       string
	Message     string
	Card        *cardView
	Preview     *previewView
}

func (p Page) view(title string) pageView {
	v := pageView{Lang: "en", Attrs: ui.PaletteAttrs(p.Palette), Title: title}
	if lang := p.Lang; lang != "" && len(lang) <= 35 && only(lang, includeChars) {
		v.Lang = lang
	}
	for _, s := range p.Stylesheets {
		if u := navigation.Local(s); u != nil {
			v.Stylesheets = append(v.Stylesheets, u.String())
		}
	}
	return v
}

var pageTemplate = template.Must(template.Must(cardTemplate.Clone()).New("page").Parse(previewMarkup + `<!doctype html>` +
	`<html lang="{{.Lang}}" {{.Attrs}}><head><meta charset="utf-8">` +
	`<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark">` +
	`<meta name="robots" content="noindex, nofollow"><meta name="referrer" content="no-referrer">` +
	`<title>{{.Title}}</title>{{template "preview" .Preview}}{{range .Stylesheets}}<link rel="stylesheet" href="{{.}}">{{end}}</head>` +
	`<body class="comfy-share-page"><main class="comfy-share">` +
	`{{with .Card}}{{template "card" .}}{{else}}<section class="comfy-share-card comfy-share-gone" aria-labelledby="comfy-share-title">` +
	`<h1 id="comfy-share-title">{{.Title}}</h1><p>{{.Message}}</p></section>{{end}}` +
	`</main></body></html>`))

// Text of the neutral page, the same for every reason a link does not work.
const (
	UnavailableTitle   = "This link has expired or is no longer available"
	UnavailableMessage = "Ask whoever sent it to you for a new link."
	failedTitle        = "Something went wrong"
	failedMessage      = "The page could not be shown. Please try again later."
)

func write(w http.ResponseWriter, r *http.Request, status int, policy csp.Policy, view pageView) {
	var body bytes.Buffer
	contentType := "text/html; charset=utf-8"
	w.Header().Add("Vary", "Accept")
	if WantsText(r) {
		contentType = "text/plain; charset=utf-8"
		body.WriteString(textPreview(view))
	} else if err := pageTemplate.ExecuteTemplate(&body, "page", view); err != nil {
		status = http.StatusInternalServerError
		body.Reset()
		body.WriteString(failedTitle)
	}
	SetHeaders(w.Header(), policy)
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(body.Len()))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body.Bytes()) // the visitor went away; nothing to do
	}
}

// WriteUnavailable answers 404 with the neutral page, for every reason a link
// does not work. Apps with their own visitor page use it for failures. A HEAD
// request gets the headers alone.
func WriteUnavailable(w http.ResponseWriter, r *http.Request, page Page) {
	v := page.view(UnavailableTitle)
	v.Message = UnavailableMessage
	write(w, r, http.StatusNotFound, basePolicy, v)
}

func writeFailed(w http.ResponseWriter, r *http.Request, page Page) {
	v := page.view(failedTitle)
	v.Message = failedMessage
	write(w, r, http.StatusInternalServerError, basePolicy, v)
}

// WriteCard answers 200 with the card as a whole page, under BasePolicy
// widened by card.Allow. It returns an error, and writes nothing, when an
// allowance is refused.
func WriteCard(w http.ResponseWriter, r *http.Request, page Page, card Card) error {
	policy, err := Policy(card.Allow)
	if err != nil {
		return err
	}
	cv := card.view(page.Times, 1)
	v := page.view(cv.Title)
	v.Card = &cv
	v.Preview = cv.preview(page.Origin)
	write(w, r, http.StatusOK, policy, v)
	return nil
}

// Public serves an app's public share link route, such as
// GET /share/{token}. It answers GET and HEAD only.
type Public struct {
	// Links resolves the token. Required.
	Links *Links
	// Token reads the presented token; nil means r.PathValue("token").
	Token func(r *http.Request) string
	// Card builds what the visitor sees for a working link. Return
	// ErrUnavailable for an item that turns out to be gone. Required.
	Card func(ctx context.Context, link Link) (Card, error)
	// Page is how the pages look.
	Page Page
	// Log records server errors; nil means slog.Default.
	Log *slog.Logger
}

func (p Public) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		SetHeaders(w.Header(), basePolicy)
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	presented := ""
	if p.Token != nil {
		presented = p.Token(r)
	} else {
		presented = r.PathValue("token")
	}
	link, err := p.Links.Resolve(r.Context(), presented)
	var card Card
	if err == nil {
		card, err = p.Card(r.Context(), link)
	}
	switch {
	case errors.Is(err, ErrUnavailable):
		WriteUnavailable(w, r, p.Page)
		return
	case err != nil:
		p.logger().Error("share link: resolve", "error", err)
		writeFailed(w, r, p.Page)
		return
	}
	card.Note, card.Expires = link.Note, link.Expires
	if err := WriteCard(w, r, p.Page, card); err != nil {
		p.logger().Error("share link: card policy", "error", err)
		writeFailed(w, r, p.Page)
	}
}

func (p Public) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}
