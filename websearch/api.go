// SPDX-License-Identifier: AGPL-3.0-or-later

package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxResponse = 1 << 20
const resultLimit = 20

type providerKind uint8

const (
	searxng providerKind = iota + 1
	brave
	kagi
)

// Provider queries a configured structured web search service. It can be
// reused concurrently. Credentials are attached only to the service's API.
type Provider struct {
	kind     providerKind
	endpoint string
	engine   string
	key      string
	client   *http.Client
}

func provider(kind providerKind, endpoint string) *Provider {
	return &Provider{
		kind: kind, endpoint: endpoint,
		client: &http.Client{
			Timeout: 6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// NewSearXNG connects to an operator-chosen SearXNG search endpoint. A specific
// engine name can be supplied to override the instance's default engines.
func NewSearXNG(endpoint, engine string) (*Provider, error) {
	u, err := httpAddress(endpoint)
	if err != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(endpoint, "#") {
		return nil, errors.New("SearXNG needs an HTTP or HTTPS search endpoint without credentials, query, or fragment")
	}
	if len(engine) > 60 || strings.TrimSpace(engine) != engine || strings.ContainsAny(engine, ",!") ||
		strings.ContainsFunc(engine, unicode.IsControl) {
		return nil, errors.New("provide a single SearXNG engine name")
	}
	p := provider(searxng, u.String())
	p.engine = engine
	return p, nil
}

func keyedProvider(kind providerKind, endpoint, key string) (*Provider, error) {
	if key == "" || len(key) > 1024 || strings.ContainsFunc(key, func(r rune) bool {
		return r <= ' ' || r >= 127
	}) {
		return nil, errors.New("provide a valid search API key")
	}
	p := provider(kind, endpoint)
	p.key = key
	return p, nil
}

// NewBrave connects to the Brave Web Search API.
func NewBrave(key string) (*Provider, error) {
	return keyedProvider(brave, "https://api.search.brave.com/res/v1/web/search", key)
}

// NewKagi connects to the Kagi v1 Search API.
func NewKagi(key string) (*Provider, error) {
	return keyedProvider(kagi, "https://kagi.com/api/v1/search", key)
}

func (p *Provider) request(ctx context.Context, query string) (*http.Request, error) {
	switch p.kind {
	case searxng:
		values := url.Values{"q": {query}, "format": {"json"}, "language": {"all"}}
		if p.engine != "" {
			values.Set("engines", p.engine)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, strings.NewReader(values.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		return req, err
	case brave:
		values := url.Values{"q": {query}, "country": {"ALL"}, "count": {strconv.Itoa(resultLimit)}, "result_filter": {"web"}}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.endpoint+"?"+values.Encode(), nil)
		if err == nil {
			req.Header.Set("X-Subscription-Token", p.key)
		}
		return req, err
	case kagi:
		body, err := json.Marshal(struct {
			Query string `json:"query"`
			Limit int    `json:"limit"`
		}{query, resultLimit})
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, strings.NewReader(string(body)))
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+p.key)
			req.Header.Set("Content-Type", "application/json")
		}
		return req, err
	default:
		return nil, errors.New("configure a search provider")
	}
}

type result struct {
	URL string `json:"url"`
}

// Search returns a bounded list of HTTP(S) result addresses in provider order.
func (p *Provider) Search(ctx context.Context, query string) ([]string, error) {
	if strings.TrimSpace(query) == "" || len(query) > 4096 || !utf8.ValidString(query) ||
		strings.ContainsFunc(query, unicode.IsControl) {
		return nil, errors.New("enter a search query on one line")
	}
	req, err := p.request(ctx, query)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Client errors can include the request URL and the reader's query.
		return nil, errors.New("could not reach the search provider")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search provider returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(body) > maxResponse {
		return nil, errors.New("could not read the search provider response")
	}
	return decodeResults(p.kind, body)
}

func decodeResults(kind providerKind, body []byte) ([]string, error) {
	var payload struct {
		Type    string   `json:"type"`
		Results []result `json:"results"`
		Web     *struct {
			Results []result `json:"results"`
		} `json:"web"`
		Data *struct {
			Search []result `json:"search"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("invalid search provider response")
	}
	var results []result
	switch kind {
	case searxng:
		results = payload.Results
	case brave:
		if payload.Web != nil {
			results = payload.Web.Results
		} else if payload.Type == "search" {
			results = []result{}
		}
	case kagi:
		if payload.Data != nil {
			results = payload.Data.Search
			if results == nil {
				results = []result{}
			}
		}
	}
	if results == nil {
		return nil, errors.New("invalid search provider response")
	}
	addresses := make([]string, 0, min(len(results), resultLimit))
	for _, item := range results {
		if _, err := httpAddress(item.URL); err == nil {
			addresses = append(addresses, item.URL)
			if len(addresses) == resultLimit {
				break
			}
		}
	}
	return addresses, nil
}
