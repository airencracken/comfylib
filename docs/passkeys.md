# Passkeys

`passkey` lets a member sign in with a passkey: the screen lock of a phone or
laptop, or a security key. An app can offer it in two separate ways:

- **Second step.** After the password, a passkey stands in for the
  authenticator code. Recovery codes cover a lost passkey.
- **Passwordless.** A passkey signs the member in alone. The passkey must
  check a PIN or biometric every time, so it still counts as two factors.

Both are off by default. With both off, `passkey.New` checks nothing, registers
no routes, `Start` hands sign-in straight back, and `SignInButton` renders
nothing. Members of an instance that has not turned passkeys on never see the
word.

No app uses this package yet. Folkweave, Witmoot, Songstead and Tidings,
which already run the shared `twofactor` package, could adopt it with the
steps below. Imvault could too once it moves to the shared two-factor code.

## Turning it on

The operator decides, with one setting the app reads the way it reads its
other settings (see [configuration](configuration.md)). A suggested shape:

```sh
IMVAULT_PASSKEYS=off            # default
IMVAULT_PASSKEYS=second-step
IMVAULT_PASSKEYS=passwordless
IMVAULT_PASSKEYS=second-step,passwordless
```

The app maps that onto `Config.SecondStep` and `Config.Passwordless`. Passkeys
need the app's public URL, because its host name is the passkey's RP ID and
its origin is the only one accepted. It must be `https` with a host name, or
`http://localhost` while developing. Browsers refuse passkeys on IP addresses.

## Storage

The app owns the tables and implements two small interfaces. `Store` holds
the passkeys; `RecoveryCodes` holds hashed recovery codes and is needed only
for the second step. A SQLite schema that fits:

```sql
CREATE TABLE passkeys (
  id          BLOB PRIMARY KEY CHECK(length(id) BETWEEN 1 AND 1023),
  user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  public_key  BLOB NOT NULL CHECK(length(public_key) <= 2048),
  sign_count  INTEGER NOT NULL DEFAULT 0 CHECK(sign_count BETWEEN 0 AND 4294967295),
  user_handle BLOB NOT NULL CHECK(length(user_handle) = 32),
  name        TEXT NOT NULL CHECK(length(name) <= 256),
  created_at  INTEGER NOT NULL,
  last_used   INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX passkeys_user ON passkeys(user_id, created_at);

CREATE TABLE passkey_recovery (
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  digest  TEXT NOT NULL CHECK(length(digest) = 64),
  PRIMARY KEY(user_id, digest)
) STRICT;
```

The primary key on `id` makes credential IDs unique across the app, which
`Add` reports as `passkey.ErrDuplicate`. The two methods that must be atomic
fit in one statement each:

```go
// RecordUse: compare and set, so two sign-ins racing with one counter
// value cannot both win.
res, err := db.ExecContext(ctx, `UPDATE passkeys SET sign_count=?, last_used=?
 WHERE id=? AND sign_count=?`, next, at.Unix(), id, previous)

// Remove: with keepLast, refuse to delete the member's only passkey.
res, err := db.ExecContext(ctx, `DELETE FROM passkeys WHERE user_id=?1 AND id=?2
 AND (NOT ?3 OR (SELECT count(*) FROM passkeys WHERE user_id=?1) > 1)`, member, id, keepLast)
```

Both report `RowsAffected() == 1`. `UseRecoveryCode` is a `DELETE ... WHERE
user_id=? AND digest=?` that reports whether it deleted a row, and
`ReplaceRecoveryCodes` deletes and inserts in one transaction.

Prove the store from the app's tests with the contract checks:

```go
func TestPasskeyStore(t *testing.T) {
	passkeytest.CheckStore(t, func(t *testing.T) passkey.Store { return newTestStore(t) })
	passkeytest.CheckRecovery(t, func(t *testing.T) passkey.RecoveryCodes { return newTestStore(t) })
}
```

They use members 1 and 2 (`passkeytest.MemberA`, `MemberB`), so create those
users first if the table references `users`. They race concurrent counter
updates, removals and recovery codes, and fail if more than one wins.

## Wiring

```go
passkeys, err := passkey.New(passkey.Config{
	SecondStep:   settings.PasskeySecondStep,
	Passwordless: settings.PasskeyPasswordless,
	PublicURL:    settings.BaseURL,
	AppName:      "Imvault",
	Home:         "/",
	Store:        store,
	Recovery:     store,
	Hooks: passkey.Hooks{
		Request:       func(r *http.Request) (int64, string) { return userID(r), csrfToken(r) },
		CookieName:    stepCookieName, // __Host-imvault-passkey under TLS
		SignIn:        startSession,
		CheckPassword: checkPassword,
		Render:        renderInLayout,
		Fail:          failInternal, // for example problemWriter.Write with status 500
		Allow:         loginLimiter.AllowRequest, // optional, per address
		Suspicious:    logCopiedPasskey,         // optional
	},
})
passkeys.Register(mux)
```

`Request` must return a CSRF token for signed-out visitors too: each challenge
is bound to it, so a challenge cannot be answered from another browser. The
package's forms post the token in a `csrf` field, so the app's existing CSRF
middleware checks them like any other form, including the requests the script
makes. The package also checks it.

After the app verifies a password, it offers the passkey step first and falls
back to its existing second step:

```go
if target, handled, err := passkeys.Start(w, r, user.ID); handled || err != nil {
	// redirect to target, or show err
}
target, handled, err := twoFactor.Start(w, r, user.ID, user.PasswordHash)
```

`Start` only takes over when the second step is on and the member has a
passkey. A member who has both a passkey and an authenticator app uses the
passkey, or a passkey recovery code.

### Routes

| Route | What it does |
| --- | --- |
| `GET /login/passkey` | The second step: a passkey button and a recovery code form. |
| `POST /login/passkey` | Accepts a recovery code. Works without script. |
| `POST /login/passkey/options` | Issues a sign-in challenge (JSON). |
| `POST /login/passkey/verify` | Checks the signed challenge and signs the member in (JSON). |
| `GET /account/passkeys` | Lists passkeys and offers to add or remove one. |
| `POST /account/passkeys` | Removes a passkey or replaces recovery codes. Asks for the password. |
| `POST /account/passkeys/options` | Issues a challenge for adding a passkey. Asks for the password. |
| `POST /account/passkeys/register` | Saves the new passkey (JSON). |

The constants are `passkey.LoginPath` and friends. Link to `AccountPath` from
the account page only when `passkeys.Enabled()`.

### Templates and script

The login template adds the passwordless button where the app wants it:

```html
{{.PasskeyButton}}  <!-- passkeys.SignInButton(csrf); empty unless passwordless is on -->
```

The step and account pages are rendered by the package through the `Render`
hook. Every passkey control starts `hidden`. `passkey.js`, served by
`ui.Assets()` at `/static/comfyware/passkey.js` and loaded by those pages
with `defer`, reveals the controls only when the browser supports passkeys.
Without script, or without support, the passkey option is simply absent and
the recovery code form still works. The script is a static file with no
inline code or handlers, so a strict `script-src 'self'` policy needs no
change. It follows only same-site paths the server returns.

## How it checks a passkey

The package does the WebAuthn ceremonies itself, with the standard library:

- **Challenges** are 32 random bytes, kept in memory for five minutes, bound
  to the browser's CSRF token and to one ceremony, and deleted on first use,
  whether or not that use succeeds.
- **Client data** must name the expected ceremony, the exact origin of the
  public URL, the issued challenge, and must not come from a cross-origin
  frame.
- **Authenticator data** must carry the SHA-256 of the RP ID, the user
  presence flag, the user verification flag for passwordless sign-in, a
  backup state only when the passkey is backup-eligible, and no trailing
  bytes.
- **Keys** are ES256 (P-256), EdDSA (Ed25519) or RS256 (2048 to 8192 bits).
  Points must be on the curve and the key type must match the algorithm.
- **Attestation** must be `none`. The package asks browsers not to reveal the
  authenticator's make, and does not judge it.
- **CBOR** is read by a small decoder that accepts only what WebAuthn uses.
  It refuses tags, floats, indefinite lengths, duplicate map keys, more than
  eight levels or 512 items, and any length beyond the input. Every field
  has a size limit before decoding.
- **Signature counters** of zero are accepted while they stay zero, as many
  synced passkeys send. Otherwise the counter must grow. A counter that
  stays or goes back refuses the sign-in and calls `Suspicious`, because it
  suggests a copied key. The update is compare-and-set, so two racing
  sign-ins with one counter value cannot both succeed.
- **User handles** are 32 random bytes made for a member's first passkey and
  shared by their later ones. They never contain a username or email
  address, which passkey managers may sync.

## Threat model

What it protects against:

- **Phishing.** A passkey only signs for this app's RP ID, and the server
  checks the origin, so a look-alike site gets nothing usable.
- **Replay.** Each challenge works once, for one browser, for five minutes.
- **Account enumeration.** Passwordless sign-in asks for no username and
  lists no passkeys, and every failure, unknown passkey or bad signature,
  gets the same answer.
- **Password guessing past the second step.** The step ticket allows five
  attempts and the package allows twelve sign-in attempts per member in 15
  minutes. `Allow` adds the app's own per-address limit.
- **Copied keys.** Counter regressions are refused and reported.
- **Lockout.** Recovery codes cover a lost passkey in the second step, and
  password sign-in is unchanged. Adding or removing a passkey asks for the
  current password. If `OtherSignIn` says a member has no other way in, their
  last passkey cannot be removed; the store enforces this in one statement,
  so two racing removals cannot both succeed.

Limitations:

- Challenges and step tickets live in memory. A restart only means starting
  sign-in again, but an app running several processes behind one address
  would need sticky sessions. Comfyware apps run one process.
- One app per host name. Two apps on the same host share an RP ID, so a
  passkey made in one would be offered, and refused, in the other.
- The package does not verify attestation, so it cannot restrict sign-in to
  particular authenticator makes.
- Synced passkeys always send a zero counter, so copying cannot be detected
  for them. That is the passkey provider's responsibility.
- A credential ID is not a secret. Someone holding one can learn, from the
  per-member attempt limit, that it is saved here, but not whose it is.
- Passkey recovery codes are separate from authenticator recovery codes.
- The per-member attempt limit also applies to passwordless sign-in, so
  someone holding a member's credential ID can use up that member's passkey
  attempts for 15 minutes. Password sign-in is unaffected.

## Why no WebAuthn library

comfylib's core module uses only the Go standard library, and a test fails if
that changes. Full WebAuthn libraries bring attestation formats, metadata
services and CBOR packages that this subset does not need. The subset here,
none attestation and three key types, is a few hundred lines that can be read
against the specification, fuzzed, and mutation-tested like the rest of
comfylib. `crypto/ecdsa`, `crypto/ed25519` and `crypto/rsa` do the
signatures.

## Testing an app's wiring

`passkeytest.NewAuthenticator(origin)` is a software passkey. Feed it the
`publicKey` member of an options response and it returns what the browser
script would post back. `Algorithm`, `UserVerified`, `CounterStep`, `Clone`
and `Edit` let a test cover each algorithm, missing verification, counters
and tampered responses. `passkeytest.NewMemory()` is an in-memory store.
