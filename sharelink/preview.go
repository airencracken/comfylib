// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"net/url"
	"strings"

	"github.com/airencracken/comfylib/plaintext"
)

// maxPreview is how much of the summary a link preview carries, in characters.
const maxPreview = 200

// previewView is what a chat app shows for a pasted link.
type previewView struct {
	Title, Source, Description, Image, Alt string
}

const previewMarkup = `{{define "preview"}}{{with .}}<meta property="og:type" content="article"><meta property="og:title" content="{{.Title}}">` +
	`{{if .Source}}<meta property="og:site_name" content="{{.Source}}">{{end}}` +
	`{{if .Description}}<meta property="og:description" content="{{.Description}}"><meta name="description" content="{{.Description}}">{{end}}` +
	`{{if .Image}}<meta property="og:image" content="{{.Image}}">{{if .Alt}}<meta property="og:image:alt" content="{{.Alt}}">{{end}}<meta name="twitter:card" content="summary_large_image">` +
	`{{else}}<meta name="twitter:card" content="summary">{{end}}{{end}}{{end}}`

// preview is the card's link preview, or nil without a usable origin.
func (c cardView) preview(origin string) *previewView {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || origin != u.Scheme+"://"+u.Host {
		return nil
	}
	p := &previewView{Title: c.Title, Source: c.Source}
	if text := strings.Join(c.Summary, " "); text != "" {
		p.Description = plaintext.Line(text, maxPreview)
		if p.Description != text {
			p.Description += "…"
		}
	}
	// A picture elsewhere is left out: the chat app would tell that site.
	if strings.HasPrefix(c.ImageURL, "/") {
		p.Image, p.Alt = origin+c.ImageURL, c.Alt
	}
	return p
}
