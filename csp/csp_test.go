// SPDX-License-Identifier: AGPL-3.0-or-later

package csp

import (
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Tidings' base policy, which its podcast pages extend with media-src.
const tidings = "default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"

func TestWithAddsMediaForOneResponseOnly(t *testing.T) {
	base := MustParse(tidings)
	origin, err := Origin("http://Audio.Example.com/episodes/1.mp3?token=x")
	if err != nil || origin != "http://audio.example.com" {
		t.Fatal(origin, err)
	}
	page, err := base.With("media-src", origin, "https:")
	if err != nil {
		t.Fatal(err)
	}
	if got := page.String(); got != tidings+"; media-src http://audio.example.com https:" {
		t.Fatal(got)
	}
	if base.String() != tidings {
		t.Fatal("With changed the base policy:", base)
	}
	w := httptest.NewRecorder()
	page.Set(w.Header())
	if w.Header().Get(Header) != page.String() {
		t.Fatal(w.Header())
	}
}

func TestWithStartsFromTheFallbackAndOnlyWidens(t *testing.T) {
	base := MustParse("default-src 'self' https://static.example.com; script-src 'self'; img-src 'none'")
	cases := []struct {
		directive string
		sources   []string
		want      string
	}{
		{"media-src", []string{"https://cdn.example.com"}, "media-src 'self' https://static.example.com https://cdn.example.com"},
		{"img-src", []string{"data:"}, "img-src data:"},
		{"img-src", []string{"'self'", "'self'"}, "img-src 'self'"},
		{"img-src", []string{"'SELF'"}, ""},
		{"script-src-elem", []string{"'nonce-abc123=='"}, "script-src-elem 'self' 'nonce-abc123=='"},
		{"worker-src", []string{"blob:"}, ""},
		{"worker-src", []string{"https://w.example.com"}, "worker-src 'self' https://w.example.com"},
		{"style-src", []string{"'sha256-AbC+/9_-='"}, "style-src 'self' https://static.example.com 'sha256-AbC+/9_-='"},
		{"MEDIA-SRC", []string{"https:"}, "media-src 'self' https://static.example.com https:"},
		{"img-src", nil, "img-src 'none'"},
	}
	for _, tc := range cases {
		got, err := base.With(tc.directive, tc.sources...)
		if tc.want == "" {
			if !errors.Is(err, ErrSource) {
				t.Errorf("%s %v: %v, want ErrSource", tc.directive, tc.sources, err)
			}
			continue
		}
		name, _, _ := strings.Cut(tc.want, " ")
		sources, ok := got.Sources(name)
		if err != nil || !ok || strings.Join(append([]string{name}, sources...), " ") != tc.want {
			t.Errorf("%s %v = %q, %v; want %q", tc.directive, tc.sources, got, err, tc.want)
		}
	}
	if base.String() != "default-src 'self' https://static.example.com; script-src 'self'; img-src 'none'" {
		t.Fatal("With changed the base policy:", base)
	}
}

func TestWithRefusesUnsafeSourcesAndDirectives(t *testing.T) {
	base := MustParse(tidings)
	for _, source := range []string{"*", "'unsafe-inline'", "'unsafe-eval'", "'unsafe-hashes'", "'wasm-unsafe-eval'",
		"'strict-dynamic'", "'report-sample'", "'none'", "https://*.example.com", "https://example.com/path",
		"https://example.com; script-src *", "https://example.com,script-src *", "https://exa mple.com",
		"https://example.com\r\nSet-Cookie: x", "javascript:", "filesystem:", "ftp://example.com",
		"https://user@example.com", "https://EXAMPLE.com", "https://example.com:", "https://example.com:123456",
		"https://example.com:*", "https://[::1", "https://[::g]", "https://.example.com", "https://a..b",
		"'nonce-'", "'nonce-abc'", "'nonce-ab'c'", "'sha1-abc='", "self", "'self", "", "https://ex\u00e4mple.com",
		"https://example.com\x00", "'nonce-a b'", "https://-x.example.com"} {
		if _, err := base.With("media-src", source); !errors.Is(err, ErrSource) {
			t.Errorf("media-src %q: %v, want ErrSource", source, err)
		}
	}
	for _, directive := range []string{"script-src", "script-src-elem", "style-src", "object-src", "worker-src",
		"frame-src", "connect-src", "form-action", "base-uri"} {
		for _, source := range []string{"data:", "blob:", "'unsafe-inline'"} {
			if _, err := base.With(directive, source); !errors.Is(err, ErrSource) {
				t.Errorf("%s %q: %v, want ErrSource", directive, source, err)
			}
		}
	}
	for _, directive := range []string{"img-src", "media-src", "connect-src", "object-src"} {
		if _, err := base.With(directive, "'nonce-abc123'"); !errors.Is(err, ErrSource) {
			t.Errorf("a nonce is meaningless for %s: %v", directive, err)
		}
	}
	for _, name := range []string{"report-uri", "sandbox", "upgrade-insecure-requests", "require-trusted-types-for",
		"unknown-src", "", "media-src;", "trusted-types"} {
		if _, err := base.With(name, "https:"); !errors.Is(err, ErrDirective) {
			t.Errorf("directive %q: %v, want ErrDirective", name, err)
		}
	}
	// Adding to a missing directive that has no fallback would restrict it.
	open := MustParse("img-src 'self'")
	for _, name := range []string{"form-action", "frame-ancestors", "base-uri", "media-src"} {
		if _, err := open.With(name, "'self'"); !errors.Is(err, ErrDirective) {
			t.Errorf("%s on a policy without it: %v", name, err)
		}
	}
	if got, err := base.With("form-action", "https://login.example.com"); err != nil ||
		!strings.Contains(got.String(), "form-action 'self' https://login.example.com") {
		t.Fatal(got, err)
	}
	if got, err := base.With("frame-ancestors", "https://overlook.example.com"); err != nil ||
		!strings.Contains(got.String(), "frame-ancestors https://overlook.example.com") {
		t.Fatal(got, err)
	}
}

func TestParseRefusesMalformedPolicies(t *testing.T) {
	for _, policy := range []string{"img-src 'self'; img-src https:", "img-src 'self'; IMG-SRC https:", "img_src 'self'",
		"-src 'self'", "img-src 'self', script-src *", "img-src caf\u00e9.example", "img-src a\x00b", "img-src \x7f",
		"1-src x"} {
		if _, err := Parse(policy); !errors.Is(err, ErrPolicy) {
			t.Errorf("Parse(%q): %v", policy, err)
		}
	}
	p, err := Parse("  Default-Src  'none' ;; img-src\t'self' ; ")
	if err != nil || p.String() != "default-src 'none'; img-src 'self'" {
		t.Fatal(p, err)
	}
	empty, err := Parse("")
	if err != nil || empty.String() != "" {
		t.Fatal(empty, err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("MustParse accepted a malformed policy")
		}
	}()
	MustParse("img-src a; img-src b")
}

func TestMustWithPanicsOnUnsafeSource(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("MustWith accepted 'unsafe-inline'")
		}
	}()
	MustParse(tidings).MustWith("script-src", "'unsafe-inline'")
}

func TestOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://cdn.example.com/a.js":       "https://cdn.example.com",
		"http://198.51.100.7:8080/x":         "http://198.51.100.7:8080",
		"wss://live.example.com/socket":      "wss://live.example.com",
		"https://[2001:db8::1]:8443/":        "https://[2001:db8::1]:8443",
		"HTTPS://CDN.EXAMPLE.COM":            "https://cdn.example.com",
		"https://cdn.example.com/a b; x 'y'": "https://cdn.example.com",
	} {
		if got, err := Origin(raw); err != nil || got != want {
			t.Errorf("Origin(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "/relative", "ftp://example.com", "https://user:pw@example.com/", "mailto:a@b.c",
		"javascript:alert(1)", "https://", "https://ex\u00e4mple.com/", "https://*.example.com/", "data:text/plain,x",
		"https://example.com:99999999/", "http://x;frame-src/episode.mp3", "http://a'b/", "http://a,b/", "http://a(b)/"} {
		if got, err := Origin(raw); !errors.Is(err, ErrSource) {
			t.Errorf("Origin(%q) = %q, %v", raw, got, err)
		}
	}
}

// Whatever With accepts keeps the header one policy: every added source is
// a single token without separators, base directives are kept, and parsing
// the result again returns the same policy.
func TestWithPropertyNeverBreaksThePolicy(t *testing.T) {
	pieces := []string{"https:", "http://", "https://", "wss://", "'self'", "'nonce-", "'sha256-", "abc", "ABC", "=", "'",
		";", ",", " ", "*", ".", ":", "443", "[", "]", "::1", "example.com", "data:", "/", "\n", "-", "_", "\u00e9"}
	directives := []string{"media-src", "img-src", "script-src", "style-src-elem", "worker-src", "form-action", "font-src"}
	base := MustParse(tidings)
	r := rand.New(rand.NewPCG(11, 12))
	accepted := 0
	for range 50000 {
		var b strings.Builder
		for range 1 + r.IntN(4) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		source := b.String()
		name := directives[r.IntN(len(directives))]
		got, err := base.With(name, source)
		if err != nil {
			continue
		}
		accepted++
		if strings.ContainsAny(source, " ;,\r\n\t*") || strings.Contains(source, "unsafe") {
			t.Fatalf("With(%q, %q) accepted", name, source)
		}
		again, err := Parse(got.String())
		if err != nil || again.String() != got.String() {
			t.Fatalf("With(%q, %q) = %q does not parse back: %v", name, source, got, err)
		}
		for _, d := range base.directives {
			if d.name == name {
				continue
			}
			if sources, _ := got.Sources(d.name); strings.Join(sources, " ") != strings.Join(d.sources, " ") {
				t.Fatalf("With(%q) changed %s", name, d.name)
			}
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d sources accepted; the property proved little", accepted)
	}
}

func TestPoliciesAreSafeToShareAcrossRequests(t *testing.T) {
	base := MustParse(tidings)
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			host := []string{"https://a.example.com", "https://b.example.com"}[i%2]
			page := base.MustWith("media-src", host)
			if !strings.HasSuffix(page.String(), "media-src "+host) {
				t.Error(page)
			}
		})
	}
	wg.Wait()
	if base.String() != tidings {
		t.Fatal("shared base changed:", base)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { base.Set(w.Header()) })
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Header().Get(Header) != tidings {
		t.Fatal(w.Header())
	}
}

func FuzzWith(f *testing.F) {
	for _, seed := range []string{"https://cdn.example.com", "'self'", "'nonce-abc'", "*", "https://a; script-src *"} {
		f.Add("media-src", seed)
	}
	base := MustParse(tidings)
	f.Fuzz(func(t *testing.T, name, source string) {
		got, err := base.With(name, source)
		if err != nil {
			return
		}
		if strings.ContainsAny(source, " ;,\r\n\t*\x00") {
			t.Fatalf("With(%q, %q) accepted", name, source)
		}
		if again, err := Parse(got.String()); err != nil || again.String() != got.String() {
			t.Fatalf("With(%q, %q) = %q", name, source, got)
		}
	})
}
