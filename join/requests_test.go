// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
	"github.com/airencracken/comfylib/password"
)

func TestNewChecksConfig(t *testing.T) {
	good := func() join.Config {
		return join.Config{Store: jointest.NewMemory(), Mode: func(context.Context) (join.Mode, error) { return join.ModeRequests, nil },
			Hash: jointest.Hash, Username: func(string) error { return nil }, Secret: secret}
	}
	if _, err := join.New(good()); err != nil {
		t.Fatalf("a complete config: %v", err)
	}
	for name, edit := range map[string]func(*join.Config){
		"no store":     func(c *join.Config) { c.Store = nil },
		"no mode":      func(c *join.Config) { c.Mode = nil },
		"no hash":      func(c *join.Config) { c.Hash = nil },
		"no username":  func(c *join.Config) { c.Username = nil },
		"short secret": func(c *join.Config) { c.Secret = secret[:31] },
	} {
		c := good()
		edit(&c)
		if _, err := join.New(c); !errors.Is(err, join.ErrConfig) {
			t.Errorf("%s: New = %v, want ErrConfig", name, err)
		}
	}
}

func TestSubmitMakesAPendingAccount(t *testing.T) {
	f := newFixture(t)
	f.advance(1500 * time.Millisecond)
	s := submission("joiner")
	s.Message = "  I'm Bob's \u202esister\u202c\r\n"
	r, err := f.requests.Submit(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	want := join.Request{ID: r.ID, Username: "joiner", Message: "I'm Bob's sister", Via: "form", Requested: t0.Add(time.Second), Nonce: r.Nonce, State: join.Pending}
	if r != want || !join.ValidNonce(r.Nonce) {
		t.Fatalf("Submit = %+v, want %+v with a nonce", r, want)
	}
	if len(f.notified) != 1 || f.notified[0] != r {
		t.Fatalf("Notify got %+v", f.notified)
	}
	if _, err := f.store.Authenticate(context.Background(), "joiner", goodPassword); !errors.Is(err, join.ErrPending) {
		t.Fatalf("the stored password must be the hashed one: %v", err)
	}
}

func TestSubmitRefusesInOrder(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	bad := join.Submission{Username: "alice", Password: "short", Confirm: "other", Message: strings.Repeat("x", 600)}
	f.setMode(join.ModeInviteOnly)
	if _, err := f.requests.Submit(ctx, bad); !errors.Is(err, join.ErrClosed) {
		t.Fatalf("a closed site must say only that it is closed, got %v", err)
	}
	f.setMode(join.ModeRequests)
	for _, tc := range []struct {
		name string
		edit func(*join.Submission)
		want error
	}{
		{"long message", func(s *join.Submission) { s.Message = strings.Repeat("x", 501) }, join.ErrMessage},
		{"invalid message", func(s *join.Submission) { s.Message = "\xff" }, join.ErrMessage},
		{"short password", func(s *join.Submission) { s.Password, s.Confirm = "short", "short" }, password.ErrTooShort},
		{"long password", func(s *join.Submission) { s.Password = strings.Repeat("é", 40); s.Confirm = s.Password }, password.ErrTooLong},
		{"mismatch", func(s *join.Submission) { s.Confirm = goodPassword + "!" }, join.ErrMismatch},
		{"empty username", func(s *join.Submission) { s.Username = "" }, join.ErrUsernameShape},
		{"spaced username", func(s *join.Submission) { s.Username = "bob smith" }, join.ErrUsernameShape},
		{"bidi username", func(s *join.Submission) { s.Username = "bob\u202enimda" }, join.ErrUsernameShape},
		{"zero width username", func(s *join.Submission) { s.Username = "bo\u200bb" }, join.ErrUsernameShape},
		{"control username", func(s *join.Submission) { s.Username = "bob\x00" }, join.ErrUsernameShape},
		{"invalid username", func(s *join.Submission) { s.Username = "bob\xff" }, join.ErrUsernameShape},
		{"oversized username", func(s *join.Submission) { s.Username = strings.Repeat("b", 65) }, join.ErrUsernameShape},
		{"taken username", func(s *join.Submission) { s.Username = "alice" }, join.ErrTaken},
		{"taken in another case", func(s *join.Submission) { s.Username = "ALICE" }, join.ErrTaken},
	} {
		s := submission("joiner")
		tc.edit(&s)
		if _, err := f.requests.Submit(ctx, s); !errors.Is(err, tc.want) || !join.IsProblem(err) {
			t.Errorf("%s: Submit = %v, want %v shown to the requester", tc.name, err, tc.want)
		}
	}
	var name *join.UsernameError
	if _, err := f.requests.Submit(ctx, submission("badname")); !errors.As(err, &name) || err.Error() != "Use letters only." || !join.IsProblem(err) {
		t.Fatalf("the app's username rule must be shown as it is, got %v", err)
	}
	if n, _ := f.requests.Count(ctx); n != 0 || len(f.notified) != 0 {
		t.Fatalf("refused submissions made %d requests and %d notices", n, len(f.notified))
	}
}

// Once paused, the form says so whatever username is asked for, so it
// cannot be used to probe which usernames exist.
func TestPausedRevealsNoUsernames(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.setLimits(join.Limits{Waiting: 2, PerHour: 5})
	f.submit(t, "one")
	f.submit(t, "two")
	if paused, err := f.requests.Paused(ctx); err != nil || !paused {
		t.Fatalf("Paused = %v, %v", paused, err)
	}
	for _, name := range []string{"alice", "one", "free"} {
		if _, err := f.requests.Submit(ctx, submission(name)); !errors.Is(err, join.ErrPaused) {
			t.Errorf("Submit %s while paused = %v, want ErrPaused", name, err)
		}
	}
	f.advance(join.Lifetime)
	if paused, _ := f.requests.Paused(ctx); paused {
		t.Fatal("expired requests must not keep the form paused")
	}
	f.submit(t, "three")
}

// A store that refuses at the cap is the last word even when the early
// check passed, as when two requests race.
func TestStoreHasTheLastWordOnTheCap(t *testing.T) {
	f := newFixture(t, func(c *join.Config) { c.Store = capAtCreate{jointest.NewMemory()} })
	if _, err := f.requests.Submit(context.Background(), submission("joiner")); !errors.Is(err, join.ErrPaused) {
		t.Fatalf("Submit = %v, want the store's ErrPaused", err)
	}
	if len(f.notified) != 0 {
		t.Fatal("a refused request notified the owners")
	}
}

type capAtCreate struct{ *jointest.Memory }

func (capAtCreate) Create(context.Context, join.NewAccount, int) (join.Request, error) {
	return join.Request{}, join.ErrPaused
}

func TestConcurrentSubmitsRespectTheCap(t *testing.T) {
	f := newFixture(t)
	f.setLimits(join.Limits{Waiting: 7, PerHour: 5})
	var made, paused atomic.Int32
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Go(func() {
			_, err := f.requests.Submit(context.Background(), submission(fmt.Sprintf("racer%d", i)))
			switch {
			case err == nil:
				made.Add(1)
			case errors.Is(err, join.ErrPaused):
				paused.Add(1)
			default:
				t.Errorf("Submit: %v", err)
			}
		})
	}
	wg.Wait()
	if made.Load() != 7 || paused.Load() != 23 {
		t.Fatalf("made %d and paused %d; want 7 and 23", made.Load(), paused.Load())
	}
}

func TestNotifyFailureKeepsTheRequest(t *testing.T) {
	f := newFixture(t)
	f.notifyErr = errors.New("relay down")
	if _, err := f.requests.Submit(context.Background(), submission("joiner")); err != nil {
		t.Fatalf("a failed notice must not fail the request: %v", err)
	}
	if n, _ := f.requests.Count(context.Background()); n != 1 {
		t.Fatal("the request was lost")
	}
}

func TestHashFailuresAreServerErrors(t *testing.T) {
	for name, hash := range map[string]func(string) (string, error){
		"error": func(string) (string, error) { return "", errors.New("no entropy") },
		"empty": func(string) (string, error) { return "", nil },
	} {
		f := newFixture(t, func(c *join.Config) { c.Hash = hash })
		_, err := f.requests.Submit(context.Background(), submission("joiner"))
		if err == nil || join.IsProblem(err) {
			t.Errorf("%s: Submit = %v, want a server error", name, err)
		}
	}
}

func TestProviderRequests(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	id := join.Identity{Issuer: "https://id.example", Subject: "abc"}
	r, err := f.requests.Submit(ctx, join.Submission{Username: "joiner", Identity: id})
	if err != nil || r.Via != "provider" {
		t.Fatalf("Submit with an identity = %+v, %v", r, err)
	}
	if owner, ok := f.store.IdentityOwner(id); !ok || owner != r.ID {
		t.Fatal("the identity was not linked")
	}
	for name, s := range map[string]join.Submission{
		"with a password": {Username: "joiner2", Password: goodPassword, Confirm: goodPassword, Identity: id},
		"half identity":   {Username: "joiner2", Identity: join.Identity{Issuer: "https://id.example"}},
	} {
		if _, err := f.requests.Submit(ctx, s); !errors.Is(err, join.ErrConfig) {
			t.Errorf("%s: Submit = %v, want ErrConfig", name, err)
		}
	}
	if _, err := f.requests.Submit(ctx, join.Submission{Username: "joiner3", Password: goodPassword, Confirm: goodPassword, Via: "Bad Via"}); !errors.Is(err, join.ErrConfig) {
		t.Errorf("a malformed via = %v, want ErrConfig", err)
	}
	r2, err := f.requests.Submit(ctx, join.Submission{Username: "joiner4", Password: goodPassword, Confirm: goodPassword, Via: "board"})
	if err != nil || r2.Via != "board" {
		t.Fatalf("an app's via = %+v, %v", r2, err)
	}
}

func TestDecisionsActOnlyOnTheRequestTheyName(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.submit(t, "joiner")
	for name, key := range map[string]join.Key{
		"zero":                      {},
		"no nonce":                  {ID: r.ID},
		"negative id":               {ID: -r.ID, Nonce: r.Nonce},
		"the member's id":           {ID: f.member, Nonce: r.Nonce},
		"another nonce":             {ID: r.ID, Nonce: join.NewNonce()},
		"an upper-case nonce":       {ID: r.ID, Nonce: strings.ToUpper(r.Nonce)},
		"an id that does not exist": {ID: r.ID + 99, Nonce: r.Nonce},
	} {
		for _, action := range []join.Action{join.Approve, join.Decline} {
			if err := f.requests.Decide(ctx, join.Decision{Key: key, Action: action}, f.owner); !errors.Is(err, join.ErrNotFound) {
				t.Errorf("%s %s = %v, want ErrNotFound", action, name, err)
			}
		}
	}
	if err := f.requests.Decide(ctx, join.Decision{Key: r.Key(), Action: "promote"}, f.owner); !errors.Is(err, join.ErrDecision) {
		t.Errorf("an unknown action = %v", err)
	}
	if got, err := f.requests.Lookup(ctx, f.member); err != nil || got.State != join.Member {
		t.Fatalf("decisions on the member's id changed it: %+v, %v", got, err)
	}
	if err := f.requests.Approve(ctx, r.Key(), f.owner); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if err := f.requests.Approve(ctx, r.Key(), f.owner); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("a replayed approval = %v", err)
	}
	if err := f.requests.Decline(ctx, r.Key()); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("declining an approved member = %v", err)
	}
	if f.store.Privileged(r.ID) {
		t.Fatal("approval granted a role")
	}
	if _, err := f.requests.Lookup(ctx, 0); !errors.Is(err, join.ErrNotFound) {
		t.Fatal("Lookup(0)")
	}
}

func TestDeclineFreesTheUsernameAndReplaysFail(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := f.submit(t, "joiner")
	if err := f.requests.Decline(ctx, r.Key()); err != nil {
		t.Fatal(err)
	}
	for _, action := range []join.Action{join.Approve, join.Decline} {
		if err := f.requests.Decide(ctx, join.Decision{Key: r.Key(), Action: action}, f.owner); !errors.Is(err, join.ErrNotFound) {
			t.Fatalf("a replayed %s = %v", action, err)
		}
	}
	f.advance(time.Second)
	again := f.submit(t, "joiner")
	if err := f.requests.Withdraw(ctx, r.Key()); !errors.Is(err, join.ErrNotFound) {
		t.Fatal("the old key withdrew the new request")
	}
	if err := f.requests.Withdraw(ctx, again.Key()); err != nil {
		t.Fatal(err)
	}
}

func TestExpiry(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old := f.submit(t, "old")
	f.advance(time.Hour)
	young := f.submit(t, "young")
	f.advance(join.Lifetime - time.Hour)
	if err := f.requests.Approve(ctx, old.Key(), f.owner); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("approving at the instant of expiry = %v", err)
	}
	if list, _ := f.requests.List(ctx); len(list) != 1 || list[0].ID != young.ID {
		t.Fatalf("List = %+v; want only the live request", list)
	}
	if n, err := f.requests.Expire(ctx); err != nil || n != 1 {
		t.Fatalf("Expire = %d, %v", n, err)
	}
	if _, err := f.requests.Lookup(ctx, old.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatal("the expired account is still there")
	}
	if err := f.requests.Approve(ctx, young.Key(), f.owner); err != nil {
		t.Fatalf("the young request must still be approvable: %v", err)
	}
}

func TestModeErrorsAreServerErrors(t *testing.T) {
	f := newFixture(t, func(c *join.Config) {
		c.Mode = func(context.Context) (join.Mode, error) { return "", errors.New("disk") }
	})
	if _, err := f.requests.Submit(context.Background(), submission("joiner")); err == nil || join.IsProblem(err) {
		t.Fatalf("Submit = %v, want a server error", err)
	}
	if join.IsProblem(errors.New("x")) || !join.IsProblem(fmt.Errorf("wrapped: %w", join.ErrTaken)) {
		t.Fatal("IsProblem")
	}
}

func TestDecideDispatches(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	declined, approved := f.submit(t, "declined"), f.submit(t, "approved")
	if err := f.requests.Decide(ctx, join.Decision{Key: declined.Key(), Action: join.Decline}, f.owner); err != nil {
		t.Fatal(err)
	}
	if _, err := f.requests.Lookup(ctx, declined.ID); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("Decide(decline) must delete the account, got %v", err)
	}
	if err := f.requests.Decide(ctx, join.Decision{Key: approved.Key(), Action: join.Approve}, f.owner); err != nil {
		t.Fatal(err)
	}
	if got, err := f.requests.Lookup(ctx, approved.ID); err != nil || got.State != join.Member {
		t.Fatalf("Decide(approve) must make a member, got %+v, %v", got, err)
	}
}

// SQLite reuses the highest row id after a delete, and two requests can
// arrive in one second. A decision or ticket for the first must never act on
// the second.
func TestStaleKeysNeverActOnAReusedID(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	first := f.submit(t, "first")
	if err := f.requests.Decline(ctx, first.Key()); err != nil {
		t.Fatal(err)
	}
	second := f.submit(t, "second")
	if second.ID != first.ID || !second.Requested.Equal(first.Requested) {
		t.Fatalf("the reference store should reuse the id in the same second: %+v then %+v", first, second)
	}
	for _, action := range []join.Action{join.Approve, join.Decline} {
		if err := f.requests.Decide(ctx, join.Decision{Key: first.Key(), Action: action}, f.owner); !errors.Is(err, join.ErrNotFound) {
			t.Fatalf("a stale %s = %v, want ErrNotFound", action, err)
		}
	}
	if err := f.requests.Withdraw(ctx, first.Key()); !errors.Is(err, join.ErrNotFound) {
		t.Fatalf("a stale withdrawal = %v", err)
	}
	if got, err := f.requests.Lookup(ctx, second.ID); err != nil || got.State != join.Pending || got.Username != "second" {
		t.Fatalf("a stale key changed the later request: %+v, %v", got, err)
	}
}

// counting is a store that counts the decisions that reach it.
type counting struct {
	*jointest.Memory
	calls atomic.Int32
}

func (c *counting) Approve(ctx context.Context, key join.Key, approver int64, at, since time.Time) (bool, error) {
	c.calls.Add(1)
	return c.Memory.Approve(ctx, key, approver, at, since)
}

func (c *counting) Remove(ctx context.Context, key join.Key) (bool, error) {
	c.calls.Add(1)
	return c.Memory.Remove(ctx, key)
}

func TestMalformedKeysNeverReachTheStore(t *testing.T) {
	store := &counting{Memory: jointest.NewMemory()}
	f := newFixture(t, func(c *join.Config) { c.Store = store })
	r := f.submit(t, "joiner")
	for _, key := range []join.Key{{}, {ID: r.ID}, {ID: r.ID, Nonce: "short"}, {ID: r.ID, Nonce: strings.ToUpper(r.Nonce)}, {ID: 0, Nonce: r.Nonce}} {
		for _, action := range []join.Action{join.Approve, join.Decline} {
			if err := f.requests.Decide(context.Background(), join.Decision{Key: key, Action: action}, f.owner); !errors.Is(err, join.ErrNotFound) {
				t.Fatalf("%s %+v = %v", action, key, err)
			}
		}
	}
	if n := store.calls.Load(); n != 0 {
		t.Fatalf("%d malformed decisions reached the store", n)
	}
}
