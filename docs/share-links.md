# Share links

`sharelink` lets a member share one item, such as a Tidings story, an Imvault
album, a Folkweave post or a Witmoot thread, with somebody who has no account,
through a link that expires.

comfylib owns what is the same in every app:

- the lifetimes a link may have: 1 day, 1 week (the default), 1 month,
  3 months or 1 year, the same choices as Imvault's album links. There is no
  "never";
- minting tokens such as `tds_k3v9q0a1b2c3_...` with the app's own prefix,
  keeping only their SHA-256 digest, and checking a presented token's shape
  before any lookup;
- resolving a token to a working link, with one answer, `ErrUnavailable`, for
  every reason it does not work;
- the public route's headers, its neutral "This link has expired or is no
  longer available" page, and the visitor's card;
- the management pieces members and the owner see: the create form, the
  "copy this link now" panel, the list of links with revoke buttons, a
  member's "Revoke all my links" control and own links page, and the owner's
  on and off switch;
- `sharelinktest`, contract checks for the app's storage, its public route
  and its revoke-all route.

The app owns its data. It keeps links in its own database through a small
`Store`, stores the owner's switch with its other settings, says whether an
item still exists and its creator may still share it, and decides what the
card says. The card is optional: an app whose visitors see something else,
such as Imvault's album gallery, uses everything except the card.

## What a visitor sees

A visitor sees a card, never the app's private content wholesale, and never
anything about the household: no site name, members, groups or navigation.
For a Tidings story the card shows the headline, publisher, publication date,
the feed's own summary, the sharer's optional note, the highlights the sharer
chose to include, the sharer's display name, when the link expires, and a
prominent link to the original article.

The card has these slots; an app fills the ones it needs:

| Field | What it is |
| --- | --- |
| `Title` | The headline. Required. |
| `Source` | A subtitle such as the publisher. |
| `Date` | When the item was published. |
| `Summary` | Plain text, such as the feed's summary. Line breaks make paragraphs. |
| `Quotes`, `QuotesLabel` | Short passages the sharer chose, headed "Highlights" by default. |
| `Note` | The sharer's note. The public handler fills it from the link. |
| `Sharer` | The sharer's display name. |
| `Expires` | Filled from the link. |
| `Action` | One primary action: an outbound link (`External`) or a path in the app. |
| `Image` | An optional picture. Tidings leaves it empty. |
| `Body` | Optional full content. See [Full content](#full-content). |
| `Allow` | Sources the page's policy allows for this response only. |

Every text field is plain text. comfylib cleans it with `plaintext.Line`, which
drops control characters and bidirectional overrides, cuts it to a fixed
length, and lets `html/template` escape it, so HTML in a feed summary shows as
text. Outbound actions must pass `publicweb.Parse`: `javascript:`, `data:`,
private-network and credential-bearing addresses render no link at all. In-app
actions and images must pass `navigation.Local`. Outbound links carry
`rel="noopener noreferrer"`, and the page sends no Referer anyway.

The card works without JavaScript, at phone widths and in both light and dark
themes. Its styles are in `components.css` and read only the shared tokens.

### Full content

`Card.Body` takes markup the app already shows its signed-in members, such as
Tidings' cached article. It is placed in a readable article layout below the
header, instead of the summary; highlights still show. Leave it empty for a
preview card, which is the default.

comfylib does not sanitize or trust arbitrary HTML. `Body` is
`html/template.HTML` and is written as it is, so it must come from the app's
own sanitizer, the same code path that renders the content for members. Never
pass feed or user HTML straight through.

The public page's Content-Security-Policy is strict:

```text
default-src 'none'; style-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'
```

With `Page.Origin` set to the app's public address, a working link's page also
carries the tags chat apps read to preview it: the title, source, the start of
the summary, and the picture when the app serves it. The note, the quotes, the
sharer and the link itself stay out, and a link that does not work has no
preview.

It allows no script, ever. If the body needs more, such as images the app
proxies from another origin, the card lists `Allow` entries, and only that
response's policy is widened through `csp.Policy.With`:

```go
card.Allow = []sharelink.Allowance{{Directive: "img-src", Sources: []string{"https://images.example.org"}}}
```

Only `img-src`, `media-src`, `font-src` and `style-src` can be widened, and
`csp` refuses `'unsafe-inline'`, wildcards and anything that could split the
header. A card that asks for more is a server error, not a looser page.

## Integrating an app

The worked example is a Tidings story. Item references are opaque to comfylib:
a kind (`story`) and the app's id as text.

### 1. Store links

Implement `sharelink.Store` in the app's database. A SQLite schema that fits:

```sql
CREATE TABLE share_links (
  id         INTEGER PRIMARY KEY,
  entry_id   INTEGER NOT NULL REFERENCES entries(id) ON DELETE CASCADE,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  prefix     TEXT NOT NULL UNIQUE CHECK(length(prefix) = 12),
  digest     TEXT NOT NULL UNIQUE CHECK(length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
  note       TEXT NOT NULL DEFAULT '' CHECK(length(note) <= 500),
  include    TEXT NOT NULL DEFAULT '',   -- highlight ids, space separated
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL CHECK(expires_at > created_at),
  revoked_at INTEGER
);
CREATE INDEX share_links_user ON share_links(user_id, created_at DESC);
CREATE INDEX share_links_entry ON share_links(entry_id, created_at DESC);
```

Times are Unix seconds; `sharelink` always hands the store whole UTC seconds.
`ON DELETE CASCADE` on the item means a purged story's links simply vanish,
and a visitor gets the neutral page.

`Create` must count and insert in one transaction, so concurrent creates can
never pass a limit together. In SQLite, `BEGIN IMMEDIATE` (or the app's
single-writer connection) does that:

```sql
SELECT
  (SELECT count(*) FROM share_links WHERE entry_id = ?1 AND revoked_at IS NULL AND expires_at > ?3),
  (SELECT count(*) FROM share_links WHERE user_id  = ?2 AND revoked_at IS NULL AND expires_at > ?3);
-- refuse with ErrItemLimit or ErrMemberLimit, else INSERT
```

where `?3` is the new link's `Created`. The revokes are single statements:

```sql
-- Revoke: only the creator's own link; keep the first time.
UPDATE share_links SET revoked_at = COALESCE(revoked_at, ?3) WHERE id = ?1 AND user_id = ?2;
-- RevokeAny: the owner.
UPDATE share_links SET revoked_at = COALESCE(revoked_at, ?2) WHERE id = ?1;
-- RevokeMember: count only links that were working.
UPDATE share_links SET revoked_at = ?2 WHERE user_id = ?1 AND revoked_at IS NULL AND expires_at > ?2;
```

`Revoke` and `RevokeAny` report whether a row matched (`RowsAffected() == 1`).

Run the contract checks from the app's tests, against its real database:

```go
func TestShareLinkStore(t *testing.T) {
	sharelinktest.CheckStore(t, sharelinktest.StoreSetup{
		Open: func(t *testing.T) sharelink.Store {
			db := openTestDB(t) // with users 1 and 2 and entries 1 to 3
			return reader.ShareLinks(db)
		},
		Items: [3]sharelink.Item{{Kind: "story", ID: "1"}, {Kind: "story", ID: "2"}, {Kind: "story", ID: "3"}},
	})
}
```

They prove faithful round trips keyed by digest, limits that hold under 40
concurrent creates, expiry exactly at `Expires`, that a member cannot revoke
another member's link, that a second revoke keeps the first time, and that
revoking a member's links leaves everyone else's alone, counts only links
that were working, and counts exactly while the member makes new links at
the same moment.

### 2. Connect the package

```go
links, err := sharelink.New(sharelink.Config{
	Scheme: sharelink.MustScheme("tds"),
	Store:  reader.ShareLinks(db),
	// The owner's switch, a column in instance_options.
	Enabled: store.OutsideSharingEnabled,
	// The story still exists, and its sharer is neither suspended nor removed.
	Available: func(ctx context.Context, l sharelink.Link) (bool, error) {
		return store.ShareableBy(ctx, l.Item.ID, l.Member)
	},
	// Optional; DefaultLimits is 10 working links per item and 100 per member.
	Limits: func(sharelink.Item) sharelink.Limits { return sharelink.DefaultLimits() },
})
```

`Scheme` is 2 to 8 lowercase letters or digits. Pick one per app (`tds` for
Tidings, `shr` for Imvault) so a token from one app can never be mistaken for
another's.

### 3. The create form

On the story page, render the form and, after a successful create, the
copy panel:

```go
form := sharelink.Form{
	Action: "/stories/42/share", CSRFField: "csrf", CSRF: csrfToken,
	OptionsLegend: "Highlights to include",
	Options: []sharelink.Option{{Value: "h:9", Label: "“The river came back in a week.”"}},
}
```

The handler, after its CSRF and member checks:

```go
in, err := sharelink.ParseForm(r.PostForm)
// check every in.Include value is one of this member's highlights on this story
created, err := links.Create(ctx, sharelink.Request{
	Member: member.ID, Item: sharelink.Item{Kind: "story", ID: "42"},
	Lifetime: in.Lifetime, Note: in.Note, Include: in.Include,
})
switch {
case errors.Is(err, sharelink.ErrItemLimit):   // "This story already has 10 working links. Revoke one to make another."
case errors.Is(err, sharelink.ErrMemberLimit):
case errors.Is(err, sharelink.ErrDisabled):    // the owner turned sharing off
}
panel := sharelink.CopyPanel(publicURL + "/share/" + created.Token)
```

The token is shown once in that panel and never stored. `suite.js` from
`ui.Assets()` adds a **Copy link** button to the panel's read-only field;
without JavaScript the member copies it by hand. Where the browser has a share
sheet, it also adds **Send…**. It needs no CSP change.

### 4. The public route

```go
mux.Handle("GET /share/{token}", sharelink.Public{
	Links: links,
	Page:  sharelink.Page{Stylesheets: []string{"/static/app.css", "/static/comfyware/components.css"}, Palette: sitePalette, Origin: "https://reader.example"},
	Card: func(ctx context.Context, l sharelink.Link) (sharelink.Card, error) {
		story, err := store.Entry(ctx, l.Item.ID)
		if errors.Is(err, store.ErrNotFound) {
			return sharelink.Card{}, sharelink.ErrUnavailable
		}
		...
		card := sharelink.Card{
			Title: story.Title, Source: story.FeedTitle, Date: story.Published,
			Summary: story.FeedSummary,          // plain text
			Quotes:  highlightTexts(l.Include),  // only the ones the sharer chose
			Sharer:  sharer.DisplayName,
			Action:  sharelink.Action{Label: "Read the original article", URL: story.URL, External: true},
		}
		if article, ok := cache.Article(ctx, story.ID); ok {
			card.Body = article.SanitizedHTML // the same markup members see
		}
		return card, nil
	},
})
```

`Public` answers `GET` and `HEAD` only (`405` with `Allow: GET, HEAD`
otherwise). Every response carries:

```text
Cache-Control: no-store
Referrer-Policy: no-referrer
X-Robots-Tag: noindex, nofollow
X-Content-Type-Options: nosniff
Content-Security-Policy: (the strict policy above)
```

Every failure, whether a malformed, unknown, expired or revoked token, sharing
turned off, the story gone or the sharer suspended, answers `404` with the
same page byte for byte. A failure to read the database answers `500` with a
generic page and is logged.

Check the route from the app's tests:

```go
sharelinktest.CheckPublic(t, sharelinktest.PublicSetup{
	Handler: server, Path: func(tok string) string { return "/share/" + tok },
	Scheme:  "tds", Working: makeWorkingLink,
	Failures: []sharelinktest.Failure{
		{Name: "expired", Arrange: makeExpiredLink},
		{Name: "revoked", Arrange: makeRevokedLink},
		{Name: "story purged", Arrange: makeLinkThenPurgeStory},
		{Name: "sharer suspended", Arrange: makeLinkThenSuspend},
		{Name: "sharing off", Arrange: makeLinkThenTurnSharingOff},
	},
	// Private household data that must never reach a visitor.
	Forbidden: []string{"Other member's name", "Household group", "unread"},
})
```

`CheckPublic` adds garbled, oversized, other-app, uppercase, unicode lookalike,
bidi, NUL and path-traversal tokens itself. `Forbidden` is for strings the app
keeps private, such as other members, groups or reading state; the shared
story's own text may of course appear.

### Joining from a link

A link only shows its item unless the member who makes it chooses more, each
time, from what the app offers in `Form.Join`:

- **They can ask, and an owner decides** (`JoinChoice.Ask`): offer it while the
  app takes [requests to join](join-requests.md). It arrives as the include
  value `sharelink.IncludeAsk`.
- **They can join straight away** (`JoinChoice.Invite`): offer it only to a
  member who may invite people. It arrives as `invite:N`, for the first N
  people, 1 to 25.

`ParseForm` adds the choice to `Include`, and refuses one sent any other way.
Accept values `sharelink.IsJoinInclude` names alongside the app's own. An app
with its own create form puts `JoinChoice.HTML` in it and reads it with
`ParseJoin`.

#### Joining straight away

In the transaction that stores the link, check again that the member may
invite people, and make an ordinary invitation tied to the link with
`link.Places()` uses. Then the app's own invitation list, limits and
revocation apply. Accept the link's token where the app accepts an invitation
code: `Resolve` it, find the invitation tied to it, and use up one place in
the transaction that makes the account, so two people cannot take the last
one. Revoking the link must revoke the invitation. Offer the line only while
a place is left:

```go
card.Join = sharelink.JoinLine{Text: "Want to read here too?", Label: "Join", URL: "/join?" + url.Values{"code": {token}}.Encode()}
```

Links get forwarded, and places go to whoever comes first. That is what the
limit is for; asking suits a link that may travel.

#### Asking to join

In `Card`, offer it only while requests are on:

```go
if l.Asks() && requestsOpen {
	card.Join = sharelink.JoinLine{Text: "Want to read here too?", URL: "/ask?" + url.Values{join.FieldLink: {token}}.Encode()}
}
```

Then tell the request pages how to look the link up. Resolve it again, so a
link that was revoked or expired in the meantime counts for nothing:

```go
From: func(ctx context.Context, token string) (join.Source, error) {
	l, err := links.Resolve(ctx, token)
	if errors.Is(err, sharelink.ErrUnavailable) || err == nil && !l.Asks() {
		return join.Source{}, join.ErrNotFound
	}
	if err != nil {
		return join.Source{}, err
	}
	return join.Source{Via: join.LinkVia(l.Prefix), Text: "Alice’s link to Rivers return"}, nil
},
```

The request stores only `link-` and the link's public prefix, which is never
used again. For the owners' queue, read
the prefixes back with `join.ParseLinkVia` and pass each link's maker and title in
`Queue.Labels`. Chat and plain-text previews never carry the line.

### 5. Managing links

A member's page lists their own links; the owner's page lists everyone's.
`Links.List` enforces that: for an actor who is not the owner it always
filters to their own links.

```go
mine, err := links.List(ctx, sharelink.Actor{Member: member.ID}, sharelink.Filter{Limit: 100})
list := sharelink.List{CSRFField: "csrf", CSRF: csrfToken, Rows: rows(mine)} // Title, ItemURL, RevokeURL per row
```

Revoking is a `POST` to the row's `RevokeURL`:

```go
err := links.Revoke(ctx, sharelink.Actor{Member: member.ID, Owner: member.IsOwner}, id)
```

A member revoking another member's link gets `ErrNotFound`, the same as an
unknown id. Revoked links stay listed so the member can see what was shared and
when it stopped.

### 6. A member's own links page and "Revoke all my links"

Every app gives members one page of their own links, with one way to stop
all of them at once, for example after they think someone else used their
account. comfylib provides each piece:

| Piece | What it does |
| --- | --- |
| `Links.WorkingMine(ctx, actor)` | How many working links the member has, all of them, not only those a limited `List` shows. |
| `Links.RevokeAllMine(ctx, actor)` | Revokes every working link `actor.Member` made and reports how many. The owner flag does not widen it. It works while the owner's switch is off. An actor with no member gets `ErrNotFound`. |
| `ParseRevokeAll(form)` | `ErrNotConfirmed` unless the confirmation box (`FieldConfirm`, value `1`) was ticked. It reads no other field. |
| `RevokedNotice(n)` | "Revoked 3 links. Anyone holding one of them will see that it is no longer available.", or "You had no working links, so nothing changed." |
| `RevokeAll{...}.HTML()` | The control: a heading, how many working links there are, the consequence ("Anyone holding one of your links will see that it is no longer available."), and a **Revoke all my links…** disclosure holding the form with its CSRF field and a required confirmation box. With no working links and no notice it renders nothing. `Notice` is announced with `role="status"`, `Error` with `role="alert"` and reopens the disclosure. |
| `MemberLinks{...}.HTML()` | The page body: a notice while sharing is off ("you can still revoke them"), the control, then the member's `List`. The app adds the page heading. |

The confirmation works without JavaScript: the disclosure is a native
`<details>`, the browser will not submit the form until the box is ticked,
and the handler checks the box again in case a browser does not. No script
is involved, so the page needs no CSP change.

The page handler, with the member from the session:

```go
actor := sharelink.Actor{Member: member.ID} // never Owner here, never from the form
mine, err := links.List(ctx, actor, sharelink.Filter{Limit: 100})
working, err := links.WorkingMine(ctx, actor)
enabled, err := links.Enabled(ctx)
body := sharelink.MemberLinks{
	Enabled: enabled,
	RevokeAll: sharelink.RevokeAll{
		Action: "/shared/links/revoke-all", CSRFField: "csrf", CSRF: csrfToken,
		Working: working, Notice: flash, // RevokedNotice(n) from the redirect
	},
	List: sharelink.List{Rows: rows(mine), CSRFField: "csrf", CSRF: csrfToken,
		Times: times, Empty: "You have not shared anything by link yet."},
}.HTML()
```

The revoke-all handler, after the app's CSRF check, which refuses a missing or
wrong token with 403 before anything else:

```go
if err := sharelink.ParseRevokeAll(r.PostForm); err != nil {
	// Show the page again with RevokeAll.Error set to err.Error(), or
	// redirect back with that message as a flash.
	return
}
n, err := links.RevokeAllMine(ctx, sharelink.Actor{Member: member.ID})
if err != nil {
	// log and answer 500
}
flash(w, sharelink.RevokedNotice(n))
http.Redirect(w, r, "/shared/links", http.StatusSeeOther)
```

Whose links to revoke comes only from the session: fields such as `member`
or `owner` in the form are ignored. The owner stops another member's links
through `Revoke`, `RevokeOnItem` or `RevokeMember` on the owner's pages.

Check the route from the app's tests, against its real handler and store:

```go
sharelinktest.CheckRevokeAll(t, sharelinktest.RevokeAllSetup{
	Store: store, // with ordinary members 1 and 2
	Items: [3]sharelink.Item{{Kind: "story", ID: "1"}, {Kind: "story", ID: "2"}, {Kind: "story", ID: "3"}},
	Post: func(t *testing.T, member int64, form url.Values, csrf bool) int {
		if csrf {
			form.Set("csrf", csrfFor(member))
		}
		return postAs(t, member, "/shared/links/revoke-all", form).Code
	},
	Disable: func(t *testing.T) { setOutsideSharing(t, false) },
})
```

It proves that a post without CSRF is refused and changes nothing; that one
without the ticked box changes nothing; that a confirmed post revokes only
the signed-in member's working links even when the form names another member
or claims to be the owner; that already revoked links keep their time and
expired ones stay unrevoked; that posting twice is harmless; and, with
`Disable`, that it works while sharing is off.

**Concurrency.** A link the member makes while revoke-all runs is either
revoked and counted, or made just after and left working; the count is
never off. That is the store's promise for `RevokeMember`, a single `UPDATE`
in SQL, and `CheckStore` races it against creates to prove it.

### 7. The owner's switch

Any member may make links by default. The owner can turn outside sharing off
for the whole instance; existing links then stop working until it is turned
back on, and new ones cannot be made. Links still expire on their own dates
meanwhile. The app stores the setting, for Tidings a column in
`instance_options`, and gives it to `Config.Enabled`. `sharelink.Switch`
renders the control and `sharelink.ParseSwitch` reads it.

### 8. Suspension

`Available` already stops a suspended member's links from resolving; they work
again if the member is reinstated. To end them for good, call
`Links.RevokeMember`, or revoke in the same transaction as the suspension with
a trigger, as Tidings does for reading tokens:

```sql
CREATE TRIGGER share_links_suspended AFTER UPDATE OF suspended ON users
WHEN NEW.suspended = 1 AND OLD.suspended IS NOT NEW.suspended BEGIN
  UPDATE share_links SET revoked_at = unixepoch()
   WHERE user_id = NEW.id AND revoked_at IS NULL AND expires_at > unixepoch();
END;
```

Joining straight away needs the owner's permission too. Keep a setting for it,
off until they turn it on, and render it with `Switch{Joining: true}` beside the
sharing switch. Check it when a link is made, when the page offers a place and
when somebody takes one, so turning it off also stops links already out there.
Asking needs no such switch: it follows the app's own setting for requests.

## The Store contract

| Method | Promise |
| --- | --- |
| `Create(ctx, link, limits)` | Assigns a positive `ID`. Counts the item's and the member's working links at `link.Created` and inserts in one transaction; `ErrItemLimit` or `ErrMemberLimit` at the limit. Stores what it is given: the digest, never a token. |
| `Lookup(ctx, key)` | The link whose digest is `key.Digest`, in any state, or `ErrNotFound`. May find the row by `key.Prefix`; `Resolve` compares digests in constant time either way. |
| `List(ctx, filter)` | Newest first by `Created`, then `ID`. `Member`, `Item` and `WorkingAt` narrow it; `Limit` caps it. |
| `Revoke(ctx, id, member, at)` | Only the member's own link. Keeps an earlier `Revoked`. Reports whether such a link exists. |
| `RevokeAny(ctx, id, at)` | The same for any member's link. |
| `RevokeMember(ctx, member, at)` | Revokes the member's working links and reports how many, in one statement or transaction: links already revoked keep their time, expired links are untouched, and neither is counted. A link created concurrently is either revoked and counted or left working. |

A link is working while it is not revoked and the time is before `Expires`;
at `Expires` it has expired. `Links.RevokeOnItem` revokes a link only if it
shows a given item, for apps where whoever manages an item may revoke any of
its links.

## Security notes

- **Tokens.** `<scheme>_<12 base36>_<32 base36>` from `token.NewPrefixed`:
  about 165 bits in the secret alone. Only `token.Hash` of the whole token is
  stored, so a database leak hands out no links. The 12-character prefix is
  stored in the clear and shown in the list, to tell links apart.
- **Shape first.** `Scheme.Parse` refuses anything of the wrong length before
  splitting it, then anything with the wrong scheme, separators or
  characters. Malformed input never reaches the database.
- **One answer.** Every failure is `ErrUnavailable` and the same 404 page, so a
  visitor cannot learn whether a link existed, expired, was revoked, or whether
  its sharer was suspended. Only storage failures differ (500), and they reveal
  nothing about a link.
- **Nothing private.** The card shows only what the app puts in it, and the
  page carries no app chrome. Imvault's rule that a link shows no camera
  details or location belongs to the app, which decides what reaches a
  visitor.
- **No script.** The public policy has no `script-src`; cards cannot add one.
  The copy button is on member pages, under the app's own policy.
- **Limits.** 10 working links per item and 100 per member by default,
  enforced in the store's transaction. Apps may vary them per item kind.
- **Rate limits.** Guessing a token is hopeless, but an app that wants to
  bound the cost of `GET /share/...` can put a `ratelimit` bucket keyed by
  `clientip` in front of the route.

## Imvault adoption

Imvault 0.32.0's album share links already use this token format: Imvault's
`internal/sharelinks` mints `shr_<prefix>_<secret>` with `token.NewPrefixed`
and stores `token.Hash` of the whole code. `sharelink.MustScheme("shr")`
parses those codes and produces the same digest, so every link already handed
out keeps working and no stored row needs migrating.

| Imvault today | sharelink |
| --- | --- |
| `internal/sharelinks` (`Generate`, `Split`, `Verify`, `Choices`, `Lifetime`) | `Scheme("shr").New`, `Scheme.Parse`, the digest compare in `Links.Resolve`, `Lifetimes`, `ParseLifetime` |
| `sharelinks.DefaultLifetime`, `MaxLifetime`, `Choices()` (1, 7, 30, 90, 365 days) | the same choices; `ParseLifetime` reads the `lifetime` field instead of `days` |
| `sharelinks.MaxActivePerAlbum` (10) | `Config.Limits` returning `Limits{PerItem: 10, PerMember: large}` for kind `album` |
| `album_links` table (038, 043) | the app's `Store`, kept as it is: `album_id` maps to `Item{Kind: "album", ID: strconv.FormatInt(id, 10)}`, `created_by` to `Member`, `prefix` and `code_hash` to `Key`, `label` to `Note`, `allow_download` to `Include: ["download"]`, the three timestamps as they are |
| `store.CreateAlbumLink` (count and insert in one transaction) | `Store.Create` |
| `store.ResolveAlbumLink` (prefix lookup, verify, active, creator not disabled and still administers the album) | `Store.Lookup` by the unique `prefix`, then `Links.Resolve`; the joins on `users.disabled` and album ownership move into `Config.Available` |
| `store.AlbumLinks` | `Store.List(Filter{Item: album})` |
| `store.RevokeAlbumLink` (scoped by album) | `Links.RevokeOnItem(album, id)` after `loadAdministerableAlbum` |
| `shareGuestHeaders` | `sharelink.SetHeaders(w.Header(), imvaultGalleryPolicy)` |
| the "doesn't work any more" `notFound` page | `sharelink.WriteUnavailable` |
| `album_links_panel.html`, `album_links.html` | `sharelink.Form` with an `Option` for "Let guests download the album as a zip", `sharelink.CopyPanel`, `sharelink.List` |

What Imvault keeps: the gallery itself (`handleSharedAlbum`, the slideshow, the
zip download, `SharedAlbumFile` and `SharedAlbumTiles` with their
maker-only-files rule, and stripping camera details and location). The gallery
is not a card, so Imvault does not use `Card` or `Public`; it calls
`Links.Resolve` and answers failures with `WriteUnavailable`. It has no
instance-wide switch today, so `Enabled` returns true until it adds one.

Two details to carry over: Imvault caps its label at 80 characters, so its
handler keeps that check before `Create` (sharelink allows 500), and its form
field is `days` where sharelink's is `lifetime`: a form left open from before
the upgrade posts `days`, which `ParseForm` ignores, so that one link gets the
default week. `sharelinktest.CheckStore` runs against Imvault's store with
`Items` set to three real albums and `Include: []string{"download"}`.

### Imvault: a "Your share links" page

Imvault has per-album panels and the owner's `/admin/share-links`, but no page
listing a member's own links across albums. To add one:

1. Routes, next to the album link routes in `internal/web/server.go`:
   `GET /share-links` and `POST /share-links/revoke-all` behind `requireUser`,
   and `POST /share-links/{id}/revoke` for single revokes from this page,
   which calls `Links.Revoke(ctx, sharelink.Actor{Member: user.ID}, id)` so a
   member can revoke only their own.
2. The page handler: `List(ctx, Actor{Member: user.ID}, Filter{Limit: 200})`,
   `WorkingMine`, `Enabled`; rows from `store.AlbumLinkContextFor` as on the
   admin page, but with `Row.Member` left blank and `ItemURL` set to
   `"/a/"+album.Slug+"#share-links"`; render `sharelink.MemberLinks` with
   `CSRFField: "csrf_token"` and `Notice` from the flash, under an
   `<h1>Your share links</h1>`. An album the member no longer administers
   still lists, titled "A removed album" as on the admin page.
3. The revoke-all handler: `ParseRevokeAll`, `RevokeAllMine`,
   `s.log.Info("album share links revoked", "actor", user.ID, "count", n)`,
   then `s.redirectFlash(w, r, "/share-links", flashNotice, sharelink.RevokedNotice(n))`.
   An unconfirmed post redirects back with `flashError` and the
   `ErrNotConfirmed` message.
4. Link the page from the account menu and from each album's share panel
   ("All your share links").
5. Tests: `sharelinktest.CheckRevokeAll` with Imvault's store, three real
   albums and its session and `csrf_token` helpers; route existence for the
   three routes; the page in its empty and non-empty states.

### Tidings: replacing its own revoke-all

Tidings 0.21.0 has `/shared/links` and `POST /shared/links/revoke-all`, which
calls `RevokeMember` with no confirmation and redirects with
`notice=links-revoked`. To move to the shared pieces:

1. In `revokeAllShareLinks`, after the CSRF middleware: `ParseRevokeAll`
   (unconfirmed: redirect to `/shared/links?notice=links-confirm`, a new
   notice key with `ErrNotConfirmed`'s message), then `RevokeAllMine` with
   `Actor{Member: current(r).User.ID}` instead of `RevokeMember`.
2. The notice: keep the key-based flash, but carry the count, for example
   `?notice=links-revoked&n=3` read with `strconv.Atoi` and shown only when
   it is between 0 and `DefaultLimits().PerMember`, through
   `sharelink.RevokedNotice(n)`. The count only words the notice; a forged
   query string can change nothing.
3. In `shareLinksPage`, call `WorkingMine` and render `sharelink.MemberLinks`
   in place of the hand-written list section, the off notice and the
   `#revoke-all` section in `templates/share-links.html`. Keep Tidings' own
   sentence about passwords below it if wanted.
4. Tests: replace the body of `TestRevokeAllMyShareLinks` with
   `sharelinktest.CheckRevokeAll`, keeping its 403 check on a forged CSRF
   token, and assert the page's empty state shows no revoke-all control.
