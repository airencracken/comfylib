// SPDX-License-Identifier: AGPL-3.0-or-later

package websearch

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestBrowserAddresses(t *testing.T) {
	list := BrowserProviders()
	if len(list) < 8 {
		t.Fatal("missing browser choices", list)
	}
	list[0].Name = "mutated"
	if BrowserProviders()[0].Name == list[0].Name {
		t.Fatal("callers can change global provider choices")
	}
	for _, p := range BrowserProviders() {
		address := ""
		if p.Address == "" {
			address = "https://example.org/search?q={query}&x=1"
		}
		got, err := BrowserAddress(p.ID, address)
		if err != nil || !strings.Contains(got, "{query}") {
			t.Fatal(p.ID, got, err)
		}
	}
	for _, address := range []string{
		"https://example.org/?input=none#{query}", "https://{query}.example.org/",
		"http://example.org/?q={query}", "javascript:alert(1)?q={query}",
		"https://a:b@example.org/?q={query}", "https://example.org/?q={query}&again={query}",
	} {
		if _, err := BrowserAddress("custom", address); err == nil {
			t.Errorf("accepted %q", address)
		}
	}
	if _, err := BrowserAddress("bing", "https://example.org/?q={query}"); err == nil {
		t.Fatal("preset allowed an override")
	}
	if _, err := BrowserAddress("unknown", ""); err == nil {
		t.Fatal("accepted an unknown provider")
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (fn transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestAPISearchContracts(t *testing.T) {
	const query = "film photography in Taipei / & ?"
	searx, err := NewSearXNG("https://search.example.org/search", "duckduckgo")
	if err != nil {
		t.Fatal(err)
	}
	brave, err := NewBrave("brave-key")
	if err != nil {
		t.Fatal(err)
	}
	kagi, err := NewKagi("kagi-key")
	if err != nil {
		t.Fatal(err)
	}
	const hits = `[{"url":"https://example.com/rss?q=film"},{"url":"javascript:alert(0)"},{"url":"https://user:key@example.net/"},{"url":"http://example.org/pages"}]`
	for _, tc := range []struct {
		name, address, method, body string
		provider                    *Provider
		assert                      func(*testing.T, *http.Request)
	}{
		{"searxng", "search.example.org/search", "POST", `{"results":` + hits + `}`, searx, func(t *testing.T, r *http.Request) {
			if err := r.ParseForm(); err != nil || r.PostForm.Get("q") != query || r.PostForm.Get("format") != "json" ||
				r.PostForm.Get("engines") != "duckduckgo" || r.PostForm.Get("language") != "all" {
				t.Fatal(r.PostForm, err)
			}
		}},
		{"brave", "api.search.brave.com/res/v1/web/search", "GET", `{"web":{"results":` + hits + `}}`, brave, func(t *testing.T, r *http.Request) {
			if r.URL.Query().Get("q") != query || r.URL.Query().Get("country") != "ALL" ||
				r.Header.Get("X-Subscription-Token") != "brave-key" {
				t.Fatal("wrong Brave query or authentication")
			}
		}},
		{"kagi", "kagi.com/api/v1/search", "POST", `{"data":{"search":` + hits + `}}`, kagi, func(t *testing.T, r *http.Request) {
			var body struct{ Query string }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Query != query ||
				r.Header.Get("Authorization") != "Bearer kagi-key" || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("wrong Kagi query or authentication", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.provider.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != tc.method || r.URL.Host+r.URL.Path != tc.address || r.Header.Get("Accept") != "application/json" {
					t.Fatal(r.Method, r.URL, r.Header)
				}
				tc.assert(t, r)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})
			got, err := tc.provider.Search(t.Context(), query)
			want := []string{"https://example.com/rss?q=film", "http://example.org/pages"}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestAPIBoundsAndRedirects(t *testing.T) {
	for _, address := range []string{"file:///tmp/search", "https://", "https://user:secret@example.org/", "https://example.org/?format=json", "https://example.org/#"} {
		if _, err := NewSearXNG(address, ""); err == nil {
			t.Error("accepted unsafe endpoint", address)
		}
	}
	if _, err := NewSearXNG("https://example.org/search", "bing,google"); err == nil {
		t.Error("accepted more than one engine")
	}
	for _, key := range []string{"", "bad\r\nheader", strings.Repeat("x", 1025)} {
		if _, err := NewBrave(key); err == nil {
			t.Error("accepted invalid API key")
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body string
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/forbidden", http.StatusTemporaryRedirect)
			return
		case "/huge":
			body = strings.Repeat("x", maxResponse+1)
		case "/empty":
			body = `{"results":[]}`
		case "/invalid":
			body = `{"other":[]}`
		default:
			t.Error("followed the provider redirect")
			return
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	for _, path := range []string{"/redirect", "/huge", "/empty", "/invalid"} {
		p, err := NewSearXNG(server.URL+path, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Search(t.Context(), "RSS"); (err == nil) != (path == "/empty") {
			t.Fatal(path, err)
		}
	}
	p, err := NewBrave("some-key")
	if err != nil {
		t.Fatal(err)
	}
	p.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("transport logged query secret")
	})
	if _, err := p.Search(t.Context(), "query secret"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("leaked a query in an error", err)
	}
}

func FuzzBrowserAddress(f *testing.F) {
	f.Add("searxng", "https://example.org/search?q={query}")
	f.Add("custom", "https://example.org#{query}")
	f.Fuzz(func(t *testing.T, id, address string) {
		resolved, err := BrowserAddress(id, address)
		if err != nil {
			return
		}
		parsed, err := url.Parse(strings.Replace(resolved, "{query}", url.QueryEscape(" &? # 台北"), 1))
		if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Scheme != "https" ||
			strings.Count(resolved, "{query}") != 1 {
			t.Fatalf("unsafe address %q", resolved)
		}
	})
}
