// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/sharelink"
)

func TestCardOffersToJoinOnlyWithALocalAddress(t *testing.T) {
	with := string(sharelink.Card{Title: "t", Join: sharelink.JoinLine{Text: "Want to <b>read</b> here too?", URL: "/ask?link=abc"}}.HTML(t0Formatter))
	if !strings.Contains(with, `<p class="comfy-share-joining">Want to &lt;b&gt;read&lt;/b&gt; here too? <a href="/ask?link=abc">Ask to join</a></p>`) {
		t.Fatalf("the card lacks the line:\n%s", with)
	}
	named := string(sharelink.Card{Title: "t", Join: sharelink.JoinLine{Label: "Request an account", URL: "/ask"}}.HTML(t0Formatter))
	if !strings.Contains(named, `<p class="comfy-share-joining"><a href="/ask">Request an account</a></p>`) {
		t.Fatalf("the card lacks its own label:\n%s", named)
	}
	for _, bad := range []string{"", "https://evil.example/ask", "//evil.example/ask", "javascript:alert(1)", "/a/../b"} {
		if html := string(sharelink.Card{Title: "t", Join: sharelink.JoinLine{Text: "Want in?", URL: bad}}.HTML(t0Formatter)); strings.Contains(html, "comfy-share-joining") || strings.Contains(html, "Want in?") {
			t.Errorf("a join address of %q rendered", bad)
		}
	}
}

// Chat servers and terminals fetch previews, and the address may hold the
// link's own code.
func TestPreviewsNeverCarryTheJoinLine(t *testing.T) {
	card := sharelink.Card{Title: "Rivers", Summary: "s", Join: sharelink.JoinLine{Text: "Want in?", URL: "/ask?link=SECRET"}}
	req := httptest.NewRequest(http.MethodGet, "/share/x", nil)
	req.Header.Set("Accept", "text/plain")
	w := httptest.NewRecorder()
	if err := sharelink.WriteCard(w, req, sharelink.Page{}, card); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(w.Body.String(), "SECRET") || strings.Contains(w.Body.String(), "Want in?") {
		t.Fatalf("the text preview carries the line:\n%s", w.Body)
	}
	w = httptest.NewRecorder()
	if err := sharelink.WriteCard(w, httptest.NewRequest(http.MethodGet, "/share/x", nil), sharelink.Page{Origin: "https://reader.example"}, card); err != nil {
		t.Fatal(err)
	}
	head, body, _ := strings.Cut(w.Body.String(), "</head>")
	if strings.Contains(head, "SECRET") || strings.Contains(head, "Want in?") || !strings.Contains(body, "SECRET") {
		t.Fatalf("the preview tags must not carry the line, and the page must:\n%s", w.Body)
	}
}

func TestJoinChoiceOnTheForm(t *testing.T) {
	const ask, invite, none = `name="join" value="ask"`, `name="join" value="invite"`, `name="join" value=""`
	if html := string(sharelink.Form{Action: "/l"}.HTML()); strings.Contains(html, `name="join"`) || strings.Contains(html, `name="places"`) {
		t.Fatal("the choice shows without being offered")
	}
	render := func(c sharelink.JoinChoice) string { return string(sharelink.Form{Action: "/l", Join: c}.HTML()) }
	if html := render(sharelink.JoinChoice{Ask: true}); !strings.Contains(html, ask) || strings.Contains(html, invite) || strings.Contains(html, `name="places"`) || !strings.Contains(html, none+" checked") {
		t.Fatalf("only asking was offered, and nothing chosen:\n%s", html)
	}
	if html := render(sharelink.JoinChoice{Invite: true}); !strings.Contains(html, invite) || strings.Contains(html, ask) || !strings.Contains(html, `max="25" value="1"`) || !strings.Contains(html, none+" checked") {
		t.Fatalf("only joining was offered, and nothing chosen:\n%s", html)
	}
	both := sharelink.JoinChoice{Ask: true, Invite: true}
	for chosen, want := range map[string]string{"ask": ask, "invite:7": invite, "": none, "invite:99": none} {
		both.Chosen = chosen
		if html := render(both); !strings.Contains(html, want+" checked") || strings.Count(html, " checked") != 1 {
			t.Errorf("after an error with %q:\n%s", chosen, html)
		}
	}
	both.Chosen = "invite:7"
	if html := render(both); !strings.Contains(html, `value="7"></label>`) {
		t.Error("the number of places is lost after an error")
	}
	// A choice that is no longer offered falls back to none.
	if html := render(sharelink.JoinChoice{Ask: true, Chosen: "invite:7"}); !strings.Contains(html, none+" checked") {
		t.Error("a choice that is not offered must leave none chosen")
	}
}

func TestParseJoin(t *testing.T) {
	for _, tc := range []struct {
		join, places, want string
		bad                bool
	}{
		{"", "", "", false}, {"", "5", "", false}, {"ask", "", "ask", false}, {"ask", "900", "ask", false},
		{"invite", "", "invite:1", false}, {"invite", " 3 ", "invite:3", false}, {"invite", "25", "invite:25", false},
		{"invite", "0", "", true}, {"invite", "26", "", true}, {"invite", "-1", "", true}, {"invite", "+1", "", true}, {"invite", "01", "", true},
		{"invite", "1.5", "", true}, {"invite", "\u0663", "", true}, {"invite", "99999999999999999999", "", true}, {"everyone", "", "", true}, {"invite:5", "", "", true},
	} {
		got, err := sharelink.ParseJoin(url.Values{"join": {tc.join}, "places": {tc.places}})
		if got != tc.want || errors.Is(err, sharelink.ErrJoin) != tc.bad {
			t.Errorf("ParseJoin(%q, %q) = %q, %v", tc.join, tc.places, got, err)
		}
	}
	for _, v := range []url.Values{{"join": {"", "invite"}}, {"join": {"invite"}, "places": {"1", "25"}}} {
		if _, err := sharelink.ParseJoin(v); !errors.Is(err, sharelink.ErrJoin) {
			t.Errorf("ParseJoin(%v) = %v", v, err)
		}
	}
}

// The choice has its own field, so a hand-made include value cannot slip a
// wider one past an app that checks only its own values.
func TestParseFormKeepsTheChoiceToItsField(t *testing.T) {
	in, err := sharelink.ParseForm(url.Values{"lifetime": {"7"}, "include": {"h:1"}, "join": {"invite"}, "places": {"4"}})
	if err != nil || strings.Join(in.Include, " ") != "h:1 invite:4" {
		t.Fatalf("ParseForm = %+v, %v", in, err)
	}
	for _, smuggled := range []string{"ask", "invite", "invite:4", "invite:999"} {
		if _, err := sharelink.ParseForm(url.Values{"lifetime": {"7"}, "include": {smuggled}}); !errors.Is(err, sharelink.ErrInclude) {
			t.Errorf("include=%s: %v", smuggled, err)
		}
	}
	if _, err := sharelink.ParseForm(url.Values{"lifetime": {"7"}, "join": {"invite"}, "places": {"0"}}); !errors.Is(err, sharelink.ErrJoin) {
		t.Errorf("no places: %v", err)
	}
}

func TestPlacesProperty(t *testing.T) {
	for n := 1; n <= sharelink.MaxPlaces; n++ {
		l := sharelink.Link{Include: []string{"h:1", sharelink.IncludeInvite(n)}}
		if l.Places() != n || l.Asks() || !sharelink.IsJoinInclude(l.Include[1]) {
			t.Errorf("%v: Places = %d, Asks = %v", l.Include, l.Places(), l.Asks())
		}
	}
	for _, v := range []string{"invite", "invite:", "invite:0", "invite:26", "invite:-3", "invite:03", "h:5", "ask", "xinvite:5"} {
		if n := (sharelink.Link{Include: []string{v}}).Places(); n != 0 {
			t.Errorf("%q gives %d places", v, n)
		}
	}
	for _, include := range [][]string{nil, {"h:1"}, {"asks"}, {"h:ask"}, {"invite:3"}} {
		if (sharelink.Link{Include: include}).Asks() {
			t.Errorf("a link with %v lets visitors ask", include)
		}
	}
}

func TestListSaysWhatLinksLetVisitorsDo(t *testing.T) {
	for include, want := range map[string]string{"ask": " · visitors can ask to join · ", "invite:1": " · lets 1 person join · ", "invite:5": " · lets 5 people join · "} {
		html := string(sharelink.List{Rows: []sharelink.Row{{Title: "t", Link: sharelink.Link{Include: []string{include}, Expires: t0}}}}.HTML())
		if !strings.Contains(html, want) {
			t.Errorf("%s: the list lacks %q:\n%s", include, want, html)
		}
	}
	if html := string(sharelink.List{Rows: []sharelink.Row{{Title: "t", Link: sharelink.Link{Include: []string{"h:1"}, Expires: t0}}}}.HTML()); strings.Contains(html, "join") {
		t.Error("an ordinary link is marked")
	}
}

// The date belongs to the words before it, whatever else the row says.
func TestListRowKeepsItsDateBesideItsStatus(t *testing.T) {
	link := sharelink.Link{Include: []string{sharelink.IncludeInvite(3)}, Expires: t0.AddDate(1, 0, 0)}
	list := string(sharelink.List{Rows: []sharelink.Row{{Link: link, Member: "Bob"}}, Now: t0}.HTML())
	if !strings.Contains(list, `Works until</span> <time`) || !strings.Contains(list, `</time> · made by <bdi>Bob</bdi> · lets 3 people join · <code>`) {
		t.Fatal(list)
	}
}

// Both switches can share a page, so they need their own words and ids.
func TestJoiningSwitch(t *testing.T) {
	plain := string(sharelink.Switch{Action: "/admin/sharing", Enabled: true}.HTML())
	joining := string(sharelink.Switch{Action: "/admin/joining", Joining: true}.HTML())
	if !strings.Contains(joining, "admit people without approval") || strings.Contains(joining, "checked") || strings.Contains(joining, `"comfy-share-switch-help"`) ||
		strings.Count(joining, `"comfy-share-joining-switch-help"`) != 2 || !strings.Contains(joining, ">Save joining choice<") || !strings.Contains(plain, ">Save<") || strings.Contains(plain, "joining") || strings.Count(plain, `"comfy-share-switch-help"`) != 2 {
		t.Fatal(plain, joining)
	}
}
