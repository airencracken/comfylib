# comfylib

Shared Go packages, styles and tools for the Comfyware apps: Folkweave, Imvault,
Songstead, Tidings and Witmoot.

The core module uses only the Go standard library. Each app pins an exact
version. The optional [`oidc`](oidc/README.md) module is versioned separately
and carries its own dependencies.

Build with Go 1.26.12 or later on 1.26, or Go 1.27.5 or later on 1.27.

## Packages

| Package | What it does |
| --- | --- |
| [`admin`](admin) | Renders the owner metrics dashboard and one account's sign-in state. Apps supply queries and access checks. |
| [`analytics`](analytics) | Counts requests, response times and security events per day and route. See [site health metrics](docs/analytics.md). |
| [`analytics/analyticstest`](analytics/analyticstest) | Checks the analytics storage against an app's SQLite driver. |
| [`apiscope`](apiscope) | Declares API key scopes, reads bearer tokens and requires one scope per API route, with RFC 6750 refusals. See [API key scopes](docs/api-scopes.md). |
| [`apiscope/apiscopetest`](apiscope/apiscopetest) | Proves from an app's route tests that every API route declares and enforces a scope. |
| [`autobackup`](autobackup) | Schedules compressed private snapshots with bounded retention, and makes a verified one before an app upgrades its database. See [backups before an upgrade](docs/upgrade-backups.md). |
| [`brandimage`](brandimage) | Bounds uploaded PNG, JPEG and GIF branding images and converts them to PNG. |
| [`clientip`](clientip) | Finds the client address and scheme behind trusted proxies. |
| [`connect`](connect) | One approval gives Overlook read-only access to a member's account in another app: the approval page, one-time codes and the servers' exchange. See [connecting apps](docs/connect.md). |
| [`connect/connecttest`](connect/connecttest) | A contract check for an app that serves `connect`. |
| [`csp`](csp) | Builds a Content-Security-Policy per response by safely adding a source to a strict base policy. See [Content Security Policy](docs/csp.md). |
| [`diagnostics`](diagnostics) | Checks service settings, public URL and last recorded verified backup. |
| [`displaytime`](displaytime) | Validates and formats saved account timezones, and reads `datetime-local` form values in them. See [display time](docs/display-time.md). |
| [`health`](health) | Serves `/healthz` with a validated `Comfyware-Version` header and checks it with a hardened client. See [health checks](docs/health.md). |
| [`invitation`](invitation) | Reports whether an invitation is open, revoked, expired or used up. |
| [`join`](join) | Requests to join: a pending account with a message to the owners, a waiting page instead of the app, the owners' queue, badge and email, a cap and rate limit owners can change, and a record of who approved each member. Apps keep the pending state on their users table. See [requests to join](docs/join-requests.md). |
| [`join/jointest`](join/jointest) | An in-memory pending-account store and contract checks for an app's store and routes. |
| [`keyfile`](keyfile) | Loads a key from its own file and creates it atomically on first use. |
| [`navigation`](navigation) | Validates local return URLs and preserves list and detail anchors. |
| [`memberprofile`](memberprofile) | Validates optional names, bios and profile links. |
| [`oidc`](oidc) | Separate module: OpenID Connect sign-in for existing local accounts. |
| [`passkey`](passkey) | Optional passkey sign-in, as the second step or without a password. Off unless the operator turns it on. See [passkeys](docs/passkeys.md). |
| [`passkey/passkeytest`](passkey/passkeytest) | A software passkey, an in-memory store and contract checks for an app's passkey storage. |
| [`password`](password) | Reads confirmed passwords from a hidden prompt, stdin or a private file. |
| [`perftest`](perftest) | Fails scale tests on SQLite full table scans and on handler latency over a budget. See [performance tests](docs/performance-tests.md). |
| [`plaintext`](plaintext) | Cleans one-line display text and multi-line notes of control and separator characters within a rune limit. See [plain text](docs/plain-text.md). |
| [`privdrop`](privdrop) | Re-runs admin commands as the service account instead of root. |
| [`problem`](problem) | Writes plain-language error pages inside the app's layout, or JSON for API requests. |
| [`profileimage`](profileimage) | Bounds account pictures and makes still and animated versions. |
| [`proxyconfig`](proxyconfig) | Prints a checked Caddy, nginx or Apache site configuration. |
| [`proxyconfig/proxytest`](proxyconfig/proxytest) | Runs those configurations in real nginx and Apache servers. |
| [`publicweb`](publicweb) | Validates public web addresses and dials only public IPs, against SSRF and DNS rebinding. See [public web addresses](docs/public-web.md). |
| [`ratelimit`](ratelimit) | Bounded in-memory token buckets and fixed windows. |
| [`reference`](reference) | Validates web addresses and prepares Witmoot discussion drafts. |
| [`sandbox`](sandbox) | Confines a service and its children with Bubblewrap. |
| [`setup`](setup) | Serves the first-owner setup page. See [setup](docs/setup.md). |
| [`sharelink`](sharelink) | Expiring links that show one item to somebody without an account: fixed lifetimes, digest-only tokens, one neutral answer for every failure, the visitor's card, the management forms and a member's "Revoke all my links" control. Apps keep links in their own database. See [share links](docs/share-links.md). |
| [`sharelink/sharelinktest`](sharelink/sharelinktest) | An in-memory share link store and contract checks for an app's store, public route and revoke-all route. |
| [`smallnet`](smallnet) | Reads and writes the files of small neural nets that ship inside an app, safely on damaged ones. See [small nets](docs/small-nets.md). |
| [`smtp`](smtp) | Sends transactional mail through a relay that must use TLS. |
| [`suite`](suite) | App navigation, linked sign-in and discussion returns. See [suite](docs/suite.md). |
| [`svcconfig`](svcconfig) | Reads a service's settings the way OpenRC or systemd passes them. See [configuration](docs/configuration.md). |
| [`token`](token) | Mints tokens, hashes them for storage and compares them in constant time. |
| [`totp`](totp) | Authenticator code verification and compatible recovery-code generation. |
| [`twofactor`](twofactor) | Optional authenticator enrollment and a second sign-in step for apps backed by SQLite. |
| [`websearch`](websearch) | Browser search choices and structured search through SearXNG, Brave Search, and Kagi. |
| [`ui`](ui) | Shared styles, palettes, theme picker and browser scripts, plus `Size` for user-facing byte counts and `Collage` for collection covers. See [theming](docs/theming.md) and [collages](docs/collage.md). |
| [`ui/uitest`](ui/uitest) | Browser checks for app test suites. Not served by `ui.Assets()`. |

## Shared UI

Serve `ui.Static(ui.Assets())` at `/static/comfyware/` with the prefix stripped.
See [Jump to and static files](docs/suite.md#jump-to). Load `accounts.css`,
`components.css` and, for palettes, `palettes.css` after the app stylesheet.
Load `theme.js` and `suite.js` in `<head>` without `defer`. Pages from the
`passkey` package load `passkey.js` themselves. [Theming](docs/theming.md) lists
the tokens and palettes.

## Operator diagnostics

Run `comfy-doctor APP` in the service environment for Folkweave, Imvault,
Songstead, Tidings or Witmoot. Build it with `go build ./cmd/comfy-doctor`.
The report omits configuration values and paths. Add `--probe` before the
app name to request `/healthz` at the configured public URL. Exit status
1 means a check needs attention, and 2 indicates invalid usage.

[Rehearse a restore](docs/restore-rehearsal.md) with `comfy-rehearse-restore`
for Folkweave, Imvault, Songstead, Tidings, and Witmoot.

## Checks

`make check` runs formatting, vet, cyclomatic complexity, golangci-lint, race
tests, browser helper tests and every mutation table in `mutations/`.
`make test-sandbox` needs `bwrap`, `make test-proxies` needs nginx and Apache,
and `make fuzz-smoke` runs each fuzz target briefly.

`make test-mutation-anchors` runs `tools/mutate.py --check`, which confirms in
about a second that every mutation entry still matches the code and names one
existing test. Apps should add the same check to their own `make check`; see
[mutation tables](docs/mutation-testing.md).

Apps run `tools/mutate.py` and the other tools straight from the pinned module
through `scripts/comfy.py`. See [suite maintenance](docs/suite.md).

## Developing alongside an app

Use a `go.work` file in the app's worktree:

```sh
go work init . ../comfylib
```

Never commit a `go.work` file or a `replace` directive in an app. Release builds
resolve comfylib through the Go module proxy.

## Releases

See [release notes](docs/releases.md).

Licensed under AGPL-3.0-or-later. See [LICENSE](LICENSE).
