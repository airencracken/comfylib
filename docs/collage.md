# Collages

`ui.Collage` draws the cover of an album or other collection from up to four
thumbnails. The newest thumbnail leads at full height and the rest stack
beside it, so a reader can tell at a glance whether a collection holds one
item or many:

| Tiles | Layout |
| --- | --- |
| 1 | Fills the frame |
| 2 | Side by side, 3:2 |
| 3 | One large, two stacked beside it |
| 4 | One large, three stacked beside it |

## Building one

Pass the thumbnail URLs the viewer may open, newest first, and the number of
items the viewer can see:

```go
cover := ui.NewCollage(thumbnails, visibleCount, "No photos yet")
```

`NewCollage` keeps at most `ui.CollageMaxTiles` thumbnails and sets `More` to
the visible items left off the cover; it never goes below zero. The empty label
is used only when the viewer can see nothing at all. A collection whose items
have no thumbnails, such as clips without posters, gets a plain cover rather
than one that claims to be empty.

Count only what the viewer is allowed to see. The "+N" badge must not reveal
private items.

Render it with `cover.HTML()`, or build the same markup in your own template.
The collage is decorative and hidden from assistive technology, so the card
around it should carry the collection's title and item count. Thumbnail URLs go
through `html/template`, which replaces unsafe URLs.

## Styling

Load `components.css`. The collage reads only the shared `--comfy-*` tokens:
gaps take `--comfy-raised`, so place it on a panel of that colour.

- `--comfy-collage-ratio` sets the frame (4:3, or 16:9 on narrow screens).
  Override it on a more specific selector, such as `.album-card .comfy-collage`.
- `--comfy-collage-gap` sets the space between tiles (3px).
- Add `comfy-collage-host` to the card to zoom the tiles slightly on hover and
  keyboard focus. Readers who ask for reduced motion see no zoom.
- The collage sets no margin or corner radius. To run it edge to edge across a
  padded card, give it negative margins equal to the card padding and round its
  top corners to match the card.
