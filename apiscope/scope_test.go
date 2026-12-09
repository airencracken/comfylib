// SPDX-License-Identifier: AGPL-3.0-or-later

package apiscope_test

import (
	"errors"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"testing/quick"

	"github.com/airencracken/comfylib/apiscope"
)

var photos = apiscope.MustDeclare(
	apiscope.Scope{Name: "read", Label: "Read", Description: "See your photos and albums."},
	apiscope.Scope{Name: "upload", Label: "Upload", Description: "Add new photos."},
	apiscope.Scope{Name: "write", Label: "Change", Description: "Edit, tag and delete photos and albums."},
)

func TestDeclareRefusesInvalidSets(t *testing.T) {
	ok := apiscope.Scope{Name: "read", Label: "Read", Description: "See things."}
	many := make([]apiscope.Scope, apiscope.MaxScopes+1)
	for i := range many {
		many[i] = apiscope.Scope{Name: "s" + strings.Repeat("a", i%20) + string(rune('a'+i%26)) + string(rune('a'+i/26)), Label: "L", Description: "D"}
	}
	cases := map[string][]apiscope.Scope{
		"empty":           nil,
		"duplicate":       {ok, ok},
		"uppercase":       {{Name: "Read", Label: "Read", Description: "D"}},
		"leading digit":   {{Name: "1read", Label: "L", Description: "D"}},
		"space":           {{Name: "read write", Label: "L", Description: "D"}},
		"colon":           {{Name: "files:read", Label: "L", Description: "D"}},
		"no label":        {{Name: "read", Description: "D"}},
		"blank label":     {{Name: "read", Label: "  ", Description: "D"}},
		"no description":  {{Name: "read", Label: "Read"}},
		"too long":        {{Name: strings.Repeat("a", apiscope.MaxNameLen+1), Label: "L", Description: "D"}},
		"non-ascii":       {{Name: "rеad", Label: "L", Description: "D"}},
		"too many scopes": many,
	}
	for name, scopes := range cases {
		if _, err := apiscope.Declare(scopes...); err == nil {
			t.Errorf("%s: Declare accepted an invalid set", name)
		}
	}
	if _, err := apiscope.Declare(apiscope.Scope{Name: strings.Repeat("a", apiscope.MaxNameLen), Label: "L", Description: "D"}); err != nil {
		t.Errorf("a name of exactly MaxNameLen was refused: %v", err)
	}
}

func TestMustDeclarePanicsOnInvalidSet(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("MustDeclare accepted an empty set")
		}
	}()
	apiscope.MustDeclare()
}

func TestValidName(t *testing.T) {
	for _, name := range []string{"read", "a", "upload-files", "admin_2", strings.Repeat("z", 32)} {
		if !apiscope.ValidName(name) {
			t.Errorf("%q should be valid", name)
		}
	}
	for _, name := range []string{"", "Read", "-read", "_read", "9", "re ad", "read\x00", "réad", strings.Repeat("z", 33), "read.all"} {
		if apiscope.ValidName(name) {
			t.Errorf("%q should be invalid", name)
		}
	}
}

func TestParseCanonicalForm(t *testing.T) {
	for raw, want := range map[string]string{
		"read":                   "read",
		"write read":             "read write",
		"upload write read":      "read upload write",
		"read read read":         "read",
		"write upload write":     "upload write",
		"read upload write":      "read upload write",
		"write read upload read": "read upload write",
	} {
		g, err := photos.Parse(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if g.String() != want {
			t.Errorf("%q: canonical form %q, want %q", raw, g.String(), want)
		}
	}
}

func TestCanonicalFormIgnoresDeclarationOrder(t *testing.T) {
	backwards := apiscope.MustDeclare(
		apiscope.Scope{Name: "write", Label: "Change", Description: "D"},
		apiscope.Scope{Name: "read", Label: "Read", Description: "D"},
	)
	g := backwards.MustGrant("read", "write")
	if g.String() != "read write" || g.Labels() != "Change, Read" {
		t.Fatalf("String %q, Labels %q", g.String(), g.Labels())
	}
}

func TestParseRefusesAdversarialInput(t *testing.T) {
	cases := map[string]error{
		"":                                  apiscope.ErrNoScopes,
		"admin":                             apiscope.ErrUnknownScope,
		"Read":                              apiscope.ErrUnknownScope,
		"READ":                              apiscope.ErrUnknownScope,
		"read Write":                        apiscope.ErrUnknownScope,
		"rеad":                              apiscope.ErrUnknownScope, // Cyrillic e
		"read\u200b":                        apiscope.ErrUnknownScope,
		"read\x00":                          apiscope.ErrUnknownScope,
		"read,write":                        apiscope.ErrUnknownScope,
		"read\twrite":                       apiscope.ErrUnknownScope,
		"read\nwrite":                       apiscope.ErrUnknownScope,
		"*":                                 apiscope.ErrUnknownScope,
		"read  write":                       apiscope.ErrMalformed,
		" read":                             apiscope.ErrMalformed,
		"read ":                             apiscope.ErrMalformed,
		" ":                                 apiscope.ErrMalformed,
		strings.Repeat("read ", 2000) + "x": apiscope.ErrMalformed,
	}
	for raw, want := range cases {
		g, err := photos.Parse(raw)
		if !errors.Is(err, want) {
			t.Errorf("%q: got %v, want %v", raw, err, want)
		}
		if g.Valid() || !g.Empty() {
			t.Errorf("%q: a refused list still produced a grant", raw)
		}
	}
}

func TestGrantRefusesUnknownAndEmpty(t *testing.T) {
	if _, err := photos.Grant(); !errors.Is(err, apiscope.ErrNoScopes) {
		t.Errorf("empty grant: %v", err)
	}
	if _, err := photos.Grant("read", "delete"); !errors.Is(err, apiscope.ErrUnknownScope) {
		t.Errorf("unknown name: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("MustGrant accepted an unknown name")
		}
	}()
	photos.MustGrant("admin")
}

func TestZeroGrantHoldsNothing(t *testing.T) {
	var g apiscope.Grant
	if g.Valid() || !g.Empty() || g.Has("read") || g.String() != "" || g.Labels() != "" {
		t.Fatal("the zero grant must hold nothing")
	}
	if names := g.Names(); names == nil || len(names) != 0 {
		t.Fatalf("Names of the zero grant = %#v, want an empty non-nil slice", names)
	}
	if g.Without("read").Valid() {
		t.Fatal("Without turned the zero grant into a key")
	}
	if none := photos.None(); !none.Valid() || !none.Empty() || none.Has("read") {
		t.Fatal("None must be a valid key with no scopes")
	}
}

func TestGrantDisplay(t *testing.T) {
	g := photos.MustGrant("write", "read")
	if g.Labels() != "Read, Change" {
		t.Errorf("Labels = %q", g.Labels())
	}
	scopes := g.Scopes()
	if len(scopes) != 2 || scopes[0].Name != "read" || scopes[1].Name != "write" {
		t.Errorf("Scopes = %#v", scopes)
	}
	if got := photos.Scopes(); len(got) != 3 || got[1].Label != "Upload" || got[1].Description == "" {
		t.Errorf("Set.Scopes = %#v", got)
	}
	all := photos.Scopes()
	all[0].Name = "mutated"
	if photos.Scopes()[0].Name != "read" {
		t.Error("Scopes returned the set's own slice")
	}
	if _, ok := photos.Lookup("Read"); ok {
		t.Error("Lookup folded case")
	}
}

func TestGrantsFromDifferentSetsNeverMatch(t *testing.T) {
	other := apiscope.MustDeclare(apiscope.Scope{Name: "read", Label: "Read", Description: "D"})
	a, b := photos.MustGrant("read"), other.MustGrant("read")
	if a.Equal(b) || a.Covers(b) || b.Covers(a) {
		t.Fatal("grants from different apps compared equal")
	}
}

// randomGrant draws a grant from photos.
func randomGrant(r *rand.Rand) apiscope.Grant {
	names := []string{}
	for _, scope := range photos.Scopes() {
		if r.Intn(2) == 0 {
			names = append(names, scope.Name)
		}
	}
	if len(names) == 0 {
		return photos.None()
	}
	return photos.MustGrant(names...)
}

type grantPair struct{ A, B apiscope.Grant }

func (grantPair) Generate(r *rand.Rand, _ int) reflect.Value {
	return reflect.ValueOf(grantPair{randomGrant(r), randomGrant(r)})
}

func TestPropertyRoundTripAndIdempotence(t *testing.T) {
	check := func(p grantPair) bool {
		g := p.A
		if g.Empty() {
			_, err := photos.Parse(g.String())
			return errors.Is(err, apiscope.ErrNoScopes)
		}
		parsed, err := photos.Parse(g.String())
		if err != nil || !parsed.Equal(g) {
			return false
		}
		again, err := photos.Parse(parsed.String())
		return err == nil && again.String() == parsed.String()
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPropertyParseIgnoresOrderAndRepeats(t *testing.T) {
	check := func(seed int64) bool {
		r := rand.New(rand.NewSource(seed))
		g := randomGrant(r)
		if g.Empty() {
			return true
		}
		names := g.Names()
		var shuffled []string
		for i := 0; i < 1+r.Intn(3); i++ {
			shuffled = append(shuffled, names...)
		}
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		parsed, err := photos.Parse(strings.Join(shuffled, " "))
		return err == nil && parsed.Equal(g)
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPropertySubsets(t *testing.T) {
	check := func(p grantPair) bool {
		a, b := p.A, p.B
		all := photos.All()
		ok := all.Covers(a) && a.Covers(photos.None()) && a.Covers(a)
		// Covers agrees with Has for every declared scope.
		covers := true
		for _, name := range b.Names() {
			covers = covers && a.Has(name)
		}
		ok = ok && covers == a.Covers(b)
		// Removing a scope never adds one, and the result no longer has it.
		for _, name := range a.Names() {
			less := a.Without(name)
			ok = ok && a.Covers(less) && !less.Has(name) && !less.Covers(a)
		}
		// Mutual cover is equality.
		return ok && (a.Covers(b) && b.Covers(a)) == a.Equal(b)
	}
	if err := quick.Check(check, nil); err != nil {
		t.Fatal(err)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{"read", "write read", "read  write", "Read", "", "read\x00", "upload upload"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		g, err := photos.Parse(raw)
		if err != nil {
			if g.Valid() {
				t.Fatal("refused input produced a grant")
			}
			return
		}
		again, err := photos.Parse(g.String())
		if err != nil || !again.Equal(g) || g.Empty() {
			t.Fatalf("%q: canonical form %q does not round trip", raw, g.String())
		}
		for _, name := range strings.Split(raw, " ") {
			if !g.Has(name) {
				t.Fatalf("%q: parsed grant lost %q", raw, name)
			}
		}
	})
}
