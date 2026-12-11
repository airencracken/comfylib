// SPDX-License-Identifier: AGPL-3.0-or-later

// Package join lets somebody without an invitation ask to join a Comfyware
// app. They choose a username and password and write a short message to the
// owners; that makes a pending account, which can do nothing until an owner
// approves it. Owners see the queue, approve or decline each request, and a
// request nobody answers is deleted after 30 days. Approval keeps the
// message and records which owner approved and when, so a member's admin
// entry can show how they joined ([Record]).
//
// A valid invitation always skips approval, in every mode but [ModeClosed],
// which refuses invitations too ([Mode.AdmitsInvitations]).
//
// comfylib owns what is the same in every app: the sign-up modes, the
// request form and its checks, the cap on outstanding requests and the
// per-visitor rate, which owners change while the app runs ([Limits]), the
// waiting page a pending account sees instead of the app, the signed waiting
// ticket that page runs on, the owner queue, the badge and the owners'
// email.
//
// The app owns its accounts. It keeps the pending state on its own users
// table through a small [Store], hashes passwords, applies its username
// rule, refuses pending accounts in every credential check it has, and
// decides who is an owner.
//
// A pending account never gets a member session. Signing in with its
// password sends it to the waiting page on a short-lived ticket instead, so
// every member route and every API route refuses it the way it refuses
// anybody who is signed out.
//
// See docs/join-requests.md for the integration steps and the Store
// contract. jointest holds an in-memory Store and the checks an app runs
// against its own Store and routes.
package join
