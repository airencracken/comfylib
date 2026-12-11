// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// reused is a store whose only account reused the id of an older request,
// as SQLite may after deleting the highest row.
type reused struct {
	Store
	account Request
}

func (s reused) Lookup(_ context.Context, id int64) (Request, error) {
	if id == s.account.ID {
		return s.account, nil
	}
	return Request{}, ErrNotFound
}

// A ticket names its request by id and nonce, so a ticket for a
// declined request never opens a later request that reused the id.
func TestTicketForAnotherRequestOpensNothing(t *testing.T) {
	now := ticketNow
	later := Request{ID: 5, Username: "newcomer", Requested: now.Add(-time.Minute), Nonce: NewNonce(), State: Pending}
	q, err := New(Config{Store: reused{account: later}, Mode: func(context.Context) (Mode, error) { return ModeRequests, nil },
		Hash: func(string) (string, error) { return "h", nil }, Username: func(string) error { return nil },
		Secret: ticketSecret, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	p, err := q.Pages(PagesConfig{Prefix: "/join", SignIn: "/login", Cookie: "app", RateKey: func(*http.Request) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	old := mintTicket(ticketSecret, Key{ID: 5, Nonce: NewNonce()}, now.Add(time.Hour))
	req := httptest.NewRequest(http.MethodGet, "/join/waiting", nil)
	req.Header.Add("Cookie", "app_join_wait="+old)
	if _, ok := p.Pending(req); ok {
		t.Fatal("an old ticket opened a later request with the same id")
	}
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "no longer waiting") || strings.Contains(rec.Body.String(), "newcomer") {
		t.Fatalf("the waiting page for an old ticket:\n%s", rec.Body.String())
	}
	current := mintTicket(ticketSecret, later.Key(), now.Add(time.Hour))
	req = httptest.NewRequest(http.MethodGet, "/join/waiting", nil)
	req.Header.Add("Cookie", "app_join_wait="+current)
	if _, ok := p.Pending(req); !ok {
		t.Fatal("the request's own ticket must open it")
	}
}
