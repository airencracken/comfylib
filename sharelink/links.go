// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/airencracken/comfylib/plaintext"
	"github.com/airencracken/comfylib/token"
)

// Sizes of what a member may attach to a link.
const (
	// MaxNote is the longest note, in runes after plaintext.Note.
	MaxNote = 500
	// MaxInclude is the most parts a link may include.
	MaxInclude = 32
	// MaxIncludeValue is the longest include value, in bytes.
	MaxIncludeValue = 64
)

var (
	// ErrUnavailable is the one answer Resolve gives for every link that
	// does not work: malformed, unknown, expired, revoked, outside sharing
	// turned off, the item gone or its creator no longer allowed to share.
	// A visitor must not learn which.
	ErrUnavailable = errors.New("sharelink: this link has expired or is no longer available")
	// ErrDisabled reports a create while the owner has turned outside
	// sharing off.
	ErrDisabled = errors.New("sharelink: sharing by link is turned off on this site")
	// ErrItem reports an Item that is not well formed.
	ErrItem = errors.New("sharelink: malformed item reference")
	// ErrNote reports a note that is too long or not valid UTF-8.
	ErrNote = fmt.Errorf("sharelink: keep the note to %d characters", MaxNote)
	// ErrInclude reports too many include values or a malformed one.
	ErrInclude = errors.New("sharelink: malformed choice of what to include")
	// ErrConfig reports a Config that New refuses.
	ErrConfig = errors.New("sharelink: incomplete configuration")
)

// Config connects the package to an app.
type Config struct {
	// Scheme is the app's token prefix. Required.
	Scheme Scheme
	// Store keeps the links. Required.
	Store Store
	// Enabled reports the owner's switch for outside sharing. While it is
	// off no link resolves and no link can be made; links come back when it
	// is turned on again. The app stores the setting. Required.
	Enabled func(ctx context.Context) (bool, error)
	// Available reports whether a working link may still show its item: the
	// item exists and the visitor may see it through this creator, and the
	// creator's account is not suspended or removed. Required.
	Available func(ctx context.Context, link Link) (bool, error)
	// Limits returns the caps for an item. Nil means DefaultLimits for
	// every item; an app can vary them by item.Kind.
	Limits func(item Item) Limits
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// Links makes, resolves, lists and revokes an app's share links. It is safe
// for concurrent use.
type Links struct {
	cfg Config
}

// New checks cfg and returns Links for it.
func New(cfg Config) (*Links, error) {
	if _, err := NewScheme(string(cfg.Scheme)); err != nil {
		return nil, err
	}
	if cfg.Store == nil || cfg.Enabled == nil || cfg.Available == nil {
		return nil, ErrConfig
	}
	if cfg.Limits == nil {
		cfg.Limits = func(Item) Limits { return DefaultLimits() }
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Links{cfg: cfg}, nil
}

// Scheme returns the app's token scheme.
func (l *Links) Scheme() Scheme { return l.cfg.Scheme }

// Enabled reports the owner's switch.
func (l *Links) Enabled(ctx context.Context) (bool, error) { return l.cfg.Enabled(ctx) }

// Request is what a member asks for when making a link.
type Request struct {
	Member   int64
	Item     Item
	Lifetime Lifetime
	// Note is cleaned with plaintext.Note and must fit MaxNote.
	Note string
	// Include lists app-defined parts to show. The app must check that each
	// value names something the member may share.
	Include []string
}

// Created is a new link and its token, which is shown once.
type Created struct {
	Link  Link
	Token string
}

// Create makes a link. It returns ErrDisabled while sharing is off,
// ErrLifetime, ErrItem, ErrNote or ErrInclude for a bad request, and the
// store's ErrItemLimit or ErrMemberLimit when a cap is reached.
func (l *Links) Create(ctx context.Context, req Request) (Created, error) {
	if req.Member <= 0 {
		return Created{}, fmt.Errorf("sharelink: member must be positive: %w", ErrConfig)
	}
	if !req.Lifetime.valid() {
		return Created{}, ErrLifetime
	}
	if !ValidItem(req.Item) {
		return Created{}, ErrItem
	}
	note, err := plaintext.Note(req.Note, MaxNote)
	if err != nil {
		return Created{}, ErrNote
	}
	if !validInclude(req.Include) {
		return Created{}, ErrInclude
	}
	enabled, err := l.cfg.Enabled(ctx)
	if err != nil {
		return Created{}, fmt.Errorf("sharelink: read the sharing setting: %w", err)
	}
	if !enabled {
		return Created{}, ErrDisabled
	}
	now := l.cfg.Now().UTC().Truncate(time.Second)
	minted := l.cfg.Scheme.New()
	link := Link{
		Item: req.Item, Member: req.Member, Key: minted.Key, Note: note,
		Include: append([]string(nil), req.Include...),
		Created: now, Expires: req.Lifetime.ExpiresAt(now),
	}
	stored, err := l.cfg.Store.Create(ctx, link, l.cfg.Limits(req.Item))
	if err != nil {
		return Created{}, err
	}
	return Created{Link: stored, Token: minted.Full}, nil
}

// Resolve returns the working link a presented token names. Every reason it
// does not work returns ErrUnavailable. Only a failure to read the store or
// the app's callbacks returns another error, which the app should log and
// answer as a server error.
//
// The token's shape is checked before any lookup, so malformed input never
// reaches the store.
func (l *Links) Resolve(ctx context.Context, presented string) (Link, error) {
	key, err := l.cfg.Scheme.Parse(presented)
	if err != nil {
		return Link{}, ErrUnavailable
	}
	enabled, err := l.cfg.Enabled(ctx)
	if err != nil {
		return Link{}, fmt.Errorf("sharelink: read the sharing setting: %w", err)
	}
	if !enabled {
		return Link{}, ErrUnavailable
	}
	link, err := l.cfg.Store.Lookup(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return Link{}, ErrUnavailable
	}
	if err != nil {
		return Link{}, fmt.Errorf("sharelink: look up a link: %w", err)
	}
	if !token.Equal(link.Digest, key.Digest) || !link.Active(l.cfg.Now()) {
		return Link{}, ErrUnavailable
	}
	available, err := l.cfg.Available(ctx, link)
	if err != nil {
		return Link{}, fmt.Errorf("sharelink: check a link's item: %w", err)
	}
	if !available {
		return Link{}, ErrUnavailable
	}
	return link, nil
}

// Actor is who manages links: a member, or the household owner, who may see
// and revoke every member's links. The app decides who is the owner.
type Actor struct {
	Member int64
	Owner  bool
}

// List returns links newest first. A member sees only their own links, so
// filter.Member is replaced by theirs; the owner sees whatever filter selects.
func (l *Links) List(ctx context.Context, actor Actor, filter Filter) ([]Link, error) {
	if !actor.Owner {
		if actor.Member <= 0 {
			return nil, ErrNotFound
		}
		filter.Member = actor.Member
	}
	return l.cfg.Store.List(ctx, filter)
}

// Revoke stops a link working. A member may revoke only their own links; the
// owner may revoke any. A link the actor may not revoke returns ErrNotFound,
// the same as one that does not exist. Revoking twice keeps the first time.
func (l *Links) Revoke(ctx context.Context, actor Actor, id int64) error {
	if id <= 0 {
		return ErrNotFound
	}
	at := l.cfg.Now().UTC().Truncate(time.Second)
	var (
		found bool
		err   error
	)
	switch {
	case actor.Owner:
		found, err = l.cfg.Store.RevokeAny(ctx, id, at)
	case actor.Member > 0:
		found, err = l.cfg.Store.Revoke(ctx, id, actor.Member, at)
	}
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

// RevokeOnItem revokes a link only if it shows item, for an app where whoever
// manages an item, such as an album's owner, may revoke any of its links. The
// app checks that permission first. A link of another item returns
// ErrNotFound.
func (l *Links) RevokeOnItem(ctx context.Context, item Item, id int64) error {
	if id <= 0 || !ValidItem(item) {
		return ErrNotFound
	}
	links, err := l.cfg.Store.List(ctx, Filter{Item: item})
	if err != nil {
		return err
	}
	for _, link := range links {
		if link.ID == id {
			return l.Revoke(ctx, Actor{Owner: true}, id)
		}
	}
	return ErrNotFound
}

// RevokeMember revokes every working link a member made, for an app that
// stops a suspended account's links for good rather than through Available.
func (l *Links) RevokeMember(ctx context.Context, member int64) (int, error) {
	if member <= 0 {
		return 0, nil
	}
	return l.cfg.Store.RevokeMember(ctx, member, l.cfg.Now().UTC().Truncate(time.Second))
}

// ValidItem reports whether an Item is well formed.
func ValidItem(item Item) bool {
	return len(item.Kind) <= 32 && only(item.Kind, kindChars) &&
		len(item.ID) <= 128 && item.ID != "" && strings.IndexFunc(item.ID, notVisibleASCII) < 0
}

const (
	kindChars    = "abcdefghijklmnopqrstuvwxyz0123456789-"
	includeChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789.:_-"
)

// only reports whether s is not empty and every byte of it is in set.
func only(s, set string) bool { return s != "" && strings.Trim(s, set) == "" }

func notVisibleASCII(r rune) bool { return r <= ' ' || r >= 0x7f }

// validInclude reports whether include values fit: at most MaxInclude, each
// 1 to MaxIncludeValue bytes of letters, digits and ".:_-", and no repeats.
func validInclude(values []string) bool {
	if len(values) > MaxInclude {
		return false
	}
	seen := make(map[string]bool, len(values))
	for _, v := range values {
		if len(v) > MaxIncludeValue || !only(v, includeChars) || seen[v] {
			return false
		}
		seen[v] = true
	}
	return true
}
