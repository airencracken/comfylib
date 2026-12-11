// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/sharelink"
	"github.com/airencracken/comfylib/sharelink/sharelinktest"
)

// A Tidings-style story share: the app keeps links in its own store, the
// owner's switch in its settings, and fills in the card from the story.
func Example() {
	store := sharelinktest.NewMemory() // an app uses its own database
	sharingOn := true
	links, err := sharelink.New(sharelink.Config{
		Scheme:  sharelink.MustScheme("tds"),
		Store:   store,
		Enabled: func(context.Context) (bool, error) { return sharingOn, nil },
		// The story still exists and its sharer is not suspended.
		Available: func(context.Context, sharelink.Link) (bool, error) { return true, nil },
		Now:       func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		panic(err)
	}

	// POST /stories/42/share, after the app's CSRF and member checks.
	form, err := sharelink.ParseForm(map[string][]string{"lifetime": {"7"}, "note": {"You'll like this"}, "include": {"h:9"}})
	if err != nil {
		panic(err)
	}
	created, err := links.Create(context.Background(), sharelink.Request{
		Member: 1, Item: sharelink.Item{Kind: "story", ID: strconv.Itoa(42)},
		Lifetime: form.Lifetime, Note: form.Note, Include: form.Include,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println(strings.HasPrefix(created.Token, "tds_"), len(created.Token))

	// GET /share/{token}
	mux := http.NewServeMux()
	mux.Handle("GET /share/{token}", sharelink.Public{
		Links: links,
		Page:  sharelink.Page{Stylesheets: []string{"/static/app.css", "/static/comfyware/components.css"}},
		Card: func(_ context.Context, l sharelink.Link) (sharelink.Card, error) {
			// Look up story l.Item.ID and the highlights in l.Include.
			return sharelink.Card{
				Title: "Rivers return to the valley", Source: "The Gazette",
				Date:    time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
				Summary: "The feed's own summary.", Quotes: []string{"A highlight the sharer chose."},
				Sharer: "Alice",
				Action: sharelink.Action{Label: "Read the original article", URL: "https://news.example.com/rivers", External: true},
			}, nil
		},
	})
	for _, on := range []bool{true, false} {
		sharingOn = on
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/share/"+created.Token, nil))
		fmt.Println(rec.Code, rec.Header().Get("Cache-Control"), strings.Contains(rec.Body.String(), "Rivers return"))
	}
	// Output:
	// true 49
	// 200 no-store true
	// 404 no-store false
}
