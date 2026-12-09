// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"html/template"
	"strings"
)

// CollageMaxTiles is the most thumbnails a collage shows.
const CollageMaxTiles = 4

// Collage is a cover made of up to [CollageMaxTiles] thumbnails, newest first:
// the first leads at full height and the rest stack beside it. Style it with
// components.css; see docs/collage.md.
type Collage struct {
	// Tiles are thumbnail URLs the viewer may open. html/template filters any
	// URL that is not safe in an img src.
	Tiles []string
	// More counts the viewer's items beyond the tiles, shown as "+N".
	More int
	// Empty is the placeholder text for a collection with nothing in it, such
	// as "No photos yet". Leave it blank for a plain cover, for a collection
	// whose items have no thumbnails.
	Empty string
}

// NewCollage pairs thumbnails with the number of items the viewer can see.
// Tiles beyond [CollageMaxTiles] are dropped, More never goes below zero, and
// emptyLabel is used only when the viewer can see nothing at all: a
// collection of items without thumbnails gets a plain cover instead.
func NewCollage(tiles []string, visible int, emptyLabel string) Collage {
	if len(tiles) > CollageMaxTiles {
		tiles = tiles[:CollageMaxTiles]
	}
	c := Collage{Tiles: tiles, More: max(visible-len(tiles), 0)}
	if visible <= 0 && len(tiles) == 0 {
		c.Empty = emptyLabel
	}
	return c
}

var collageTemplate = template.Must(template.New("collage").Parse(
	`{{if .Tiles}}<div class="comfy-collage" data-tiles="{{len .Tiles}}" aria-hidden="true">` +
		`{{range .Tiles}}<span class="comfy-collage-tile"><img src="{{.}}" alt="" loading="lazy" decoding="async" width="160" height="120"></span>{{end}}` +
		`{{if gt .More 0}}<span class="comfy-collage-more">+{{.More}}</span>{{end}}</div>` +
		`{{else}}<div class="comfy-collage comfy-collage-blank" aria-hidden="true">{{with .Empty}}<span>{{.}}</span>{{end}}</div>{{end}}`))

// HTML renders the collage. It is decorative, so it is hidden from assistive
// technology: the card around it should carry the title and item count.
func (c Collage) HTML() template.HTML {
	if len(c.Tiles) > CollageMaxTiles {
		c.Tiles = c.Tiles[:CollageMaxTiles]
	}
	var out strings.Builder
	if err := collageTemplate.Execute(&out, c); err != nil {
		return ""
	}
	return template.HTML(out.String()) // #nosec G203 -- escaped by html/template above.
}
