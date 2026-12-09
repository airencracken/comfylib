// SPDX-License-Identifier: AGPL-3.0-or-later

package ui_test

import (
	"fmt"
	"math/rand"
	"regexp"
	"strings"
	"testing"
	"testing/quick"

	"github.com/airencracken/comfylib/ui"
)

func thumbs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("/f/t%d/thumb?v=%d", i, i)
	}
	return out
}

func TestNewCollagePairsTilesWithCounts(t *testing.T) {
	cases := []struct {
		name    string
		tiles   []string
		visible int
		want    ui.Collage
	}{
		{"empty collection", nil, 0, ui.Collage{Empty: "No photos yet"}},
		{"negative count", nil, -3, ui.Collage{Empty: "No photos yet"}},
		{"one tile", thumbs(1), 1, ui.Collage{Tiles: thumbs(1)}},
		{"exactly four", thumbs(4), 4, ui.Collage{Tiles: thumbs(4)}},
		{"more than the cover holds", thumbs(4), 12, ui.Collage{Tiles: thumbs(4), More: 8}},
		{"items without thumbnails are not empty", nil, 3, ui.Collage{More: 3}},
		{"too many tiles are capped", thumbs(7), 7, ui.Collage{Tiles: thumbs(4), More: 3}},
		{"count lags the tiles", thumbs(3), 1, ui.Collage{Tiles: thumbs(3)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ui.NewCollage(c.tiles, c.visible, "No photos yet")
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestCollageInvariants(t *testing.T) {
	property := func(visible int16, tileCount uint8, label string) bool {
		tiles := thumbs(int(tileCount) % 10)
		c := ui.NewCollage(tiles, int(visible), label)
		switch {
		case len(c.Tiles) != min(len(tiles), ui.CollageMaxTiles), c.More < 0:
			return false
		case c.Empty != "" && (len(c.Tiles) > 0 || c.More > 0):
			return false
		case int(visible) >= len(c.Tiles) && len(c.Tiles)+c.More != max(int(visible), 0):
			return false
		}
		for i := range c.Tiles {
			if c.Tiles[i] != tiles[i] {
				return false // newest first is kept
			}
		}
		html := string(c.HTML())
		return strings.Count(html, "<img ") == len(c.Tiles) &&
			strings.Contains(html, `aria-hidden="true"`) &&
			strings.Contains(html, "comfy-collage-more") == (len(c.Tiles) > 0 && c.More > 0)
	}
	if err := quick.Check(property, &quick.Config{MaxCount: 2000, Rand: rand.New(rand.NewSource(1))}); err != nil {
		t.Fatal(err)
	}
}

func TestCollageMarkup(t *testing.T) {
	got := string(ui.NewCollage(thumbs(4), 6, "No photos yet").HTML())
	want := `<div class="comfy-collage" data-tiles="4" aria-hidden="true">` +
		`<span class="comfy-collage-tile"><img src="/f/t0/thumb?v=0" alt="" loading="lazy" decoding="async" width="160" height="120"></span>` +
		`<span class="comfy-collage-tile"><img src="/f/t1/thumb?v=1" alt="" loading="lazy" decoding="async" width="160" height="120"></span>` +
		`<span class="comfy-collage-tile"><img src="/f/t2/thumb?v=2" alt="" loading="lazy" decoding="async" width="160" height="120"></span>` +
		`<span class="comfy-collage-tile"><img src="/f/t3/thumb?v=3" alt="" loading="lazy" decoding="async" width="160" height="120"></span>` +
		`<span class="comfy-collage-more">+2</span></div>`
	if got != want {
		t.Fatalf("markup changed\n got %s\nwant %s", got, want)
	}
	if got := string(ui.NewCollage(nil, 0, "No photos yet").HTML()); got != `<div class="comfy-collage comfy-collage-blank" aria-hidden="true"><span>No photos yet</span></div>` {
		t.Fatal("empty placeholder", got)
	}
	if got := string(ui.NewCollage(nil, 2, "No photos yet").HTML()); got != `<div class="comfy-collage comfy-collage-blank" aria-hidden="true"></div>` {
		t.Fatal("a collection without thumbnails must not claim to be empty", got)
	}
	// A hand-built collage is capped as well.
	if got := string(ui.Collage{Tiles: thumbs(9)}.HTML()); strings.Count(got, "<img ") != ui.CollageMaxTiles || !strings.Contains(got, `data-tiles="4"`) {
		t.Fatal("hand-built collage was not capped", got)
	}
}

func TestCollageEscapesAdversarialInput(t *testing.T) {
	c := ui.Collage{
		Tiles: []string{`javascript:alert(1)`, `/f/a"><script>alert(1)</script>/thumb`, `data:text/html,<b>x</b>`},
		Empty: `<script>alert(1)</script>`,
	}
	got := string(c.HTML())
	for _, bad := range []string{"javascript:", "<script>", `"><script`, "data:text/html"} {
		if strings.Contains(got, bad) {
			t.Fatalf("unsafe %q survived: %s", bad, got)
		}
	}
	if strings.Count(got, "<img ") != 3 {
		t.Fatal("filtered tiles should still render as inert images", got)
	}
	blank := string(ui.Collage{Empty: `<b>"quoted"</b> & more`}.HTML())
	if !strings.Contains(blank, "&lt;b&gt;&#34;quoted&#34;&lt;/b&gt; &amp; more") {
		t.Fatal("placeholder text was not escaped", blank)
	}
	if got := string(ui.Collage{Tiles: thumbs(1), More: -5}.HTML()); strings.Contains(got, "comfy-collage-more") {
		t.Fatal("a negative count rendered a badge", got)
	}
}

func TestCollageStylesCoverEveryLayout(t *testing.T) {
	css := asset(t, "components.css")
	for n := 2; n <= ui.CollageMaxTiles; n++ {
		if !strings.Contains(css, fmt.Sprintf(`.comfy-collage[data-tiles="%d"]`, n)) {
			t.Errorf("no layout for %d tiles", n)
		}
	}
	for _, rule := range []string{".comfy-collage-more", ".comfy-collage-blank", "prefers-reduced-motion: no-preference", "@media print", "--comfy-collage-ratio"} {
		if !strings.Contains(css, rule) {
			t.Errorf("collage styles lack %s", rule)
		}
	}
	// Motion only happens when the reader has not asked for less of it.
	motion := regexp.MustCompile(`(?s)@media \(prefers-reduced-motion: no-preference\) \{.*?\n\}`)
	block := motion.FindString(css)
	if !strings.Contains(block, ".comfy-collage img { transition") {
		t.Error("collage transitions must sit inside the reduced-motion query")
	}
	if strings.Contains(strings.Replace(css, block, "", 1), ".comfy-collage img { transition") {
		t.Error("a collage transition escapes the reduced-motion query")
	}
}
