// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"errors"
	"io/fs"
	"math/rand"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/ui"
)

const nonce = "0123456789abcdef0123456789abcdef"

func TestParseDecision(t *testing.T) {
	good := join.Decision{Key: join.Key{ID: 12, Nonce: nonce}, Action: join.Approve}
	got, err := join.ParseDecision(url.Values{"request": {"12." + nonce}, "decision": {"approve"}})
	if err != nil || got != good {
		t.Fatalf("ParseDecision = %+v, %v", got, err)
	}
	if got, err := join.ParseDecision(url.Values{"request": {join.RequestField(good.Key)}, "decision": {"decline"}}); err != nil ||
		got.Key != good.Key || got.Action != join.Decline {
		t.Fatalf("RequestField does not round trip: %+v, %v", got, err)
	}
	for name, values := range map[string]url.Values{
		"empty":            {},
		"no decision":      {"request": {"12." + nonce}},
		"no request":       {"decision": {"approve"}},
		"two requests":     {"request": {"12." + nonce, "13." + nonce}, "decision": {"approve"}},
		"two decisions":    {"request": {"12." + nonce}, "decision": {"decline", "approve"}},
		"unknown decision": {"request": {"12." + nonce}, "decision": {"promote"}},
		"capital decision": {"request": {"12." + nonce}, "decision": {"Approve"}},
		"no dot":           {"request": {"12"}, "decision": {"approve"}},
		"no nonce":         {"request": {"12."}, "decision": {"approve"}},
		"short nonce":      {"request": {"12." + nonce[1:]}, "decision": {"approve"}},
		"long nonce":       {"request": {"12." + nonce + "0"}, "decision": {"approve"}},
		"upper nonce":      {"request": {"12." + strings.ToUpper(nonce)}, "decision": {"approve"}},
		"non-hex nonce":    {"request": {"12." + "g" + nonce[1:]}, "decision": {"approve"}},
		"old time form":    {"request": {"12." + strconv.FormatInt(t0.Unix(), 10)}, "decision": {"approve"}},
		"two dots":         {"request": {"12." + nonce + ".1"}, "decision": {"approve"}},
		"zero id":          {"request": {"0." + nonce}, "decision": {"approve"}},
		"leading zero":     {"request": {"012." + nonce}, "decision": {"approve"}},
		"negative":         {"request": {"-12." + nonce}, "decision": {"approve"}},
		"plus":             {"request": {"+12." + nonce}, "decision": {"approve"}},
		"spaces":           {"request": {" 12." + nonce}, "decision": {"approve"}},
		"overflow":         {"request": {"99999999999999999999." + nonce}, "decision": {"approve"}},
		"arabic digits":    {"request": {"\u0661\u0662." + nonce}, "decision": {"approve"}},
		"oversized":        {"request": {strings.Repeat("1", 5000)}, "decision": {"approve"}},
		"hex":              {"request": {"0x1." + nonce}, "decision": {"approve"}},
	} {
		if got, err := join.ParseDecision(values); !errors.Is(err, join.ErrDecision) {
			t.Errorf("%s: ParseDecision = %+v, %v; want ErrDecision", name, got, err)
		}
	}
}

// Property: every key RequestField writes parses back to itself.
func TestRequestFieldProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	for range 2000 {
		key := join.Key{ID: rng.Int63n(1<<62) + 1, Nonce: join.NewNonce()}
		got, err := join.ParseDecision(url.Values{"request": {join.RequestField(key)}, "decision": {"approve"}})
		if err != nil || got.Key != key {
			t.Fatalf("%+v: %+v, %v", key, got, err)
		}
	}
}

func FuzzParseDecision(f *testing.F) {
	for _, s := range []string{"1." + nonce, "12." + nonce, "0.0", "-1.5", "1..2", "\u0661.\u0661", strings.Repeat("9", 40)} {
		f.Add(s, "approve")
	}
	f.Fuzz(func(t *testing.T, request, decision string) {
		got, err := join.ParseDecision(url.Values{"request": {request}, "decision": {decision}})
		if err != nil {
			return
		}
		if got.Key.ID <= 0 || !join.ValidNonce(got.Key.Nonce) || (got.Action != join.Approve && got.Action != join.Decline) {
			t.Fatalf("accepted an impossible decision %+v", got)
		}
		if join.RequestField(got.Key) != request {
			t.Fatalf("accepted %q, which is not canonical (%q)", request, join.RequestField(got.Key))
		}
	})
}

func TestParseFormReadsTheFields(t *testing.T) {
	got := join.ParseForm(url.Values{"username": {"bob"}, "password": {"p1"}, "confirm": {"p2"}, "message": {"m"}, "role": {"owner"}})
	if got != (join.Submission{Username: "bob", Password: "p1", Confirm: "p2", Message: "m"}) {
		t.Fatalf("ParseForm = %+v", got)
	}
}

func TestFormEscapesAndPauses(t *testing.T) {
	f := join.Form{Action: "/join", CSRFField: "csrf", CSRF: "tok", Site: "<b>Home</b>", Username: `"><script>x</script>`,
		Message: "<img src=x onerror=alert(1)>", Error: "<i>bad</i>", SignIn: "/login", UsernameHint: "3 to 24 letters"}
	html := string(f.HTML())
	for _, bad := range []string{"<script>", "<img", "<b>Home", "<i>bad"} {
		if strings.Contains(html, bad) {
			t.Errorf("the form contains %q unescaped", bad)
		}
	}
	for _, want := range []string{`action="/join"`, `name="csrf" value="tok"`, `name="username"`, `name="password"`, `name="confirm"`,
		`name="message"`, `maxlength="500"`, `minlength="12"`, `href="/login"`, `autocomplete="new-password"`, "3 to 24 letters", `role="alert"`} {
		if !strings.Contains(html, want) {
			t.Errorf("the form lacks %q", want)
		}
	}
	paused := string(join.Form{Action: "/join", Paused: true}.HTML())
	if strings.Contains(paused, `name="password"`) || !strings.Contains(paused, "paused") {
		t.Error("a paused form must show the notice and no fields")
	}
	for _, action := range []string{"", "https://evil.example/join", "//evil.example", "javascript:alert(1)", "/a/../b"} {
		if got := (join.Form{Action: action}).HTML(); got != "" {
			t.Errorf("Form with Action %q rendered", action)
		}
	}
	if strings.Contains(string(join.Form{Action: "/join", SignIn: "https://evil.example"}.HTML()), "evil") {
		t.Error("a non-local sign-in link was rendered")
	}
}

func TestQueueShowsLiveRequestsAsPlainText(t *testing.T) {
	live := join.Request{ID: 7, Username: "\u202eevil", Message: "<script>alert(1)</script>\nsecond line", Via: "board", Requested: t0, Nonce: nonce, State: join.Pending}
	old := join.Request{ID: 8, Username: "old", Via: "form", Requested: t0.Add(-join.Lifetime), State: join.Pending}
	other := join.Request{ID: 9, Username: "other", Via: "custom-path", Requested: t0, State: join.Pending}
	html := string(join.Queue{Requests: []join.Request{live, old, other}, Action: "/admin/requests", CSRFField: "csrf", CSRF: "tok",
		Labels: map[string]string{"board": "Board <join> page"}, Now: t0.Add(time.Minute), Notice: "Approved bob.", Paused: true}.HTML())
	if strings.Contains(html, "<script>") || !strings.Contains(html, "&lt;script&gt;") {
		t.Error("the message must be escaped")
	}
	if strings.Contains(html, "\u202e") {
		t.Error("the username kept a bidirectional override")
	}
	if strings.Contains(html, ">old<") {
		t.Error("an expired request is listed")
	}
	for _, want := range []string{`value="7.` + nonce + `"`, `name="decision" value="approve"`, `name="decision" value="decline"`,
		"Board &lt;join&gt; page", "custom-path", "Approved bob.", "paused", `name="csrf" value="tok"`, `dir="auto"`, `datetime="`} {
		if !strings.Contains(html, want) {
			t.Errorf("the queue lacks %q", want)
		}
	}
	empty := string(join.Queue{Action: "/admin/requests"}.HTML())
	if !strings.Contains(empty, "No requests are waiting.") {
		t.Error("an empty queue must say so")
	}
	if (join.Queue{Action: "admin"}).HTML() != "" {
		t.Error("a relative action rendered")
	}
}

func TestWaitingFragment(t *testing.T) {
	r := join.Request{ID: 1, Username: "bob", Message: "<b>hi</b>", Requested: t0, State: join.Pending}
	html := string(join.Waiting{Request: r, Withdraw: "/join/withdraw", Leave: "/join/leave", CSRFField: "c", CSRF: "t", Site: "Home"}.HTML())
	for _, want := range []string{"waiting for an owner to approve it", "&lt;b&gt;hi", `action="/join/withdraw"`, `action="/join/leave"`, "Withdraw", "Sign out"} {
		if !strings.Contains(html, want) {
			t.Errorf("the waiting page lacks %q", want)
		}
	}
	if (join.Waiting{Request: r, Withdraw: "/w"}).HTML() != "" {
		t.Error("a waiting page without a leave path rendered")
	}
}

func TestBadge(t *testing.T) {
	for count, want := range map[int]string{0: "", -3: "", 1: "1 request to join", 3: "3 requests to join", 99: "99 requests", 100: "99&#43; requests"} {
		got := string(join.Badge(count))
		if want == "" && got != "" || want != "" && !strings.Contains(got, want) {
			t.Errorf("Badge(%d) = %q, want it to contain %q", count, got, want)
		}
	}
}

// Every comfy-join class the templates write has a rule in components.css,
// and the styles stay usable on phones and in both themes.
func TestEveryJoinClassIsStyled(t *testing.T) {
	data, err := fs.ReadFile(ui.Assets(), "components.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(data)
	r := join.Request{ID: 1, Username: "u", Message: "m", Via: "form", Requested: t0, State: join.Pending}
	markup := string(join.Form{Action: "/j", Link: "l", From: "f", UsernameHint: "h", Error: "e", SignIn: "/l"}.HTML()) +
		string(join.Form{Action: "/j", Paused: true}.HTML()) +
		string(join.Waiting{Request: r, Withdraw: "/w", Leave: "/l"}.HTML()) +
		string(join.Queue{Requests: []join.Request{r, {ID: 2, Username: "v", Requested: t0, State: join.Pending}}, Action: "/q", Now: t0}.HTML()) +
		string(join.Queue{Action: "/q"}.HTML()) + string(join.Badge(4)) + pageMarkup(t) +
		string(join.LimitsForm{Action: "/l", Error: "e", Notice: "n"}.HTML()) +
		string(join.Record{Request: join.Request{ID: 3, Username: "w", Message: "m", Requested: t0, State: join.Member, Approved: t0, Approver: 1}, Approver: "o"}.HTML())
	classes := map[string]bool{}
	for _, attr := range regexp.MustCompile(`class="([^"]*)"`).FindAllStringSubmatch(markup, -1) {
		for _, c := range strings.Fields(attr[1]) {
			classes[c] = true
		}
	}
	for c := range classes {
		if strings.HasPrefix(c, "comfy-join") && !strings.Contains(css, "."+c) {
			t.Errorf("class %s has no style in components.css", c)
		}
	}
	for _, want := range []string{"comfy-join-form", "comfy-join-from", "comfy-join-queue", "comfy-join-badge", "comfy-join-message", "comfy-join-page", "comfy-join-sr"} {
		if !classes[want] {
			t.Errorf("no template writes %s", want)
		}
	}
	for _, rule := range []string{".comfy-join-message {", ".comfy-join-badge { position: relative;", "white-space: pre-line", ".comfy-join-page {", "min-height: 44px"} {
		if !strings.Contains(css, rule) {
			t.Errorf("components.css lacks %q", rule)
		}
	}
}
