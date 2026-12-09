# Plain text cleaning

`plaintext` cleans short text before an app stores or shows it. It removes
characters that are invisible but change how text displays: control
characters, Unicode line and paragraph separators, and the byte order mark.
Templates still escape the result; cleaning is not escaping, and it is not a
substitute for validating what a field may contain.

There are two functions because there are two situations.

## `Line`: one line of display text

```go
card.Title = plaintext.Line(album.Title, 120)
```

For a title, name or caption, often from another service, that the app shows
whatever it holds. `Line` never fails:

- invalid UTF-8 is dropped;
- control characters, line and paragraph separators and every kind of
  whitespace (tabs, newlines, NBSP, em spaces, ideographic spaces) become
  spaces, and runs collapse to one;
- the byte order mark and the bidirectional embedding, override and isolate
  controls (U+202A to U+202E, U+2066 to U+2069) are removed. An unclosed
  right-to-left override in a title would otherwise reverse the text that
  follows it on the page, such as `evil[RLO]gnp.exe` displaying as
  `evilexe.png`;
- the result is cut to `limit` runes and trimmed, so it never ends in a
  space. A limit of zero or less gives `""`.

## `Note`: multi-line text a member wrote

```go
note, err := plaintext.Note(r.PostFormValue("note"), 500)
if errors.Is(err, plaintext.ErrTooLong) { ... }
```

For notes and messages, where line breaks matter and silently cutting what
the member typed would be wrong:

- invalid UTF-8 returns `ErrInvalid`;
- CRLF and lone CR become LF; tabs become a space;
- other control characters, line and paragraph separators and the byte order
  mark are removed;
- trailing spaces on each line and blank lines beyond one in a row are
  removed, and the whole note is trimmed;
- a result over `limit` runes returns `ErrTooLong`. Input far beyond the limit
  (more than `limit*8+64` bytes) is refused before any work.

Bidirectional controls are kept in notes: a note is shown as its own block,
where an override cannot spill into the page around it, and members writing
in more than one script may need them.

## Adoption

| App | Use | Deletes |
| --- | --- | --- |
| Folkweave | `plaintext.Line` | `cardText` in `internal/folkweave/album_cards.go`. A property test confirms `Line` gives the same result on everything `cardText` handles; the only differences are that `Line` also collapses NBSP and other Unicode spaces and drops bidirectional controls. |
| Tidings | `plaintext.Note`, mapping the errors to `errHighlightNote` and `errShareNote` | `cleanHighlightNote` (`internal/reader/highlights.go`) and `cleanShareNote` (`internal/reader/household_sharing.go`). Notes now also lose trailing spaces and extra blank lines, a lone CR becomes a line break instead of vanishing, and the BOM is removed. |

Other apps check text rather than clean it (Witmoot's `SingleLine`,
Imvault's description and tag checks, Songstead's label checks). Refusing a
control character is the right answer for a field a member is editing, so
those stay. Use `Line` when the text comes from somewhere the member cannot
fix, such as another app's API or a file's metadata.
