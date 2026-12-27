# Connecting apps

`connect` lets a member give Overlook read-only access to their account in another Comfyware app with one approval. Nobody sees or copies a key.

1. In Overlook, the member presses **Connect**. Overlook sends the browser to `/connect` on the app, with Overlook's address, a state and a code challenge.
2. The app shows who is asking and what they will be able to read, and asks for the member's password under the same rule as making a key by hand. **Allow** sends the browser back with a code that works once, for two minutes.
3. Overlook's server trades the code and its verifier for a read-only key. The key never reaches a browser, an address or a log.

The browser returns with the address the member approved at, and Overlook stops unless that is the app it asked, so a wrong or hostile address cannot collect a key for another app.

It is the OAuth 2.0 authorization code flow with PKCE and issuer checks, without client registration. Addresses must use HTTPS, or HTTP on the same machine.

## Serving it from an app

Make one `connect.Provider` at startup:

| Field | What it does |
| --- | --- |
| `App`, `Scopes` | The suite ID, and the read scope with its description. |
| `Member` | The signed-in member. Never a pending or suspended account. |
| `CSRF`, `CheckCSRF` | The app's session form field. |
| `Prompt` | Whether to ask for the password, what a new key replaces, or why this member cannot connect. |
| `Confirm` | Checks the password, with the app's own limit on guesses. |
| `Stamp` | A value that changes whenever the app revokes a member's keys, such as a digest of the password hash. A reset then ends an approval in progress. |
| `Mint`, `End` | Make a read-only key with the given name; delete the key presented. |
| `SignIn`, `Cookie`, `Secure`, `Page` | The sign-in path, cookie name, HTTPS setting and look. |

Then:

- Route everything `provider.Handles(r)` reports to the provider, **ahead of** the app's session and CSRF checks. It makes both checks itself, and `/connect/token` and `/connect/end` are called by a server that has no session. Keep the app's request logging and trusted-proxy handling in front of it.
- Wherever a sign-in finishes, including second factors, passkeys and shared sign-in, redirect to `provider.AfterSignIn(r, fallback)`. Otherwise somebody who had to sign in first never gets back to the approval page.
- Run `connecttest.Check` against the running app. It covers the routes, the approval form, one-time codes, and whether the app's API accepts the key and refuses it once ended.

Members end a connection by revoking the key in the app, where it is listed as `Overlook (home.example.org)`, or from Overlook.

## Using it from Overlook

Only whoever runs Overlook may set an app's address: apps often live on private addresses, so the client does not refuse those. `Client.About` says which app answers at an address. `Flows.Begin` starts a connection for one member's session and `Flows.Return` accepts the browser's return only for that member. `Client.Exchange` gets the key and `Client.End` gives it up.
