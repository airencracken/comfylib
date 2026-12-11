// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sharelink gives Comfyware apps expiring links that show one item,
// such as a story, an album or a post, to somebody without an account.
//
// comfylib owns what is the same in every app: the lifetimes a link may
// have, minting tokens and keeping only their digests, resolving a presented
// token to a working link with one answer for every failure, the headers and
// neutral page of the public route, and the card and management templates.
// The app owns its data: it stores links through a small [Store], keeps the
// owner's on and off switch, says whether an item still exists and its
// creator may still share it, and fills in the [Card] a visitor sees.
//
// See docs/share-links.md for the integration steps and the Store contract.
// sharelinktest holds an in-memory Store and the checks an app runs against
// its own Store and public route.
package sharelink
