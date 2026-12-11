// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelinktest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/sharelink"
)

// Failure arranges one reason a link does not work and returns the token to
// present, such as a link that expired, was revoked, whose item was deleted
// or whose creator was suspended, or a working link while the owner has
// turned sharing off. Arrange may register t.Cleanup to undo the change.
type Failure struct {
	Name    string
	Arrange func(t *testing.T) string
}

// PublicSetup describes an app's public share link route to CheckPublic.
type PublicSetup struct {
	// Handler is the app's real handler, such as its whole mux. Required.
	Handler http.Handler
	// Path returns the request path for a token, such as "/share/"+token.
	// The token is already path-escaped. Required.
	Path func(token string) string
	// Scheme is the app's token scheme, used to build garbled tokens that
	// differ from a real one in a single place. Required.
	Scheme sharelink.Scheme
	// Working returns the token of a working link. Required.
	Working func(t *testing.T) string
	// Failures are the app's reasons a link stops working. CheckPublic adds
	// malformed, oversized, other-scheme and unicode tokens itself.
	Failures []Failure
	// Forbidden are strings that must appear in no response: private data
	// the app holds about the household, such as other members' names,
	// group names or reading state. Not the shared item's own text.
	Forbidden []string
}

// Required public headers and their values.
var requiredHeaders = map[string]string{
	"Cache-Control":          "no-store",
	"Referrer-Policy":        "no-referrer",
	"X-Robots-Tag":           "noindex, nofollow",
	"X-Content-Type-Options": "nosniff",
}

type answer struct {
	status int
	header http.Header
	body   string
}

func (s PublicSetup) do(t *testing.T, method, token string) answer {
	t.Helper()
	req := httptest.NewRequest(method, "http://share.test"+s.Path(url.PathEscape(token)), nil)
	rec := httptest.NewRecorder()
	s.Handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }() // a recorder body cannot fail to close
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{status: res.StatusCode, header: res.Header, body: string(body)}
}

func (s PublicSetup) checkHeaders(t *testing.T, name string, a answer) {
	t.Helper()
	for header, want := range requiredHeaders {
		if got := a.header.Get(header); got != want {
			t.Errorf("%s: %s = %q, want %q", name, header, got, want)
		}
	}
	policy := a.header.Get("Content-Security-Policy")
	if !strings.Contains(policy, "default-src 'none'") || strings.Contains(policy, "script-src") ||
		strings.Contains(policy, "unsafe-") || !strings.Contains(policy, "frame-ancestors 'none'") {
		t.Errorf("%s: Content-Security-Policy %q must start from default-src 'none', allow no script and no framing", name, policy)
	}
	if strings.Contains(strings.ToLower(a.body), "<script") {
		t.Errorf("%s: the public page contains a script element", name)
	}
	for _, secret := range s.Forbidden {
		if secret != "" && (strings.Contains(a.body, secret) || headersContain(a.header, secret)) {
			t.Errorf("%s: the response contains the private string %q", name, secret)
		}
	}
}

func headersContain(h http.Header, s string) bool {
	for _, values := range h {
		for _, v := range values {
			if strings.Contains(v, s) {
				return true
			}
		}
	}
	return false
}

// CheckPublic proves an app's public route keeps the share link promises: a
// working link answers 200 with the public headers and no script; HEAD works;
// other methods are refused; and every failure, the app's and malformed
// tokens alike, answers 404 with the same neutral page byte for byte. No
// response may contain a Forbidden string.
func CheckPublic(t *testing.T, s PublicSetup) {
	t.Helper()
	working := s.Working(t)
	t.Run("working link", func(t *testing.T) {
		a := s.do(t, http.MethodGet, working)
		if a.status != http.StatusOK {
			t.Fatalf("GET of a working link = %d", a.status)
		}
		s.checkHeaders(t, "working link", a)
		if strings.Contains(a.body, working) {
			t.Error("the page repeats the token")
		}
		head := s.do(t, http.MethodHead, working)
		if head.status != http.StatusOK || head.body != "" {
			t.Errorf("HEAD = %d with %d bytes of body, want 200 and none", head.status, len(head.body))
		}
		s.checkHeaders(t, "HEAD", head)
		for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
			if a := s.do(t, method, working); a.status < 400 {
				t.Errorf("%s of a working link = %d, want a refusal", method, a.status)
			}
		}
	})
	t.Run("every failure looks the same", func(t *testing.T) {
		var first *answer
		var firstName string
		for _, f := range s.failures(working) {
			token := f.Arrange(t)
			for _, method := range []string{http.MethodGet, http.MethodHead} {
				a := s.do(t, method, token)
				name := f.Name + " " + method
				if a.status != http.StatusNotFound {
					t.Errorf("%s = %d, want 404", name, a.status)
				}
				s.checkHeaders(t, name, a)
				if method == http.MethodHead {
					continue
				}
				if first == nil {
					first, firstName = &a, name
					continue
				}
				if a.body != first.body || a.header.Get("Content-Security-Policy") != first.header.Get("Content-Security-Policy") {
					t.Errorf("%s answers differently from %s:\n%s\n---\n%s", name, firstName, a.body, first.body)
				}
			}
		}
	})
}

// failures returns the app's failures followed by malformed tokens derived
// from a working one.
func (s PublicSetup) failures(working string) []Failure {
	fixed := func(name, token string) Failure {
		return Failure{Name: name, Arrange: func(*testing.T) string { return token }}
	}
	other := "zzz"
	if s.Scheme == "zzz" {
		other = "yyy"
	}
	swapped := []byte(working)
	last := len(swapped) - 1
	if swapped[last] == 'a' {
		swapped[last] = 'b'
	} else {
		swapped[last] = 'a'
	}
	out := append([]Failure(nil), s.Failures...)
	return append(out,
		fixed("one character changed", string(swapped)),
		fixed("empty", " "),
		fixed("too short", working[:len(working)-1]),
		fixed("too long", working+"a"),
		fixed("oversized", strings.Repeat(working, 200)),
		fixed("other app's scheme", other+strings.TrimPrefix(working, string(s.Scheme))),
		fixed("uppercase", strings.ToUpper(working)),
		fixed("unicode lookalike", strings.Replace(working, "_", "\uff3f", 1)),
		fixed("bidi override", "\u202e"+working),
		fixed("NUL", working[:len(working)-1]+"\x00"),
		fixed("path traversal", "../"+working),
	)
}
