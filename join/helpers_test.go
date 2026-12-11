// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airencracken/comfylib/join"
	"github.com/airencracken/comfylib/join/jointest"
)

var (
	t0     = jointest.Start
	secret = []byte(strings.Repeat("s", 32))
)

const goodPassword = "a good password"

// fixture is a Requests over a Memory with a clock and mode the test moves.
type fixture struct {
	mu        sync.Mutex
	now       time.Time
	mode      join.Mode
	store     *jointest.Memory
	member    int64
	owner     int64
	limits    join.Limits
	requests  *join.Requests
	notified  []join.Request
	notifyErr error
}

func newFixture(t *testing.T, edit ...func(*join.Config)) *fixture {
	t.Helper()
	f := &fixture{now: t0, mode: join.ModeRequests, store: jointest.NewMemory(), limits: join.DefaultLimits()}
	f.member = f.store.AddMember("alice", "alice password", false)
	f.owner = f.store.AddMember("olive", "olive password", true)
	cfg := join.Config{
		Store: f.store,
		Mode: func(context.Context) (join.Mode, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.mode, nil
		},
		Hash: jointest.Hash,
		Username: func(name string) error {
			if strings.HasPrefix(name, "bad") {
				return errors.New("Use letters only.")
			}
			return nil
		},
		Secret: secret,
		Limits: func(context.Context) (join.Limits, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.limits, nil
		},
		Log: slog.New(slog.DiscardHandler),
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
		Notify: func(_ context.Context, r join.Request) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.notified = append(f.notified, r)
			return f.notifyErr
		},
	}
	for _, e := range edit {
		e(&cfg)
	}
	var err error
	if f.requests, err = join.New(cfg); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) setLimits(l join.Limits) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.limits = l
}

func (f *fixture) setMode(m join.Mode) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mode = m
}

func submission(name string) join.Submission {
	return join.Submission{Username: name, Password: goodPassword, Confirm: goodPassword, Message: "hi"}
}

func (f *fixture) submit(t *testing.T, name string) join.Request {
	t.Helper()
	r, err := f.requests.Submit(context.Background(), submission(name))
	if err != nil {
		t.Fatalf("Submit %s: %v", name, err)
	}
	return r
}
