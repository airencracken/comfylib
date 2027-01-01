// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"errors"
	"html/template"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// What a link can let its visitors do beyond seeing the item. The member who
// makes the link chooses one, or neither, which is the default.
const (
	// IncludeAsk is the include value that lets visitors ask to join. An
	// owner still answers each request.
	IncludeAsk = "ask"
	// includeInvite starts the include value that lets visitors join
	// straight away; the number of places follows. See IncludeInvite.
	includeInvite = "invite:"
	// MaxPlaces is the most people one link can let in.
	MaxPlaces = 25
)

// Names of the JoinChoice fields.
const (
	FieldJoin   = "join"
	FieldPlaces = "places"
	joinInvite  = "invite"
)

// ErrJoin reports a join choice ParseJoin could not read.
var ErrJoin = errors.New("choose whether people who open the link can join, and for how many: 1 to 25")

// IncludeInvite is the include value that lets the first places visitors
// join without approval. places must be 1 to MaxPlaces.
func IncludeInvite(places int) string { return includeInvite + strconv.Itoa(places) }

// parsePlaces reads 1 to MaxPlaces, written plainly.
func parsePlaces(raw string) (int, bool) {
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 1 && n <= MaxPlaces && strconv.Itoa(n) == raw
}

// Asks reports whether the maker of the link lets its visitors ask to join.
func (l Link) Asks() bool { return slices.Contains(l.Include, IncludeAsk) }

// Places is how many people the maker of the link lets join through it
// without approval, or 0. How many places are left is the app's to count.
func (l Link) Places() int {
	for _, v := range l.Include {
		if raw, ok := strings.CutPrefix(v, includeInvite); ok {
			if n, ok := parsePlaces(raw); ok {
				return n
			}
		}
	}
	return 0
}

// JoinLabel says in a list what the link lets visitors do, or nothing for a
// link that only shows its item.
func (l Link) JoinLabel() string {
	switch n := l.Places(); {
	case n == 1:
		return "lets 1 person join"
	case n > 1:
		return "lets " + strconv.Itoa(n) + " people join"
	case l.Asks():
		return "visitors can ask to join"
	}
	return ""
}

// IsJoinInclude reports whether an include value is a join choice rather
// than one of the app's own.
func IsJoinInclude(value string) bool {
	return value == IncludeAsk || value == joinInvite || strings.HasPrefix(value, includeInvite)
}

// JoinChoice is the part of a create form that asks whether people who open
// the link can join. Form shows it; an app with its own form puts HTML in it.
type JoinChoice struct {
	// Ask offers letting visitors ask to join. Set it only while the app
	// takes requests.
	Ask bool
	// Invite offers letting visitors join without approval. Set it only for
	// a member who may invite people.
	Invite bool
	// Chosen is the include value to show as chosen after an error.
	Chosen string
}

// ParseJoin reads the choice as an include value: blank, IncludeAsk or one
// from IncludeInvite. It returns ErrJoin for anything else. The app still
// checks that the member may offer it.
func ParseJoin(values url.Values) (string, error) {
	if len(values[FieldJoin]) > 1 || len(values[FieldPlaces]) > 1 {
		return "", ErrJoin
	}
	switch values.Get(FieldJoin) {
	case "":
		return "", nil
	case IncludeAsk:
		return IncludeAsk, nil
	case joinInvite:
		raw := strings.TrimSpace(values.Get(FieldPlaces))
		if raw == "" {
			raw = "1"
		}
		if n, ok := parsePlaces(raw); ok {
			return IncludeInvite(n), nil
		}
	}
	return "", ErrJoin
}

type joinView struct {
	JoinChoice
	Asks        bool
	Places, Max int
	Show        int
}

// HTML renders the choice, or nothing when neither is offered.
func (c JoinChoice) HTML() template.HTML {
	if !c.Ask && !c.Invite {
		return ""
	}
	link := Link{Include: []string{c.Chosen}}
	v := joinView{JoinChoice: c, Asks: c.Ask && link.Asks(), Max: MaxPlaces, Show: max(1, link.Places())}
	if c.Invite {
		v.Places = link.Places()
	}
	return render("join", v)
}
