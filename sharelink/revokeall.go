// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"context"
	"errors"
	"html/template"
	"net/url"
	"strconv"
	"time"

	"github.com/airencracken/comfylib/navigation"
)

// FieldConfirm is the revoke-all form's confirmation checkbox. ParseRevokeAll
// accepts only the value "1".
const FieldConfirm = "confirm"

// ErrNotConfirmed reports a revoke-all form posted without its confirmation
// box ticked. Like ErrLifetime, its message is fit to show the member.
var ErrNotConfirmed = errors.New("tick the box to confirm that you want to stop all your links")

// RevokeAllMine revokes every working link the actor made and reports how
// many it revoked. Only actor.Member counts: the owner flag does not widen
// it, so an owner revokes only their own links here and uses RevokeMember or
// Revoke for another member's. It works while the owner's switch is off, so a
// member can always clean up. An actor with no member returns ErrNotFound.
//
// Links already revoked or expired are left as they are and not counted. A
// link created while it runs is either revoked and counted or made after it
// and left working; the Store's RevokeMember promises that.
func (l *Links) RevokeAllMine(ctx context.Context, actor Actor) (int, error) {
	if actor.Member <= 0 {
		return 0, ErrNotFound
	}
	return l.cfg.Store.RevokeMember(ctx, actor.Member, l.cfg.Now().UTC().Truncate(time.Second))
}

// WorkingMine reports how many working links the actor made, for RevokeAll's
// Working. It counts every one, not only those a limited List shows. An actor
// with no member returns ErrNotFound.
func (l *Links) WorkingMine(ctx context.Context, actor Actor) (int, error) {
	if actor.Member <= 0 {
		return 0, ErrNotFound
	}
	links, err := l.cfg.Store.List(ctx, Filter{Member: actor.Member, WorkingAt: l.cfg.Now()})
	if err != nil {
		return 0, err
	}
	return len(links), nil
}

// ParseRevokeAll reads the revoke-all form and returns ErrNotConfirmed
// unless its box was ticked. It reads nothing else: whose links to revoke
// comes from the signed-in member, never from the form.
func ParseRevokeAll(values url.Values) error {
	if values.Get(FieldConfirm) != "1" {
		return ErrNotConfirmed
	}
	return nil
}

// RevokedNotice is the message to show after revoking n links.
func RevokedNotice(n int) string {
	switch {
	case n <= 0:
		return "You had no working links, so nothing changed."
	case n == 1:
		return "Revoked 1 link. Anyone holding it will see that it is no longer available."
	}
	return "Revoked " + strconv.Itoa(n) + " links. Anyone holding one of them will see that it is no longer available."
}

// RevokeAll is the member's "Revoke all my links" control. It works without
// JavaScript: the form opens from a disclosure and asks for a ticked
// confirmation box before it posts, and the handler checks the box again
// with ParseRevokeAll.
type RevokeAll struct {
	// Action is the root-relative path the form posts to. Required.
	Action string
	// CSRFField and CSRF are the app's CSRF field name and token.
	CSRFField, CSRF string
	// Working is how many working links the member has, from
	// Links.WorkingMine. With none there is no form.
	Working int
	// Error is shown when the form comes back, such as ErrNotConfirmed's
	// message; it opens the disclosure again.
	Error string
	// Notice is shown after a revoke, such as RevokedNotice(n), and
	// announced to screen readers.
	Notice string
}

type revokeAllView struct {
	RevokeAll
	Summary, Confirm string
}

// HTML renders the control, or nothing when Action is not a root-relative
// path, or when the member has no working links and there is no Notice or
// Error to show.
func (r RevokeAll) HTML() template.HTML {
	u := navigation.Local(r.Action)
	if u == nil || (r.Working <= 0 && r.Notice == "" && r.Error == "") {
		return ""
	}
	r.Action = u.String()
	v := revokeAllView{RevokeAll: r}
	switch {
	case r.Working == 1:
		v.Summary, v.Confirm = "You have 1 working link.", "Yes, stop my working link now"
	case r.Working > 1:
		n := strconv.Itoa(r.Working)
		v.Summary, v.Confirm = "You have "+n+" working links.", "Yes, stop all "+n+" of my working links now"
	}
	return render("revokeall", v)
}

// MemberLinks is the body of a member's "Your share links" page: a notice
// while the owner has turned sharing off, the revoke-all control, then the
// member's own list. The app adds the page's heading and layout.
type MemberLinks struct {
	// Enabled is the owner's switch. While it is off a notice says the
	// links do not work, and that the member can still revoke them.
	Enabled bool
	// Disabled replaces the notice shown while sharing is off.
	Disabled string
	// RevokeAll is the revoke-all control; leave its Action blank to omit it.
	RevokeAll RevokeAll
	// List is the member's own links. Leave Row.Member blank.
	List List
}

type memberLinksView struct {
	Disabled  string
	RevokeAll template.HTML
	List      template.HTML
}

// HTML renders the page body.
func (p MemberLinks) HTML() template.HTML {
	v := memberLinksView{RevokeAll: p.RevokeAll.HTML(), List: p.List.HTML()}
	if !p.Enabled {
		v.Disabled = p.Disabled
		if v.Disabled == "" {
			v.Disabled = "Sharing by link is turned off on this site. Your links do not work until it is turned back on, but you can still revoke them."
		}
	}
	return render("memberlinks", v)
}
