# Suite components and maintenance

## Packages and assets

`suite` provides app navigation, OpenID Connect flow state, explicit identity
links and discussion returns. Apps keep their own sessions and permissions
through `suite.AuthHooks`; sign-in never creates an account or matches by
email.

Serve `ui.Assets()` at `/static/comfyware/` and load the styles after your own.
See [theming](theming.md). Browser tests import `ui/uitest/controls.mjs` from
the same pinned module.

The OpenID Connect adapter lives in the separate
[`oidc` module](../oidc/README.md).

## Jump to

Use the **Jump to** button or press Ctrl+K (Command+K on Mac) outside a text
field. Type part of a page or connected app name. Use the arrow keys and
Enter to open a result, or Escape to return. The list comes from the current
header and any marked navigation sections. Filtering stays in the browser.
Apps with a search page also offer to search for the typed words as a final
result. Only selecting that result submits the query.

For a signed-in header, include a hidden button alongside the Account menu.

```html
<button type="button" hidden data-comfy-jump="/search" data-jump-search="Search posts" data-jump-limit="120">Jump to</button>
```

The search path must be local and accept a GET parameter named `q`. Existing
parameters are preserved. For navigation only, leave `data-comfy-jump` empty
and omit the search label and limit. Add `data-comfy-destinations="Library"`
to a navigation element to include its local links. Duplicate destinations
are listed once. Keep the ordinary links available without JavaScript.

## Phone headers

Wrap the header's page links in one element. Leave the Apps menu, **Jump to**
and Account beside it, as direct children of the same `nav`.

```html
<header><a class="brand" href="/"><img src="/static/mark.png" alt=""><span>Folkweave</span></a>
<nav aria-label="Main">
  <details class="comfy-menu comfy-apps">…</details>
  <div class="comfy-nav-links"><a href="/" aria-current="page">Timeline</a> <a href="/search">Search</a></div>
  <button type="button" hidden data-comfy-jump="/search" …>Jump to</button>
  <details class="comfy-menu comfy-account">…</details>
</nav></header>
```

The wrapper has no effect above 760px. Below it, the name and menus share one
row and the links become a second row to swipe, starting at the current page.
Put the name in a `span` so a long one stops at two lines.
With an Apps menu, **Jump to** shows a magnifying glass on small phones, and
phones up to 370px wide show the picture without the name.
It works without JavaScript, apart from that starting position. A wrapped link
is no longer a direct child of the `nav`, so use descendant selectors in app
styles. Signed-out headers without the wrapper are left alone. In browser
tests, `checkSuiteControls` measures the header at phone width.

## Serving embedded assets

Mount the public files under a GET route with the prefix stripped.

```go
mux.Handle("GET /static/comfyware/", http.StripPrefix("/static/comfyware/", ui.Static(ui.Assets())))
```

Use a separate `ui.Static` handler for the app's embedded static directory.
The handler keeps requested files in memory, compresses eligible text files
once, and sends a distinct ETag for each representation. Browsers revalidate
before reuse, so filenames can stay stable across upgrades. Only pass a
finite, immutable public filesystem. Keep uploads and private content on
their existing handlers.

## Discussion returns

Create one `suite.DiscussionStore` per process. `Prepare` adds a return address
to a reviewed Witmoot handoff, `Check` confirms the return belongs to the same
session, item and forum, and `Finish` removes it after the app saves the link.
Returns expire after 20 minutes; a store holds at most 1024, and 16 per session.
`RenderDiscussionPage` shows the confirmation page.

## Maintenance commands

Each app has a small `scripts/comfy.py` launcher. It finds the exact comfylib
version in `go.mod` (with `GOWORK=off`, and with `GOPROXY=off` from a filled
module cache) and runs `tools/app.py`. It never uses a nearby checkout or a
branch. The consumer and workflow checks run in Go. The launcher disables
Python bytecode writes for the remaining maintenance tools so they can run
from a writable Go module cache without changing its contents.

```sh
python3 scripts/comfy.py check
python3 scripts/comfy.py check-docs
python3 scripts/comfy.py service-config
python3 scripts/comfy.py suite-deployment
python3 scripts/comfy.py release-dispatch
python3 scripts/comfy.py test-containers
python3 scripts/comfy.py mutate scripts/mutations/example.json
python3 scripts/comfy.py race --shard 0/3
python3 scripts/comfy.py scan-artifacts dist/app_linux_amd64.tar.gz --scanner /path/to/govulncheck
python3 scripts/comfy.py container-release build --arch amd64 --revision COMMIT
```

Apps keep their Dockerfiles, Compose and service examples, and
`scripts/containers/config.json`. That file names the app, previous version,
port, temporary space, owner command and lifecycle profile (`snapshot` or
`commands`). Publishing needs both architectures and refuses to replace a tag.

`check-docs` checks that the README's "Current release" line, the newest
release-notes heading and documented container tags match `VERSION`, that the
README has no release-note sections, and that it ends with License or Support.
Notes for the next version are allowed when marked unreleased: an
"Unreleased" heading, "unreleased" in the version heading, or a first line
after the heading that starts with "Unreleased". Add it to `make check`.

`check` rejects copied suite packages, assets or tools, `replace` directives,
missing pins and wrong launcher wiring. To upgrade, change the pinned version.

## Audits and rollouts

```sh
python3 tools/audit_suite.py /checkouts --output /tmp/comfyware-audit --mutations --browsers
```

This runs vet, race tests, dependency checks, shared integration checks,
mutations and browsers across all eight projects, and writes a report with
per-command logs. It never pulls, commits, deploys or publishes. Update each
checkout first.

```sh
python3 tools/rollout_comfylib.py v0.3.0 /checkouts/imvault /checkouts/songstead /checkouts/witmoot /checkouts/folkweave /checkouts/tidings
```

This prints the plan. `--oidc-version v0.1.0` also updates the OIDC module.
`--apply` updates clean module files and runs each app's checks; it stops on
the first failure and never commits.

Release workflows scan each archive's executable with govulncheck before
publishing. The scanner refuses unsafe archive paths and archives without an
executable.

## Releasing an app

App workflows pin `.github/workflows/containers.yml` and `browser.yml` to a
commit. Before tagging, run:

```sh
python3 scripts/comfy.py release-plan --require-clean --cold-cache
```

`--output .release/plan.json` records input hashes and the source commit, and
`--verify-plan` refuses changed sources. Add `--catalog
../comfyware/release-catalog.json --suite-root ..` to check app versions,
module pins, website mirrors and overlay recipes against the overlay's catalog.
