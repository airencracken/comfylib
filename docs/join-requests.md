# Requests to join

`join` lets somebody without an invitation ask to join a Comfyware app. They
choose a username and password and write a short message to the owners. That
makes a pending account, which can do nothing until an owner approves it.

- **The requester** fills in a username, a password under the shared rule (12
  characters to 72 bytes) and an optional message of up to 500 characters.
  Afterwards they see only "Your request is waiting for an owner to approve
  it", with buttons to sign out and to withdraw and delete the request.
  Signing in again later shows the same page. Approval needs no email.
- **Owners** see each request: the username, the message, when it was made,
  and how it came in (the request form, a provider sign-in, a board's join
  page). They approve or decline it. Approval makes an ordinary member, never
  an owner or administrator. Declining deletes the account. A request nobody
  answers is deleted after 30 days.
- **Invitations** keep working and skip approval.

comfylib owns what is the same in every app:

- the sign-up modes and their parser;
- the request form, its own CSRF token, its checks and its order;
- the cap on waiting requests and the per-client rate limit;
- the waiting page, and the signed ticket that lets a pending account reach it
  without ever holding a member session;
- the owners' queue, its decision form, the badge and the owners' email.

The app owns its accounts. It keeps the pending state on its users table
through a small `Store`, hashes passwords, applies its own username rule,
refuses pending accounts in every credential check it has, and decides who is
an owner. `jointest` checks the app's `Store` and routes.

## Current sign-up in each app

Surveyed on 2026-12-10 from each app's `origin/master`.

### Ways an account comes into existence

| | Imvault | Witmoot | Folkweave | Tidings | Songstead | Overlook |
| --- | --- | --- | --- | --- | --- | --- |
| CLI | `create-owner` (alias `create-admin`), always role `admin` | `create-owner`; `witmoot admin` TUI "new owner" | `create-owner`; undocumented `init` on an empty table | `create-owner` | `create-owner` and `create-user` (member); `set-role` | `user-hash` prints a line the operator adds to `OVERLOOK_USERS_FILE` |
| First-run setup | `/setup` via comfylib `setup` | yes | yes | yes | yes | none |
| Web registration | `/register`: open mode only, or with an invitation in any mode | `/join`: Open mode only, or with an invitation in Private | none without an invitation | none without an invitation | `/join`: `open` mode only, or with an invitation | `/join` (named-accounts mode only): `open`, or with an invitation |
| Invitation codes | `/admin/invites`, admins, up to 10000 uses; admit in every mode | `/invites`, owners and `can_invite` members, Private and Open | `/invitations`, owners only, 1 to 50 uses | `/account/invite`, owner, single use | `/invites`, `/admin/invites`, multi-use | `/settings/invitations`, single use |
| Member invites | `can_invite`, 1 to 25 uses, at most 30 days | `can_invite` | no | no | `can_invite` | no |
| Provider sign-in | instance OIDC (`IMVAULT_OIDC_*`) **creates accounts** at `/auth/oidc/complete`, under the same admission check as `/register`; shared comfylib OIDC only links | shared OIDC only links | shared OIDC only links | shared OIDC only links | none | shared OIDC only links, named accounts only |
| Demo | `scripts/demo.sh`: `create-admin` then registers over HTTP | `scripts/demo`: `CreateOwner` and `CreateUser` | `folkweave demo`: bootstrap plus an invited member | demo seed: owner plus invited member | `scripts/demo.py`: `create-user` | none |
| Import or restore | `imvault restore` brings back the whole database, accounts included | `rehearse-restore` only | `folkweave restore`, whole database | `tidings restore`, whole database; `/account/restore` merges reading data only | `restore`, whole database | none |
| API | none | none | none | none | none | none |

comfylib's shared OIDC module never creates an account and never matches by
email: a signed-in member links an identity, and only a linked identity signs
in. Only Imvault's own instance OIDC creates accounts on first sign-in.

### Settings, mail, menus and suspension

| | Imvault | Witmoot | Folkweave | Tidings | Songstead | Overlook |
| --- | --- | --- | --- | --- | --- | --- |
| Sign-up setting | `IMVAULT_ALLOW_SIGNUP`, `IMVAULT_INVITE_ONLY` (both default true), overridden by `/admin/settings` checkboxes; profiles Personal, Group, Public | `settings.mode` personal, private (default), open, on the Settings page | none | none | `JoinMode` closed, invite (default), open, "Who can join?" on `/admin` | `registration_policy.mode` invite (default), open, closed, at `/settings/invitations/mode` |
| Outgoing email | yes: `IMVAULT_SMTP_*`, durable `outbound_mail` queue | yes: `WITMOOT_SMTP_*` | no | no | no | no |
| Owner menu | header link in `layout.html`, sub-navigation `partials/admin_nav.html` | Account dropdown in `layout.html` | Admin link and `admin-nav` partial in `pages.html` | `/admin` link in `pages.html` | `/admin/settings` link in `layout.html` | `ManageInvites` link in `index.html` |
| Roles | member, moderator, admin; `can_invite` | member, owner; `can_invite` | member, owner | `users.owner` boolean | member, owner; `can_invite` | one admin: `OVERLOOK_ADMIN_USER` or the `owner` account key |
| Suspension | `users.disabled`; sessions deleted, API keys refused at check, share links revoked | `users.suspended`; sessions, tokens, drafts and API keys deleted | `users.disabled`; sessions and API keys deleted | `users.suspended`; sessions deleted, triggers delete reading tokens | `users.suspended`; sessions and resets deleted | none; `remove-user` |
| Username rule | `[A-Za-z0-9_.-]{3,32}` | `[a-zA-Z0-9_-]{3,24}` | `[a-z][a-z0-9_]{2,31}` | `[a-zA-Z0-9_-]{2,40}` | `[A-Za-z0-9_-]{3,24}` | `[a-z][a-z0-9_-]{0,31}` |
| "Taken" text | "That username is already taken." | "that username is already in use" | "That username is already in use." | (invitation only) | (not surveyed) | (not surveyed) |
| Sign-in limiter | token bucket, 30 an hour, burst 10 | window, 20 per 15 minutes | window, 20 per 15 minutes | 20 per 15 minutes | window, 20 per 15 minutes | login 20 a minute; join 10 per 15 minutes |

### Sign-up modes beyond open, invite-only and closed

- Imvault's "closed" is not closed: with `IMVAULT_ALLOW_SIGNUP=false` an
  invitation still admits. Its profiles (Personal, Group, Public) set the two
  switches together.
- Witmoot's Personal mode turns joining and invitations off entirely; only
  owners sign in. Open mode also lets new members read older members-only
  conversations.
- Songstead already has an open mode; it is not invitation-only.
- Overlook has three authentication modes: none (loopback only), one owner
  with HTTP Basic, and named accounts from `OVERLOOK_USERS_FILE`. Only the
  last has registration, and accounts in the users file are managed by the
  operator.
- Imvault's instance OIDC is a second way to register, under the same rules
  as `/register`.
- Delegated member invitations exist in Imvault, Witmoot and Songstead.

### Problems found on the way

- Overlook's `joinAccount` checks only `password.Fits`, so the server never
  enforces the 12-character minimum; only the form's `minlength` does.
- Imvault's `docs/accounts.md` still says passwords need eight characters.

### Reusing suspension for the pending state

Pending is a separate state, not a kind of suspension. Suspended accounts are
members with content, history and sometimes roles; unsuspending restores
them, and owners list them with members. A pending account has none of that,
is deleted on decline or expiry, and shows a different page. But every
query that already filters out suspended accounts must also filter out
pending ones, so an app adds `AND join_requested_at IS NULL` beside its
existing `suspended = 0` or `disabled = 0` in its session, API key and
credential lookups.

## Modes

| Mode | Value | Who can make an account |
| --- | --- | --- |
| `ModeOpen` | `open` | Anyone, at once. |
| `ModeRequests` | `requests` | Anyone can ask; an owner approves each account. |
| `ModeInviteOnly` | `invite-only` | Only people with an invitation. |
| `ModeClosed` | `closed` | Nobody on the web. |

`ParseMode(raw, fallback, allowed...)` reads a setting, ignoring spaces and
ASCII case, and accepts only the modes the app offers. Invitations admit in
every mode in which the app accepts them, and skip approval.

## How a pending account is kept out

A pending account never gets a member session. The app's sign-in handler
checks the password as always; its credential check returns `join.ErrPending`
for a pending account, and the handler calls `Pages.SignedIn`, which sets a
waiting ticket and redirects to the waiting page instead of making a session.
Every member route and every API route then refuses the account exactly as
it refuses somebody signed out, whether or not the route was written with
pending accounts in mind.

The waiting ticket is an HMAC-SHA256 over the account id, the request's
nonce and an expiry one day ahead, keyed by the app's secret. It sits in an
HttpOnly, SameSite=Strict cookie (`__Host-` prefixed over HTTPS) and opens
only the waiting page, which offers two forms, sign out and withdraw, each
with a token derived from the ticket. Member routes call
`Pages.RedirectPending` where they find nobody signed in, so a browser with a
working ticket is sent to the waiting page from anywhere.

Each request carries a 128-bit random nonce, made by comfylib and kept with
the pending account until approval. Keys, queue forms and tickets carry it,
and the Store approves and deletes only on a matching nonce. Row ids alone
are not enough: SQLite reuses the highest rowid after a delete, so a request
made just after a declined one can take its id in the same second.

Approval clears the pending state, the message and the nonce. The account
signs in again and gets an ordinary session. Its old ticket shows "Your
request was approved".

## Abuse controls

- **Rate limit.** The form allows 5 requests an hour per client key by
  default; the app passes its trusted-proxy key, and may pass its own
  `ratelimit.Window` or `ratelimit.Limiter`.
- **Cap.** At most 50 requests may wait at once (`Config.Limit`). Beyond it
  the form says requests are paused. The Store counts and inserts in one
  transaction, so concurrent requests cannot pass the cap.
- **Check order.** Closed, message, password, username shape, the app's
  username rule, cap, then whether the username is taken. A closed or paused
  form says only that, so it cannot be used to probe usernames.
- **Usernames.** A pending account holds its username: registration and
  other requests see it as taken, with the same text registration already
  uses. Declining, withdrawing or expiry frees it. Before the app's own rule,
  comfylib refuses empty or over-64-byte names and names with spaces,
  control, format or bidirectional characters.
- **CSRF.** The request form has no session, so it sets a random cookie and
  carries a token derived from it. The waiting page's forms carry a token
  derived from the ticket. The owner queue uses the app's own CSRF check.
- **Plain text.** The message is cleaned with `join.Clean`: bidirectional
  embedding, override, isolate and mark characters are removed, then
  `plaintext.Note` applies. Templates escape it and show its line breaks.
- **Page policy.** The built-in pages send no script and a strict policy:
  `default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self';
  base-uri 'none'; frame-ancestors 'none'`, plus `Cache-Control: no-store`.
  An app that wraps the pages in its own layout keeps its own headers.
- **Bodies.** Posts are capped at 16 KiB.

## Integrating an app

### 1. Keep the pending state on the users table

A migration that fits every app:

```sql
ALTER TABLE users ADD COLUMN join_requested_at INTEGER;   -- NULL for every member
ALTER TABLE users ADD COLUMN join_nonce TEXT
  CHECK (join_nonce IS NULL OR (length(join_nonce) = 32 AND join_nonce NOT GLOB '*[^0-9a-f]*'));
ALTER TABLE users ADD COLUMN join_message TEXT NOT NULL DEFAULT '' CHECK (length(join_message) <= 500);
ALTER TABLE users ADD COLUMN join_via TEXT NOT NULL DEFAULT '';
CREATE INDEX users_join_pending ON users(join_requested_at) WHERE join_requested_at IS NOT NULL;
```

Existing rows stay members. Times are Unix seconds; `join` hands the store
whole UTC seconds. An account made through a provider gets the app's usual
unusable password, as Imvault's `password_set = 0` accounts do.

### 2. Implement `join.Store`

| Method | Promise |
| --- | --- |
| `Create(ctx, account, limit)` | In one transaction (`BEGIN IMMEDIATE`): refuse with `ErrTaken` if any account holds the username by the app's usual comparison; refuse with `ErrPaused` if `limit` pending accounts have `join_requested_at > account.Requested - 30 days`; insert a member-role account with the pending columns, and link `account.Identity` when set. |
| `Lookup(ctx, id)` | A pending account with every field and its nonce, an ordinary one with id, username and `State: Member`, or `ErrNotFound`. |
| `List(ctx, since)` / `Count(ctx, since)` | Pending accounts with `join_requested_at > since`, oldest first, ties by id. |
| `Approve(ctx, key, since)` | `UPDATE users SET join_requested_at = NULL, join_nonce = NULL, join_message = '', join_via = '' WHERE id = ?1 AND join_nonce = ?2 AND join_requested_at > ?3`; report `RowsAffected() == 1`. Never touch the role. |
| `Remove(ctx, key)` | `DELETE FROM users WHERE id = ?1 AND join_nonce = ?2 AND join_requested_at IS NOT NULL`; report whether a row went. Cascades remove the identity link. |
| `Expire(ctx, before)` | `DELETE FROM users WHERE join_requested_at IS NOT NULL AND join_requested_at <= ?1`; report the count. |

Then make every credential check refuse pending accounts: session lookup, API
keys, reading tokens, protocol passwords, password reset and linked
sign-in. The app's username and password check returns `join.ErrPending`
(with the id) only after the password matched.

Run the contract from the app's store tests:

```go
jointest.CheckStore(t, jointest.StoreSetup{
	Open:         openStoreWithOneMember, // "existing" / "existing password 1"
	Hash:         hashPassword,
	Authenticate: func(t *testing.T, s join.Store, user, pw string) (int64, error) { ... },
	Privileged:   func(t *testing.T, s join.Store, id int64) bool { ... },
	IdentityOwner: nil, // set it in an app that links provider identities
})
```

It checks round trips, username reservation and release, the cap and
usernames under 40 concurrent creates, list order and cut-offs, that
approve, remove and expire act only on the pending account and nonce they
name and never on an ordinary member, that a stale key cannot act on a
reused id, approve against remove and against expiry with exactly one
winner, that approval grants no role, and that a pending account's password
gives only `join.ErrPending`.

### 3. Wire the requests and pages

```go
requests, err := join.New(join.Config{
	Store:    store,
	Mode:     settings.SignupMode,    // reads the owner's setting
	Hash:     accounts.HashPassword,
	Username: accounts.ValidateUsername,
	Secret:   keys.JoinTicket,        // 32 bytes or more from the key file
	Notify:   mailOwners,             // optional
})
pages, err := requests.Pages(join.PagesConfig{
	Prefix: "/ask", SignIn: "/login", Cookie: "folkweave", Secure: cfg.HTTPS,
	RateKey: rateKey, Site: siteTitle, UsernameHint: "3 to 32 lowercase letters, digits or underscores",
	Layout:  renderInLayout, // or Page: join.Page{Stylesheets: ...}
})
mux.Handle("/ask", pages)
mux.Handle("/ask/", pages)
```

The routes under the prefix are the form (`GET`, `POST`), `/waiting`,
`/withdraw` and `/leave`. In the sign-in handler:

```go
id, err := accounts.Authenticate(ctx, username, password)
if errors.Is(err, join.ErrPending) && pages.SignedIn(w, r, id) == nil {
	return
}
```

and where a member route finds nobody signed in:

```go
if pages.RedirectPending(w, r) {
	return
}
http.Redirect(w, r, "/login", http.StatusSeeOther)
```

Run `requests.Expire` hourly.

### 4. The owners' queue, badge and email

Render `join.Queue{Requests: list, Action: "/admin/requests", CSRFField: ..., CSRF: ...}`
on an owner page. Its forms post `request` (`ID.NONCE`) and `decision`
(`approve` or `decline`). After its owner and CSRF checks the app calls:

```go
d, err := join.ParseDecision(r.PostForm)
if err == nil {
	err = requests.Decide(ctx, d)
}
```

`ErrNotFound` covers an answered, withdrawn or expired request, a stale
form, and any id that is not a pending account; say "That request is no
longer waiting."

Put `join.Badge(count)` beside the admin menu link on every owner page, with
`count` from `requests.Count`. An app with mail sends `join.OwnerMail` to
each owner from `Notify`; the email quotes the message line by line, keeps
the username and site on one line, and carries no link that approves by
itself.

### 5. Run the route checks

```go
jointest.CheckRoutes(t, jointest.RoutesSetup{
	Handler: app, Requests: requests, Pages: pages,
	Open:          setModeRequests,
	SignIn:        signInThroughTheRealForm,
	MemberRoutes:  []string{"/", "/gallery", "/albums", "/settings"},
	APIRoutes:     []jointest.Route{{Method: "GET", Path: "/api/v1/files"}},
	APICredential: plantAPIKeyRow,
	Privileged:    isAdmin,
	Advance:       clock.Advance,
	Forbidden:     []string{"another member's name", "an album title"},
})
```

It checks the form's CSRF token; that a pending account, just after asking
and after signing in, gets the waiting page on every member route and 401 or
403 on every API route, even with an API key planted for it; that
withdrawing needs the waiting page's token and deletes; that approval makes
an ordinary member who signs in; that declining deletes, frees the username
and leaves a later request with the same id untouched by the old ticket or
decision; and that expiry stops approval at once and deletes on the sweep.

## Adoption plan

Every app adds the migration above, implements the Store on its users table,
adds `AND join_requested_at IS NULL` to its active-account filters, and runs
both contract checks. Approved accounts get the app's member role.

### Imvault

- **Setting.** `IMVAULT_SIGNUP_MODE` = `open`, `requests`, `invite-only` or
  `closed`; when unset the two old switches map as today (`ALLOW_SIGNUP` true
  and `INVITE_ONLY` false is `open`, anything else `invite-only`).
  `/admin/settings` replaces the two checkboxes with four radio buttons stored
  as `signup_mode`. The Group profile could choose `requests`. Whether
  `closed` should stop invitations too is for the owner to decide; until then
  it keeps today's behaviour.
- **Mode table.**

  | Mode | Who can register |
  | --- | --- |
  | `open` | Anybody |
  | `requests` | Anybody can ask; an admin approves |
  | `invite-only` | Only with an invitation |
  | `closed` | Only with an invitation, as `IMVAULT_ALLOW_SIGNUP=false` does today |

- **Routes.** Pages at `/join`; `/register` without an invitation redirects
  there in `requests` mode, and still registers with one.
- **Instance OIDC.** In `requests` mode, `/auth/oidc/complete` without an
  invitation calls `Submit` with the identity (`Via: "provider"`); the Store
  links it in the same transaction. `finishOIDCSignIn` sends a pending
  account to `Pages.SignedIn`.
- **Queue.** `/admin/requests` in `partials/admin_nav.html` ("Requests"),
  badge beside the header Admin link in `layout.html`.
- **Mail.** `Notify` enqueues `OwnerMail` in `outbound_mail` for each admin
  with a verified address.
- **Checks.** `handleLogin`, `sessionMW`, `authenticateKey`, `sharedSignIn`,
  `/forgot`, metrics and the users list leave pending accounts out.

### Witmoot

- **Settings.** Two new checkboxes on the Settings page: in Private, "Let
  people ask to join" (`settings.join_requests`, off); in Open, "Approve new
  accounts" (`settings.approve_open`, off). `Mode` returns `requests` when
  either applies, else `invite-only` (Private), `open` or `closed`
  (Personal). Personal never accepts requests.
- **Mode table.** Personal: owners only. Private: invitation, or a request if
  turned on. Open: anyone, or anyone asks and an owner approves if turned on.
- **Routes.** Pages at `/ask`; `/join` keeps invitation sign-up and links to
  `/ask`; in Open with approval, `/join` without a code redirects to `/ask`.
- **Queue.** A "Requests to join" section on `/members`, badge beside the
  Account menu and its Members item.
- **Mail.** `Notify` sends `OwnerMail` to owners with a confirmed address.
- **Checks.** Session lookup, `NewSession`, `apiKeyUser` and SSH key login.

### Folkweave

- **Setting.** "Let people ask to join" on Settings (`ask_to_join`, off).
  `Mode` returns `requests` or `invite-only`.
- **Routes.** Pages at `/ask`, linked from `/join` and the sign-in page when on.
- **Queue.** A section on `/people`, badge beside the Admin link. No mail.
- **Display name.** A pending account's name is its username until the
  member changes it.
- **Checks.** Session lookup, `requireUser`, `KeyUser`.

### Tidings

- **Setting.** "Let people ask to join" on `/admin` (`ask_to_join`, off).
- **Routes.** Pages at `/ask`, linked from `/login` when on.
- **Queue.** The members panel on `/admin`, badge beside the `/admin` link.
  No mail. Approved accounts have `owner = 0`.
- **Checks.** `Store.Session`, login and the token API.

### Songstead

- **Setting.** `JoinMode` gains `requests`: "Who can join?" offers closed,
  invite, requests and open. The stored value `invite` maps to
  `ModeInviteOnly`.
- **Routes.** Pages at `/ask`; `/join` without an invitation redirects there
  in `requests` mode.
- **Queue.** A section on the admin users page, badge beside the
  `/admin/settings` link. No mail.
- **Checks.** `Store.Session`, login, `APIKeyByPrefix`, owner-issued reset
  links.

### Overlook

Only the named-accounts mode has member accounts, in `registered_accounts`.

- **Setting.** `registration_policy.mode` gains `requests`.
- **Store.** On `registered_accounts`, using its rowid as the id. Approved
  accounts get a `member-…` key.
- **Queue.** Under `/settings/invitations`, badge beside its link for the
  admin. No mail.
- **Checks.** `Accounts.lookup` and the login path; terminal tokens are never
  issued to pending accounts. Using `Submit` also fixes the missing
  server-side 12-character password check.

## Provider sign-in

comfylib's shared OIDC needs no change: it never creates accounts, linking
needs a member session that a pending account never has, and an app's
`SignIn` hook refuses pending accounts like suspended ones. An app that
creates accounts on a provider's first sign-in, as Imvault does, makes a
pending account in `requests` mode through `Submit` with an `Identity` and
no password. Such an account signs in only through the provider, which then
reaches the waiting page.
