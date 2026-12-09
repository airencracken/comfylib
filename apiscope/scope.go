// SPDX-License-Identifier: AGPL-3.0-or-later

// Package apiscope gives every Comfyware app the same model for what an API
// key may do.
//
// An app declares its scopes once with [Declare]. A key holds a [Grant], a
// subset of those scopes, stored in the canonical form [Grant.String]
// returns: declared names, sorted and separated by single spaces. [Set.Parse]
// reads that form back and refuses any name the app did not declare, so a
// typo in a migration or a row written by a newer release fails closed.
//
// Each API route names the one scope it needs through a [Router]. A route
// registered without a scope cannot exist on the router, and requests for
// patterns the router does not know never reach a handler, so a new route
// cannot silently accept every key. Refusals follow RFC 6750: 401 with a
// Bearer challenge when no valid key was presented, and 403 with
// error="insufficient_scope" when a valid key lacks the route's scope.
//
// [Bearer] reads the token itself and covers the header shapes the apps
// already accept, without changing any token format.
package apiscope

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	// MaxScopes bounds how many scopes one app may declare.
	MaxScopes = 64
	// MaxNameLen bounds the length of one scope name.
	MaxNameLen = 32
	// maxParseLen bounds the stored form Parse will look at: every declared
	// name and a separator, with room to spare for duplicates.
	maxParseLen = MaxScopes * (MaxNameLen + 1) * 2
)

var (
	// ErrUnknownScope reports a name the app did not declare.
	ErrUnknownScope = errors.New("unknown scope")
	// ErrNoScopes reports an empty scope list where at least one is needed.
	ErrNoScopes = errors.New("no scopes")
	// ErrMalformed reports a scope list that is not in a readable form.
	ErrMalformed = errors.New("malformed scope list")
)

// Scope is one thing a key may be allowed to do, with the wording a keys page
// shows for it.
type Scope struct {
	// Name is the stored identifier: lowercase letters, digits, hyphens and
	// underscores, starting with a letter, at most MaxNameLen bytes.
	Name string
	// Label is a short human name, such as "Read".
	Label string
	// Description says in plain language what holding the scope allows.
	Description string
}

// Set is an app's declared scopes. It is safe for concurrent use once built.
type Set struct {
	scopes []Scope
	index  map[string]int
}

// Declare builds an app's scope set. Names must be valid and unique, and each
// scope needs a label and description so every keys page can explain it. The
// declaration order is the order [Set.Scopes] reports for display.
func Declare(scopes ...Scope) (*Set, error) {
	if len(scopes) == 0 {
		return nil, ErrNoScopes
	}
	if len(scopes) > MaxScopes {
		return nil, fmt.Errorf("apiscope: %d scopes declared, at most %d allowed", len(scopes), MaxScopes)
	}
	set := &Set{scopes: make([]Scope, len(scopes)), index: make(map[string]int, len(scopes))}
	for i, scope := range scopes {
		if !ValidName(scope.Name) {
			return nil, fmt.Errorf("apiscope: invalid scope name %q", scope.Name)
		}
		if _, dup := set.index[scope.Name]; dup {
			return nil, fmt.Errorf("apiscope: scope %q declared twice", scope.Name)
		}
		if strings.TrimSpace(scope.Label) == "" || strings.TrimSpace(scope.Description) == "" {
			return nil, fmt.Errorf("apiscope: scope %q needs a label and a description", scope.Name)
		}
		set.scopes[i] = scope
		set.index[scope.Name] = i
	}
	return set, nil
}

// MustDeclare is Declare for package-level variables; it panics on an invalid
// declaration, which is a programming error.
func MustDeclare(scopes ...Scope) *Set {
	set, err := Declare(scopes...)
	if err != nil {
		panic(err)
	}
	return set
}

// ValidName reports whether name may be used as a scope name.
func ValidName(name string) bool {
	if name == "" || len(name) > MaxNameLen || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

// Scopes returns the declared scopes in declaration order.
func (s *Set) Scopes() []Scope {
	return append([]Scope(nil), s.scopes...)
}

// Lookup returns the declared scope called name.
func (s *Set) Lookup(name string) (Scope, bool) {
	i, ok := s.index[name]
	if !ok {
		return Scope{}, false
	}
	return s.scopes[i], true
}

// All returns a grant holding every declared scope. Apps use it to migrate
// keys issued before scopes existed, so nothing that worked stops working.
func (s *Set) All() Grant {
	var bits uint64
	for i := range s.scopes {
		bits |= 1 << uint(i)
	}
	return Grant{set: s, bits: bits}
}

// None returns a grant from this set holding no scopes. It is a valid key
// that may do nothing, unlike the zero Grant, which means no key at all.
func (s *Set) None() Grant { return Grant{set: s} }

// Grant returns a grant holding exactly the named scopes. Duplicates are
// ignored; an undeclared name is an error, and so is an empty list.
func (s *Set) Grant(names ...string) (Grant, error) {
	if len(names) == 0 {
		return Grant{}, ErrNoScopes
	}
	g := Grant{set: s}
	for _, name := range names {
		i, ok := s.index[name]
		if !ok {
			return Grant{}, fmt.Errorf("%w: %q", ErrUnknownScope, name)
		}
		g.bits |= 1 << uint(i)
	}
	return g, nil
}

// MustGrant is Grant for tests and fixed declarations; it panics on error.
func (s *Set) MustGrant(names ...string) Grant {
	g, err := s.Grant(names...)
	if err != nil {
		panic(err)
	}
	return g
}

// Parse reads a stored scope list. Names are separated by single spaces and
// compared exactly, so "Read" is not "read". Duplicates collapse; unknown
// names, empty elements, stray whitespace and an empty list are refused.
func (s *Set) Parse(raw string) (Grant, error) {
	if raw == "" {
		return Grant{}, ErrNoScopes
	}
	if len(raw) > maxParseLen {
		return Grant{}, fmt.Errorf("%w: too long", ErrMalformed)
	}
	names := strings.Split(raw, " ")
	for _, name := range names {
		if name == "" {
			return Grant{}, fmt.Errorf("%w: separate names with single spaces", ErrMalformed)
		}
	}
	return s.Grant(names...)
}

// Grant is the set of scopes one key holds. The zero Grant belongs to no set
// and stands for "no key was presented"; it holds nothing.
type Grant struct {
	set  *Set
	bits uint64
}

// Valid reports whether the grant came from a declared set, which is what
// tells a key holding no scopes apart from no key at all.
func (g Grant) Valid() bool { return g.set != nil }

// Empty reports whether the grant holds no scopes.
func (g Grant) Empty() bool { return g.bits == 0 }

// Has reports whether the grant holds the named scope.
func (g Grant) Has(name string) bool {
	if g.set == nil {
		return false
	}
	i, ok := g.set.index[name]
	return ok && g.bits&(1<<uint(i)) != 0
}

// Covers reports whether g holds every scope other holds. Grants from
// different sets never cover each other, except that anything covers an
// empty grant.
func (g Grant) Covers(other Grant) bool {
	if other.bits == 0 {
		return true
	}
	return g.set == other.set && g.bits&other.bits == other.bits
}

// Equal reports whether both grants come from the same set and hold the same
// scopes.
func (g Grant) Equal(other Grant) bool { return g.set == other.set && g.bits == other.bits }

// Without returns g minus the named scopes. Undeclared names are ignored.
func (g Grant) Without(names ...string) Grant {
	if g.set == nil {
		return g
	}
	for _, name := range names {
		if i, ok := g.set.index[name]; ok {
			g.bits &^= 1 << uint(i)
		}
	}
	return g
}

// Names returns the held scope names in canonical, sorted order. It is never
// nil, so it encodes as an empty JSON array rather than null.
func (g Grant) Names() []string {
	names := []string{}
	if g.set == nil {
		return names
	}
	for i, scope := range g.set.scopes {
		if g.bits&(1<<uint(i)) != 0 {
			names = append(names, scope.Name)
		}
	}
	sort.Strings(names)
	return names
}

// Scopes returns the held scopes in declaration order, for display.
func (g Grant) Scopes() []Scope {
	out := []Scope{}
	if g.set == nil {
		return out
	}
	for i, scope := range g.set.scopes {
		if g.bits&(1<<uint(i)) != 0 {
			out = append(out, scope)
		}
	}
	return out
}

// String returns the canonical stored form: held names sorted and joined by
// single spaces. Parse of the result yields an equal grant.
func (g Grant) String() string { return strings.Join(g.Names(), " ") }

// Labels returns the held scopes' labels in declaration order, joined for a
// keys page, such as "Read, Upload".
func (g Grant) Labels() string {
	scopes := g.Scopes()
	labels := make([]string, len(scopes))
	for i, scope := range scopes {
		labels[i] = scope.Label
	}
	return strings.Join(labels, ", ")
}
