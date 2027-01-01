// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/sharelink"
)

const goodLink = "tdl_working"

// linkSite is a site where goodLink works until working is cleared.
func linkSite(t *testing.T) (s *site, working *bool, asked *[]string) {
	t.Helper()
	working, asked = new(bool), new([]string)
	*working = true
	s = newSite(t, func(c *join.PagesConfig) {
		c.From = func(_ context.Context, link string) (join.Source, error) {
			*asked = append(*asked, link)
			switch {
			case link == "broken":
				return join.Source{}, errors.New("the disk is gone")
			case link == goodLink && *working:
				return join.Source{Via: join.LinkVia("abc123"), Text: "Alice’s link to <Rivers>\u202e"}, nil
			}
			return join.Source{}, join.ErrNotFound
		}
	})
	return s, working, asked
}

func askForm(t *testing.T, page answer, username, link string) url.Values {
	t.Helper()
	return url.Values{join.CSRFField: {token(t, page.body)}, "username": {username}, "password": {goodPassword},
		"confirm": {goodPassword}, "message": {"hello"}, "link": {link}}
}

func onlyRequest(t *testing.T, s *site) join.Request {
	t.Helper()
	list, err := s.requests.List(t.Context())
	if err != nil || len(list) != 1 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	return list[0]
}

func TestARequestRemembersItsShareLink(t *testing.T) {
	s, _, _ := linkSite(t)
	page := s.do(t, http.MethodGet, "/join?link="+goodLink, nil)
	for _, want := range []string{`name="link" value="tdl_working"`, "Alice’s link to &lt;Rivers&gt;", "The owners will see that"} {
		if !strings.Contains(page.body, want) {
			t.Errorf("the form lacks %q:\n%s", want, page.body)
		}
	}
	if strings.Contains(page.body, "\u202e") {
		t.Error("the form kept a bidirectional override")
	}
	bad := askForm(t, page, "alice", goodLink)
	if a := s.do(t, http.MethodPost, "/join", bad); a.status != http.StatusConflict || !strings.Contains(a.body, `name="link" value="tdl_working"`) || !strings.Contains(a.body, ">hello</textarea>") {
		t.Fatalf("a form with a problem = %d and must keep its link and message:\n%s", a.status, a.body)
	}
	if a := s.do(t, http.MethodPost, "/join", askForm(t, page, "joiner", goodLink)); a.status != http.StatusSeeOther {
		t.Fatalf("POST = %d:\n%s", a.status, a.body)
	}
	if r := onlyRequest(t, s); r.Via != "link-abc123" {
		t.Fatalf("Via = %q", r.Via)
	}
}

// A link that stopped working, or never did, leaves an ordinary request:
// the person may still ask, and the page does not say what became of it.
func TestAnUnusableLinkIsAnOrdinaryRequest(t *testing.T) {
	s, working, asked := linkSite(t)
	page := s.do(t, http.MethodGet, "/join?link="+goodLink, nil)
	*working = false
	if a := s.do(t, http.MethodPost, "/join", askForm(t, page, "joiner", goodLink)); a.status != http.StatusSeeOther {
		t.Fatalf("POST = %d", a.status)
	}
	if r := onlyRequest(t, s); r.Via != "form" {
		t.Fatalf("Via = %q, want form", r.Via)
	}
	for _, link := range []string{"", "nope", "%3Cscript%3E", "link-abc123", "%00"} {
		if a := s.do(t, http.MethodGet, "/join?link="+link, nil); a.status != http.StatusOK || strings.Contains(a.body, `name="link"`) || strings.Contains(a.body, "You came from") {
			t.Errorf("GET with link %q = %d:\n%s", link, a.status, a.body)
		}
	}
	*asked = nil
	s.do(t, http.MethodGet, "/join?link="+strings.Repeat("x", 257), nil)
	if len(*asked) != 0 {
		t.Error("an oversized link was looked up")
	}
}

// Via is never the visitor's to choose.
func TestVisitorsCannotNameTheirOwnSource(t *testing.T) {
	s := newSite(t)
	page := s.do(t, http.MethodGet, "/join?link="+goodLink, nil)
	form := askForm(t, page, "joiner", "link-abc123")
	form.Set("via", "link-abc123")
	if a := s.do(t, http.MethodPost, "/join", form); a.status != http.StatusSeeOther {
		t.Fatalf("POST = %d", a.status)
	}
	if r := onlyRequest(t, s); r.Via != "form" {
		t.Fatalf("Via = %q, want form", r.Via)
	}
}

func TestALinkLookupFailureIsAServerError(t *testing.T) {
	s, _, _ := linkSite(t)
	page := s.do(t, http.MethodGet, "/join", nil)
	if a := s.do(t, http.MethodGet, "/join?link=broken", nil); a.status != http.StatusInternalServerError || strings.Contains(a.body, "disk") {
		t.Errorf("GET = %d:\n%s", a.status, a.body)
	}
	if a := s.do(t, http.MethodPost, "/join", askForm(t, page, "joiner", "broken")); a.status != http.StatusInternalServerError {
		t.Errorf("POST = %d", a.status)
	}
	if n, err := s.requests.Count(t.Context()); err != nil || n != 0 {
		t.Errorf("a failed lookup left %d requests, %v", n, err)
	}
}

func TestLinkViaProperty(t *testing.T) {
	scheme := sharelink.MustScheme("tdl")
	for range 500 {
		prefix := scheme.New().Prefix
		via := join.LinkVia(prefix)
		if got, ok := join.ParseLinkVia(via); !ok || got != prefix || !join.ValidVia(via) {
			t.Fatalf("ParseLinkVia(%q) = %q, %v", via, got, ok)
		}
	}
	for _, via := range []string{"", "form", "link-", "link-a b", "link--7", "link-a-b", "LINK-7", "link-\u0661", "link-" + strings.Repeat("a", 28), "xlink-7", "link-'"} {
		if prefix, ok := join.ParseLinkVia(via); ok {
			t.Errorf("ParseLinkVia(%q) = %q", via, prefix)
		}
	}
}

func TestQueueNamesShareLinks(t *testing.T) {
	long := "Alice’s link to " + strings.Repeat("a", 60)
	html := string(join.Queue{Action: "/q", Now: t0.Add(time.Minute), Labels: map[string]string{"link-abc123": long}, Requests: []join.Request{
		{ID: 1, Username: "one", Via: "link-abc123", Requested: t0, State: join.Pending},
		{ID: 2, Username: "two", Via: "link-def456", Requested: t0, State: join.Pending},
	}}.HTML())
	if !strings.Contains(html, long) || !strings.Contains(html, ">Share link ·") || strings.Contains(html, "link-def456") {
		t.Fatalf("the queue must name links:\n%s", html)
	}
}

func TestOwnerMailNamesTheLink(t *testing.T) {
	m := join.Mail{To: "o@example.org", Site: "S", Queue: "https://h.example/q", Request: join.Request{Username: "bea", Requested: t0},
		From: "Alice’s link to Rivers\r\nBcc: x@example.org"}
	msg, err := join.OwnerMail(m)
	if err != nil || !strings.Contains(msg.Body, "They came from Alice’s link to Rivers Bcc: x@example.org.\n\n") {
		t.Fatalf("OwnerMail = %q, %v", msg.Body, err)
	}
	m.From = ""
	if msg, err = join.OwnerMail(m); err != nil || strings.Contains(msg.Body, "came from") {
		t.Fatalf("without a source: %q, %v", msg.Body, err)
	}
}
