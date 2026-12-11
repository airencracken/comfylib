// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"context"
	"errors"
	"time"
)

// Errors a Store returns. Wrap them or return them as they are; callers use
// errors.Is.
var (
	// ErrNotFound reports no link with the digest, or no link with the id
	// that the caller may revoke.
	ErrNotFound = errors.New("sharelink: no such link")
	// ErrItemLimit reports an item that already has Limits.PerItem working
	// links.
	ErrItemLimit = errors.New("sharelink: this item already has as many working links as it may")
	// ErrMemberLimit reports a member who already has Limits.PerMember
	// working links.
	ErrMemberLimit = errors.New("sharelink: you already have as many working links as you may")
)

// Item names what a link shows. comfylib never interprets it: Kind is the
// app's name for the type of thing, such as "story" or "album", and ID is
// the app's identifier for it, such as a decimal row id.
type Item struct {
	// Kind is 1 to 32 characters of a to z, 0 to 9 and hyphen.
	Kind string
	// ID is 1 to 128 printable ASCII characters without spaces.
	ID string
}

// Link is one share link as a Store keeps it. Nothing in it is secret: the
// token itself is never stored.
type Link struct {
	// ID is the store's identifier, positive, assigned by Store.Create.
	ID int64
	// Item is what the link shows.
	Item Item
	// Member is the account that made the link.
	Member int64
	// Key holds the token's lookup prefix and digest.
	Key
	// Note is the creator's optional note, shown on the card. It has
	// already been cleaned with plaintext.Note.
	Note string
	// Include lists app-defined parts the creator chose to show, such as
	// highlight ids or "download". Order is kept.
	Include []string
	// Created and Expires are UTC and whole seconds.
	Created, Expires time.Time
	// Revoked is when the link was revoked, or zero. A revoked link stays
	// listed so its creator can see what was shared and when it stopped.
	Revoked time.Time
}

// Status names a link's state for the management list.
type Status string

// The states a link can be in.
const (
	Working Status = "working"
	Expired Status = "expired"
	Revoked Status = "revoked"
)

// Status reports the link's state at now. A link works until the instant it
// expires: at Expires it has expired.
func (l Link) Status(now time.Time) Status {
	switch {
	case !l.Revoked.IsZero():
		return Revoked
	case !now.Before(l.Expires):
		return Expired
	}
	return Working
}

// Active reports whether the link works at now.
func (l Link) Active(now time.Time) bool { return l.Status(now) == Working }

// Limits caps working links. A Store counts links that are not revoked and
// whose Expires is after the new link's Created.
type Limits struct {
	// PerItem caps the working links one item may have, across members.
	PerItem int
	// PerMember caps the working links one member may have, across items.
	PerMember int
}

// DefaultLimits returns 10 working links per item, as Imvault allows per
// album, and 100 per member.
func DefaultLimits() Limits { return Limits{PerItem: 10, PerMember: 100} }

// Filter selects links to list. The zero value lists every link.
type Filter struct {
	// Member, when positive, keeps only that member's links.
	Member int64
	// Item, when its Kind is set, keeps only links to that item.
	Item Item
	// WorkingAt, when not zero, keeps only links working at that time.
	WorkingAt time.Time
	// Limit, when positive, caps how many links are returned.
	Limit int
}

// Store keeps share links in the app's database. Every method must be safe
// for concurrent use. sharelinktest.CheckStore checks each promise below.
type Store interface {
	// Create saves link, which has no ID yet, and returns it with its new
	// ID. In one transaction it must count the item's and the member's
	// working links at link.Created and refuse with ErrItemLimit or
	// ErrMemberLimit when either has reached its limit, so concurrent
	// creates can never exceed a limit. It stores the digest, never a
	// token.
	Create(ctx context.Context, link Link, limits Limits) (Link, error)
	// Lookup returns the link whose digest is key.Digest, whatever its
	// state, or ErrNotFound. A store that indexes the prefix may find the
	// row by key.Prefix; the caller compares digests in constant time.
	Lookup(ctx context.Context, key Key) (Link, error)
	// List returns the links the filter selects, newest first (by Created,
	// then by ID).
	List(ctx context.Context, filter Filter) ([]Link, error)
	// Revoke sets Revoked to at on the link with the id only if member made
	// it, keeping an earlier Revoked. It reports whether such a link exists.
	Revoke(ctx context.Context, id, member int64, at time.Time) (bool, error)
	// RevokeAny is Revoke for the household owner: any member's link.
	RevokeAny(ctx context.Context, id int64, at time.Time) (bool, error)
	// RevokeMember revokes every working link the member made, for example
	// when the account is suspended, and reports how many it revoked.
	RevokeMember(ctx context.Context, member int64, at time.Time) (int, error)
}
