// SPDX-License-Identifier: AGPL-3.0-or-later

// Package connect lets a member give another Comfyware app, today Overlook,
// read-only access to their account with one approval, without ever seeing or
// copying a key.
//
// It is the OAuth 2.0 authorization code flow with PKCE (RFC 6749 section 4.1
// and RFC 7636), cut down to the suite: there is no client registration, the
// return path is fixed, and the only access is what the app already offers
// its read-only API keys.
//
//  1. The reader's server makes a [Flow] and sends the browser to the app's
//     /connect page with its own origin, a state and a code challenge.
//  2. The app, serving [Provider], asks the signed-in member to allow it and
//     sends the browser back with a code that works once, for two minutes.
//  3. The reader's server trades the code and its verifier for a key, server
//     to server, with [Client.Exchange].
//
// The key never reaches a browser, an address or a log. A code taken from an
// address is useless without the verifier, which never leaves the reader's
// server. Pending approvals live in memory: a restart only means pressing
// Connect again. Either side ends the connection: the member revokes the key
// in the app, or the reader gives it up with [Client.End].
package connect
