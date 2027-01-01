// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"context"
	"errors"
	"strings"

	"github.com/airencracken/comfylib/plaintext"
)

// FieldLink is the request form's query and form field carrying the share
// link the visitor came from.
const FieldLink = "link"

const (
	// maxLink is the longest FieldLink value looked up.
	maxLink = 256
	// maxFrom is the longest Source.Text shown, in runes.
	maxFrom = 200
	linkVia = "link-"
)

// Source is where a request came from when it was not the plain form, such
// as a share link whose maker lets visitors ask to join.
type Source struct {
	// Via is stored with the request, usually LinkVia of the link's prefix.
	Via string
	// Text names the source to the person asking, such as
	// "Alice’s link to Rivers return". They hold the link already, so it may
	// say what the link itself shows and nothing more.
	Text string
}

// LinkVia is the Via token for the share link whose token has this public
// prefix. The prefix is unique and never used again, where a database may
// give a deleted link's id to another one.
func LinkVia(prefix string) string { return linkVia + prefix }

// ParseLinkVia returns the share link prefix a Via token names, or false for
// any token that does not name one.
func ParseLinkVia(via string) (string, bool) {
	prefix, ok := strings.CutPrefix(via, linkVia)
	return prefix, ok && ValidVia(via) && prefix != "" && !strings.Contains(prefix, "-")
}

// source looks up the link a visitor says they came from. An unusable link
// is no error: the visitor gets the plain form, which says nothing about why.
func (p *Pages) source(ctx context.Context, link string) (Form, string, error) {
	if p.cfg.From == nil || link == "" || len(link) > maxLink {
		return Form{}, "", nil
	}
	source, err := p.cfg.From(ctx, link)
	if errors.Is(err, ErrNotFound) {
		return Form{}, "", nil
	}
	if err != nil {
		return Form{}, "", err
	}
	return Form{Link: link, From: plaintext.Line(source.Text, maxFrom)}, source.Via, nil
}
