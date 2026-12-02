// SPDX-License-Identifier: AGPL-3.0-or-later

// Package websearch provides browser destinations and structured web search.
package websearch

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode"
)

// BrowserProvider describes a browser search choice. An empty Address means
// the user supplies an HTTPS address template for the provider.
type BrowserProvider struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Address string `json:"address,omitempty"`
}

var browserProviders = []BrowserProvider{
	{"duckduckgo", "DuckDuckGo", "https://duckduckgo.com/?q={query}"},
	{"google", "Google", "https://www.google.com/search?q={query}"},
	{"brave", "Brave Search", "https://search.brave.com/search?q={query}"},
	{"bing", "Bing", "https://www.bing.com/search?q={query}"},
	{"kagi", "Kagi", "https://kagi.com/search?q={query}"},
	{"startpage", "Startpage", "https://www.startpage.com/sp/search?query={query}"},
	{"searxng", "SearXNG", ""},
	{"custom", "Custom", ""},
}

// BrowserProviders returns the available browser search choices.
func BrowserProviders() []BrowserProvider {
	return slices.Clone(browserProviders)
}

// BrowserAddress resolves a browser provider to its validated search template.
func BrowserAddress(id, custom string) (string, error) {
	for _, provider := range browserProviders {
		if id != provider.ID {
			continue
		}
		if provider.Address != "" {
			if custom != "" {
				return "", errors.New("choose SearXNG or Custom for a custom search address")
			}
			return provider.Address, nil
		}
		u, err := httpAddress(custom)
		if err != nil || u.Scheme != "https" || strings.Count(custom, "{query}") != 1 ||
			!strings.Contains(u.RawQuery, "{query}") {
			return "", errors.New("add an HTTPS search address with {query} in the query parameters")
		}
		return custom, nil
	}
	return "", errors.New("choose a search provider")
}

func httpAddress(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || strings.ContainsFunc(raw, unicode.IsSpace) ||
		u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("enter a valid HTTP or HTTPS address")
	}
	return u, nil
}
