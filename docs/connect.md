# Connecting apps

`connect` lets a member give Overlook read-only access to their account in another Comfyware app with one approval. Nobody sees or copies a key.

1. In Overlook, the member presses **Connect**. Overlook sends the browser to `/connect` on the app, with Overlook's address, a state and a code challenge.
2. The app shows who is asking and what they will be able to read, and asks for the member's password under the same rule as making a key by hand. **Allow** sends the browser back with a code that works once, for two minutes.
3. Overlook's server trades the code and its verifier for a read-only key. The key never reaches a browser, an address or a log.

The browser returns with the address the member approved at, and Overlook stops unless that is the app it asked, so a wrong or hostile address cannot collect a key for another app.

It is the OAuth 2.0 authorization code flow with PKCE and issuer checks, without client registration. Addresses must use HTTPS, or HTTP on the same machine, unless whoever runs the apps allows [plain HTTP on a home network](#plain-http-on-a-home-network).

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
| `PlainHTTP` | From `connect.ParsePlainHTTP`, so `<APP>_HOME_HTTP` works the same in every app. |
| `SignIn`, `Cookie`, `Secure`, `Page` | The sign-in path, cookie name, HTTPS setting and look. |

Then:

- Route everything `provider.Handles(r)` reports to the provider, **ahead of** the app's session and CSRF checks. It makes both checks itself, and `/connect/token` and `/connect/end` are called by a server that has no session. Keep the app's request logging and trusted-proxy handling in front of it.
- Wherever a sign-in finishes, including second factors, passkeys and shared sign-in, redirect to `provider.AfterSignIn(r, fallback)`. Otherwise somebody who had to sign in first never gets back to the approval page.
- Run `connecttest.Check` against the running app. It covers the routes, the approval form, one-time codes, and whether the app's API accepts the key and refuses it once ended. `connecttest.CheckHome` checks the app with `PlainHTTP` on and off.

Members end a connection by revoking the key in the app, where it is listed as `Overlook (home.example.org)`, or from Overlook.

## Plain HTTP on a home network

`<APP>_HOME_HTTP=true`, such as `OVERLOOK_HOME_HTTP=true`, lets an app connect over plain HTTP at a private IP address: `10.x.x.x`, `172.16.x.x` to `172.31.x.x`, `192.168.x.x`, or an IPv6 address starting with `fc` or `fd`. It is off by default.

**Nothing sent this way is encrypted.** Other devices on the network could read passwords, sessions and keys. Use it only on a network where you trust every device, and never on an app that can be reached from the internet. HTTPS is always the better choice.

Set it on Overlook and on each app that Overlook, or your browser, reaches over plain HTTP. An app at an HTTPS address needs it too when Overlook itself is opened over plain HTTP. Names and other addresses work once listed, because only the person running the app knows where they lead. `OVERLOOK_HOME_HTTP="nas.local,100.64.0.0/10"` allows private addresses, the name `nas.local` and every address in that range. Names match exactly. Ranges wider than `/8`, or `/32` for IPv6, are refused.

A name is the better choice when a router hands out changing numbers: an app whose address changes in Overlook has to be connected again by everyone. Overlook's server must be able to look the name up, which a container often cannot do for `.local`.

The approval page says when a connection is not encrypted. An app without the setting refuses, and names the setting to change.

## Using it from Overlook

Only whoever runs Overlook may set an app's address: apps often live on private addresses, so the client does not refuse those. `Client.About` says which app answers at an address. `Flows.Begin` starts a connection for one member's session and `Flows.Return` accepts the browser's return only for that member. `Client.Exchange` gets the key and `Client.End` gives it up.
