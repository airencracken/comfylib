# Release notes

## 0.24.0

- A share link can let people join. Whoever makes it chooses: nobody (the default), people can ask and an owner decides, or the first 1 to 25 people can join straight away. `sharelink.Form.Join` offers the choices the app allows, `Link.Asks` and `Link.Places` read them, and `Card.Join` puts one line at the foot of the page. `Switch.Joining` renders the owner's switch for joining straight away, which apps start off. See [joining from a link](share-links.md#joining-from-a-link).
- Requests remember the link they came from. Set `join.PagesConfig.From` to look it up, `Queue.Labels` to name it to the owners and `Mail.From` to name it in their email.
- Pages with a waiting request no longer scroll sideways on phones. Approve, Decline, Withdraw and Send request have their own button styles, so Decline is readable in every app. A share link's list row shows its date right after "Works until".

## 0.23.0

- `autobackup.Upgrade` makes a verified backup before an app changes its database's schema, and changes nothing if it cannot. It works when daily backups are off, has its own names and retention, and makes at most one an hour while a service keeps restarting. `Status.LastUpgrade` describes the newest one for an owner page. See [backups before an upgrade](upgrade-backups.md).
- `smallnet` reads and writes the files of small neural nets that ship inside an app: int8 tables, plain floats and gzip, with every size checked first. Damaged files are an error, never a panic. Each app keeps its own nets and arithmetic. See [small nets](small-nets.md).

## 0.22.2

- `mutate` deletes the app's own mutated builds from Go's build cache as each test finishes. A large table could leave hundreds of GiB behind.

## 0.22.1

- `mutate` is about twice as fast and fills the Go build cache far more slowly. Each job keeps its copies in one directory, so Go rebuilds only the package a mutation changes, and an unmutated test runs once however many entries name it. Every mutation still gets a fresh copy.
- `race` runs every Go test under the race detector in several processes at once, and `--shard I/N` spreads them over CI jobs. A package whose tests run one at a time no longer leaves the other processors idle.
- Release checks try again when GitHub or a registry refuses a download, up to five times over about five minutes. A missing file, a bad checksum or a failed build still fails at once.
- `release-dispatch` checks workflows that skip tests on a release tag: only when the same commit passed on `master`, and only tests, never the steps that build, check or publish.

## 0.22.0

- Owners can see when automatic backups have stopped. `autobackup.Status.Warning` returns what is wrong, when the last good backup was made, the likely cause and the setting to change, once a failure has outlasted several retries, or at once for a full disk or a size limit. `admin.BackupNotice` is the short version for an app's front page and `admin.BackupDetails` the full one for settings; both render nothing while backups work or are turned off. They replace `Status.Summary` and `FailureSummary`. `comfy-doctor` reports stopped backups too.
- A backup that hits a size limit or a full disk waits for the next scheduled backup instead of trying again every 15 minutes, since each try could copy gigabytes first. Restarting the service tries again after a minute.
- `autobackuptest.CheckWarning` checks an app's pages: owners see the warning, members never do.
- `autobackup.LimitError` says how large a backup would be. Return it from a snapshot that checks its own size.

## 0.21.0

- `connect` lets a member give Overlook read-only access to another app with one approval, instead of copying a key. The app asks for the member's password and hands the browser a code that works once; the servers trade it for the key. `connecttest` checks an app's side. See [connecting apps](connect.md).
- `connect.ParsePlainHTTP` reads `<APP>_HOME_HTTP`, off by default, which lets connections use plain HTTP at private IP addresses and at names and ranges it lists. The approval page then says that the connection is not encrypted.
- Setup, two-factor and passkey pages send `Referrer-Policy: same-origin`. With `no-referrer`, their forms were refused over plain HTTP at a network address. Apps need the same for their own forms.

## 0.20.0

- App headers fit phones. Wrap the page links in `comfy-nav-links` and, up to 760px wide, the name and menus share one row while the links become a second row to swipe. See [phone headers](suite.md#phone-headers).
- Share pages read like articles, with a wide picture, a link to the original at the end of a full story and a readable **Revoke** button. With `sharelink.Page.Origin` set, chat apps show a preview card with the title, summary and picture. The card never includes the sharer's name, note, quotes or link token.
- On devices that can share, one-time links also offer **Send…** beside **Copy link**.

## 0.19.0

- Jump to opens with Ctrl K or Command K. It includes the current app's navigation and search. With an Apps menu, the reader can choose which connected app receives a search or type `@` to find shortcuts such as playlists and unread discussions. Typing stays local.
- Static assets support revalidation and compression. Invitation pages can show older invitations and filter for open links. Share links support working-link history and plain-text previews.

## 0.18.0

- `join` lets somebody without an invitation ask to join. They choose a username and password under the shared rule and write up to 500 characters to the owners, which makes a pending account. A pending account never gets a member session: signing in sends it to a waiting page, on a signed one-day ticket, where it can withdraw the request or sign out, so every member and API route refuses it as it refuses somebody signed out. Owners approve or decline from a queue; approval makes an ordinary member, never an owner, and keeps the record of how they joined: the message, when they asked, which owner approved and when, which `Record` shows on the member's admin entry. Declining deletes the account and frees the username. Requests expire after 30 days. Requests, decisions and tickets carry a random 128-bit nonce, so nothing made for one request can act on a later account that reuses its row id. The form has its own CSRF token, a per-visitor rate limit (5 an hour by default) and a cap on waiting requests (50 by default), checked before the username so a closed or paused form reveals nothing. Owners can change both limits while the app runs, within 1 to 60 an hour and 1 to 1000 waiting, through `Config.Limits`, `ParseLimits` and the `LimitsForm` settings form; a change applies to the next request. `Config.Taken` keeps each app's own wording for a taken username. Modes are open, requests, invite-only and closed, and closed refuses invitations too (`Mode.AdmitsInvitations`); a valid invitation always skips approval; a provider sign-in can make a request that links its identity. `Badge` shows the count beside the admin menu and `OwnerMail` builds the owners' email for an app that has mail. Apps keep the pending state on their users table through a seven-method `Store`; `jointest` checks that store, including the cap and usernames under concurrent requests and the approve, decline and expiry races, and the app's routes. No app uses it yet. See [requests to join](join-requests.md).

## 0.17.0

- `sharelink` gives members one way to stop all of their own working share links at once. `Links.RevokeAllMine` revokes only the signed-in member's working links, whatever the owner flag says, works while the owner has turned sharing off, and reports how many it revoked; `Links.WorkingMine` counts them. `RevokeAll` renders the "Revoke all my links" control: the number of working links, what revoking means for people holding them, and a disclosure with the form, its CSRF field and a required confirmation box, which `ParseRevokeAll` checks again on the server. It works without JavaScript, renders nothing when there is nothing to revoke, and announces `RevokedNotice(n)` afterwards. `MemberLinks` composes a member's own links page from it and `List`, with a notice while sharing is off. Styles are in `components.css`. `sharelinktest.CheckRevokeAll` checks an app's revoke-all route: CSRF and confirmation required, only the poster's working links revoked even when the form names another member or the owner, revoked and expired links untouched, and revoking while sharing is off. `CheckStore` now also requires `RevokeMember` to count only working links, keep an earlier revocation time, and count exactly while the member makes links concurrently. Imvault and Tidings adopt it next; see [share links](share-links.md#6-a-members-own-links-page-and-revoke-all-my-links).

## 0.16.0

- `sharelink` gives every app the same expiring share links: a member shares one item with somebody who has no account. Lifetimes are Imvault's (1 day, 1 week by default, 1 month, 3 months or 1 year; never "never"). Tokens carry the app's own prefix and only their digest is stored; the format is Imvault's, so Imvault's existing album links parse unchanged. `Links.Resolve` answers every failure (malformed, unknown, expired, revoked, sharing turned off, item gone, sharer suspended) with one error, and `Public` serves the route with no-store, no-referrer, noindex, nosniff and a script-free Content-Security-Policy, and one neutral 404 page for every failure. The visitor's card shows a title, source, date, plain-text summary, chosen highlights, the sharer's note and name, the expiry and one action; outbound links must be public web addresses. An app may add full content it has already sanitized, and widen `img-src` and similar for that response only. The create form, one-time copy panel, link list and the owner's on and off switch work without JavaScript, and their styles are in `components.css`. Apps keep links in their own database through a six-method `Store`; `sharelinktest` checks that store, including limits under concurrent creates, and the app's public route. No app uses it yet. See [share links](share-links.md).

## OIDC module 0.1.1

`github.com/airencracken/comfylib/oidc` requires go-jose 4.1.6, which fixes GO-2026-6810, 6812 and 6813 in the JSON Web Signature and Encryption parsing the module uses. The apps already required 4.1.6 themselves, so no shipped binary carried the older version. Tagged `oidc/v0.1.1`.

## 0.15.1

- The shared workflows build with Go 1.26.12, which fixes the standard library vulnerabilities in `net/http` and `mime/multipart` that the apps' vulnerability scans reach (GO-2026-7037, 7039, 7049, 7051 and 7052). GO-2026-7038 in `encoding/json/v2` is fixed only in Go 1.27.5; no app reaches it. The release-dispatch contract now accepts any exact Go release that has these fixes (1.26.12 or later on 1.26, 1.27.5 or later on 1.27) instead of requiring 1.26.11, so apps can move to patched Go without a matching comfylib change each time.

## 0.15.0

- `tools/mutate.py --shard I/N` and `tools/fuzz.sh FUZZTIME I/N` split mutation entries and fuzz targets across parallel CI jobs; the shards together run every entry and target once. comfylib's own CI now runs its checks as parallel jobs. See [mutation tables](mutation-testing.md#sharding-in-ci).
- `passkey` adds optional passkey sign-in. An operator can let members use a passkey instead of an authenticator code after their password, with recovery codes as the fallback, and separately let them sign in with a passkey alone, which must check a PIN or biometric. Both are off by default; then the package registers no routes and renders nothing. The app keeps passkeys in its own database through a five-method `Store`. comfylib runs the WebAuthn ceremonies with the standard library: ES256, EdDSA and RS256 keys, none attestation, single-use challenges bound to the browser, strict origin, RP ID and flag checks, a bounded CBOR decoder, and signature counters that refuse a copied key. `ui.Assets()` now serves `passkey.js`, which reveals passkey controls only in browsers that support them and needs no CSP change. `passkeytest` gives apps a software passkey and contract checks for their store. No app uses it yet. See [passkeys](passkeys.md).
- `apiscope` gives every app the same API key scopes. An app declares its scopes once with labels and descriptions for keys pages, stores each key's scopes in one canonical form, and registers each API route with the scope it needs. Requests without a valid key get 401, and keys lacking the scope get 403 with `error="insufficient_scope"`, as RFC 6750 describes. `Bearer` reads tokens in the header shapes Imvault, Tidings and Overlook already accept. `apiscopetest` checks from an app's route tests that every API route declares and enforces its scope. See [API key scopes](api-scopes.md).
- `tools/mutate.py --check` checks every mutation entry against the tree without running tests: the file exists, `before` occurs once and differs from `after`, and `run` names exactly one test (`^TestName$`, optionally with `/subtest`) that the package defines. It lists every problem and exits 1. comfylib's `make check` runs it as `test-mutation-anchors`, and thirteen comfylib entries that named two tests or none precisely now name one. See [mutation tables](mutation-testing.md) for adding it to an app.
- `health` serves the standard `/healthz` answer: `ok`, or `unavailable` when the app's readiness check fails, with the release in a validated `Comfyware-Version` header. `health.NewClient` checks it with a fixed policy: no proxy, a timeout, 16 KiB of headers, 64 bytes of body and at most three redirects within the same scheme, host and port. See [health checks](health.md).
- `displaytime.ParseLocal` and `ParseFuture` read a `datetime-local` form value in the member's timezone. `ParseFuture` also requires a time after now and within a horizon. Skipped daylight-saving times move forward and repeated ones name the first occurrence, as RFC 5545 calendars do. See [display time](display-time.md).
- `publicweb` validates addresses a server fetches for a member: http or https on ports 80 and 443, no credentials or control characters, no local, internal or dotless names, and no private IP literals. Its `Dialer` resolves names itself and refuses any private answer, so DNS rebinding cannot reach the private network. See [public web addresses](public-web.md).
- `csp` adds a source to one directive of a strict base policy for a single response. It only widens the policy, starting a missing directive from its fallback, and refuses unsafe keywords, wildcards and anything that could split the header. See [Content Security Policy](csp.md).
- `plaintext.Line` cleans one line of display text and `plaintext.Note` cleans multi-line notes: control characters, line separators and the byte order mark go, whitespace collapses, and a rune limit applies. `Line` also drops bidirectional overrides. See [plain text](plain-text.md).
- `perftest.NoFullScan` fails a test when SQLite's plan reads a whole table, and `perftest.Budget` fails when a handler's latency percentile is over a budget, with any allowance for slow CI written in the test. See [performance tests](performance-tests.md).

## 0.14.0

- `ui.Collage` renders a cover of up to four thumbnails for an album or other collection: the newest leads at full height, the rest stack beside it, and a "+N" badge counts what the cover leaves out. An empty collection gets a placeholder. The styles live in `components.css`. See [collages](collage.md).

## 0.13.0

- `comfy-rehearse-restore` verifies backups for Folkweave, Imvault, Songstead, Tidings, and Witmoot. It restores and migrates a private temporary copy using the application binary and removes the copy after checking it.

## 0.12.0

- The `invitation` package defines a seven-day default, validates custom lifetimes and calculates expiry in UTC. Apps can allow no expiry or require a finite lifetime for delegated invitations.

## 0.11.0

- `websearch` provides shared browser search URLs and structured results from SearXNG, Brave Search, and Kagi. Brave searches cover all countries by default.
- The coordinated release checker accepts Overlook and ComfySSO in the suite catalog.

## 0.10.1

Community sign-in allows the account-link form to redirect to the configured OpenID Connect issuer. The account page loads the shared stylesheet and supports Overlook alongside the other five apps.

## 0.10.0

The navigation package validates local list URLs and preserves row anchors in detail links. Shared browser checks verify that returning to a list brings the intended row back into view.

## 0.9.0

`comfy-doctor` checks service settings, the data directory, the public URL, and the last recorded verified backup across the five apps. Reports omit configuration values and paths. Pass `--probe` to request the configured public health endpoint.

## 0.8.0

- `totp` provides the same authenticator codes and recovery-code digests
  Imvault has used for existing enrollments.
- `twofactor` adds optional enrollment and sign-in to apps with SQLite accounts.
  It encrypts secrets, rejects reused codes, limits attempts, and issues a session
  only after verifying the second factor.

## 0.7.4

- The Go consumer validator reads templates and source files within the
  checkout's internal directory and rejects symlinks that lead outside it.

## 0.7.3

- The shared app validator runs in Go. It checks dependency pins, reusable
  workflow references, and the shared assets and launchers used by each app.
- Maintenance commands leave the pinned Go module cache unchanged. Python
  tools run with bytecode writes disabled, including in offline package builds.

## 0.7.2

- Color palettes change colors only. Each app keeps its own fonts and heading
  weights when a member or owner changes the palette or light/dark theme.
- Shared browser checks verify that every palette and theme preserves the
  app's typography.

## 0.7.1

- Sizes use powers of 2 across Comfyware. `ui.Size` now formats binary units
  ("5 MiB", "2.5 GiB"), and the admin dashboard and backup status use it, so
  every size reads the same way ("2 KiB", not "2.0 KiB").
- The release tooling no longer expects an Alpine license file in Imvault,
  which dropped Alpine.

## 0.7.0

### Analytics measure site health, not people

- `analytics` now counts requests per UTC day and route pattern: status
  classes, a latency histogram and bytes served, through
  `Monitor.Middleware`. It also counts failed sign-ins, rate-limited attempts
  and rejected invitation or reset links. It stores no account or content IDs,
  usernames, IP addresses, user agents, referrers, paths or query strings.
- `Initialize` drops the per-account sign-in and per-item view table. Use
  `RemoveDetail` to run that step in your own migration.
- The admin dashboard shows Site health (requests, error rate, median and 95th
  percentile response time, data served, slowest routes, routes with errors)
  and Security. It no longer shows sign-ins by account, most viewed content,
  content views or active accounts.
- The dashboard shows "The last backup failed. Check the server log." instead
  of the raw backup error (`autobackup.Status.Summary`). The runner still logs
  the error.
- `admin.RenderAccountSupport` shows one account's last sign-in and rate-limit
  state. `ratelimit.Window.Peek` and `ratelimit.Limiter.Peek` read that state
  without spending an attempt.
- `analyticstest.Run` checks the new storage. `tools/check_metrics.mjs`
  accepts dashboards with or without the Site health section and checks styles
  against each app's tokens.

### One token set and palettes

- Shared styles read only `--comfy-*` tokens with neutral defaults. Headings,
  sizes and corners come from tokens; the metrics dashboard no longer has its
  own palette.
- `palettes.css` adds `sage` and `slate`, each with light and dark values.
  `ui.ParsePalette`, `ui.SiteDefault` and `ui.PaletteAttrs` let an owner set a
  site palette.
- `theme.js` and `ui.ThemePicker` replace each app's theme script and picker:
  System, Light or Dark plus a palette, applied before drawing.
- `suite.js` adds a Copy link button to inputs marked `data-comfy-copy`.
- The setup page stylesheet is readable and uses the tokens.

### Error pages

- The new `problem` package writes plain-language pages for 400, 403, 404, 413,
  422, 429 and 500 inside the app's layout, sends JSON to API clients, keeps
  `HX-Refresh` on expired htmx forms and logs internal detail capped at 512
  bytes.

### Plain limits

- `password.Validate` measures bcrypt's real limit (`MaxBytes`, 72 bytes) and
  returns plain errors: `ErrTooShort` ("Use at least 12 characters."),
  `ErrTooLong` ("Use a shorter password.") and `ErrInvalid`. `password.Fits`
  checks the byte limit at sign-in.
- `ui.Size` formats byte counts for user copy. (0.7.1 switched it to binary units.)

### Maintenance

- `scripts/comfy.py check-docs` (`tools/check_docs.py`) checks that the README
  and release notes agree with `VERSION`.

### Suite

- `suite.DiscussionStore` holds pending discussion returns.
  `suite.RenderDiscussionPage` takes a `DiscussionPage`.

### Deprecated, removed in 0.8.0

- `analytics.RecordLogin`, `RecordView`, `RecordViews`, `Track` and
  `ForgetMember` do nothing. `Kind` and its constants, `Account`, `Login`,
  `Content`, `Event`, `Label`, `MemberID` and `NumericID` remain unused.
  `Summary.Logins`, `ActiveMembers`, `Views`, `LoginsByAccount`, `Popular` and
  `Daily.Logins` and `Daily.Views` are always empty. `Collect` ignores its
  accounts query.
- The fallback from tokens to older app variables. See
  [theming](theming.md#deprecated-fallback).
- `suite.PrepareDiscussion`, `CheckDiscussion`, `FinishDiscussion` and
  `RenderDiscussion`.

### Breaking changes

All exported Go names still compile. These behave differently:

- Upgrading deletes stored per-account sign-ins and content views.
- Successful sign-ins and content views are no longer counted, so dashboards
  that read the deprecated fields show zeros.
- Dashboard headings and captions changed; browser tests that look for
  "Activity" or "Recent sign-ins by account" must change.
- Shared CSS no longer defines `--comfy-ink`, `--comfy-panel`, `--comfy-line` or
  `--invitation-*`. Apps that read them must use the new tokens.
- Without a token mapping or palette, the dashboard uses the app's older
  variables or neutral system colors instead of its fixed blue-gray palette.
- The dashboard no longer shows the raw backup error.
- `password.Validate` errors have new text; code that matched the old string
  should use `errors.Is` with `ErrTooShort`, `ErrTooLong` or `ErrInvalid`.
- `analyticstest.Run` checks the new tables, and `check_metrics.mjs` no longer
  accepts the per-account and per-item tables.

## 0.6.0

Adds saved display timezones: strict IANA validation, embedded timezone data,
account controls, device detection without autosave, server-side formatters and
a bounded template cache. Admin times follow the reader; reporting days stay
UTC. See [display time](display-time.md).

## 0.5.0

Adds sign-in and content-view analytics with 90-day retention, and one shared
admin dashboard layout and palette checked in all five apps.

## 0.4.3

Requests the selected module version explicitly during cold-cache preflight, so
Go returns origin metadata on its first download.

## 0.4.2

Makes browser checks a required publication gate and passes the exact source
reference. Checks native archives against their declared file layouts.

## 0.4.1

Fixes metrics browser tooling for apps with bare module names. Container
contracts follow pinned shared workflow references.

## 0.4.0

Adds `admin` and `ratelimit`, native metrics browser contracts, pinned shared
workflows (`containers.yml`, `browser.yml`), release preparation, artifact
checks and source-bound release preflight.

## 0.3.0

- Apps import `suite` and serve `ui.Assets()` directly; generated copies and
  sync manifests are gone.
- Adds shared maintenance commands run through `scripts/comfy.py`: service
  configuration, deployment, release checks, archive scans, mutations and
  container releases.
- Adds `--oidc-version` to coordinated dependency rollouts.

## OIDC module 0.1.0

`github.com/airencracken/comfylib/oidc` replaces app-local OpenID Connect
adapters. Tagged `oidc/v0.1.0`. See [its README](../oidc/README.md).

## 0.2.0

- Adds app navigation, OpenID Connect flow state, explicit identity links and
  discussion returns to `suite`.
- Adds shared menus, focus styles, form disclosures and density preferences.
- Adds audit, dependency rollout and release archive scanning tools.
- Redacts service configuration values from errors.
- Requires Go 1.26.11 or later.

## 0.1.8

Adds `password.Flags` and `password.Source` for account commands, and the
`setup` package for the first-owner page. See [setup](setup.md).

## 0.1.7

Adds `ui.Assets()` with `accounts.css`, the browser helpers in `ui/uitest`, and
`invitation.State.Status`.

## 0.1.6

Adds `autobackup`.

## 0.1.5

Adds `memberprofile`.

## 0.1.4

Adds `profileimage`: 2 MiB input, 512 by 512 pixels, up to 64 GIF frames, with
still and animated versions.

## 0.1.3

Adds `password.WithHiddenInput`, which turns off terminal echo before the first
prompt and restores it afterwards.

## 0.1.2

Adds `password.Confirm` and `brandimage.Normalize` (2 MiB, 2048 by 2048 pixels,
one PNG out).

## 0.1.1

Adds `reference` for Witmoot discussion handoffs, and `token.SessionCSRF`.
