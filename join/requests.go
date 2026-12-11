// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/airencracken/comfylib/password"
)

// Config connects the package to an app.
type Config struct {
	// Store keeps pending accounts. Required.
	Store Store
	// Mode reports the app's current sign-up mode. Requests are accepted
	// only in ModeRequests. An app that decides per place, such as a
	// board, reports the mode that applies to new accounts. Required.
	Mode func(ctx context.Context) (Mode, error)
	// Hash hashes a password the way the app's other accounts are hashed.
	// Required.
	Hash func(password string) (string, error)
	// Username applies the app's username rule, the same as registration,
	// and returns an error whose text the form shows. Required.
	Username func(username string) error
	// Secret signs waiting tickets. At least 32 bytes, from the app's key
	// file; keep it stable across restarts. Required.
	Secret []byte
	// Limits reports the owner's current limits, read on every request so
	// a change takes effect at once. Nil means DefaultLimits. An error is a
	// server error; limits outside their bounds are logged and the defaults
	// apply.
	Limits func(ctx context.Context) (Limits, error)
	// Taken is the text the form shows for a username that is taken. Use
	// the app's registration wording, so the form reveals nothing
	// registration does not; blank means ErrTaken's text.
	Taken string
	// Notify, when set, is called after each new request, for example to
	// email the owners with OwnerMail. Its error is logged, never shown to
	// the requester, and the request stands.
	Notify func(ctx context.Context, request Request) error
	// Log records errors; nil means slog.Default.
	Log *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// Requests takes, lists and answers an app's requests to join. It is safe for
// concurrent use.
type Requests struct {
	cfg Config
}

// New checks cfg and returns Requests for it.
func New(cfg Config) (*Requests, error) {
	if cfg.Store == nil || cfg.Mode == nil || cfg.Hash == nil || cfg.Username == nil || len(cfg.Secret) < 32 {
		return nil, ErrConfig
	}
	if cfg.Limits == nil {
		cfg.Limits = func(context.Context) (Limits, error) { return DefaultLimits(), nil }
	}
	if cfg.Taken == "" {
		cfg.Taken = string(ErrTaken)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	cfg.Secret = append([]byte(nil), cfg.Secret...)
	return &Requests{cfg: cfg}, nil
}

func (q *Requests) now() time.Time   { return stamp(q.cfg.Now()) }
func (q *Requests) since() time.Time { return q.now().Add(-Lifetime) }

// Open reports whether the app accepts requests now.
func (q *Requests) Open(ctx context.Context) (bool, error) {
	mode, err := q.cfg.Mode(ctx)
	if err != nil {
		return false, fmt.Errorf("join: read the sign-up mode: %w", err)
	}
	return mode == ModeRequests, nil
}

// Limits returns the owner's current limits, or the defaults when the app
// reports limits outside their bounds.
func (q *Requests) Limits(ctx context.Context) (Limits, error) {
	l, err := q.cfg.Limits(ctx)
	if err != nil {
		return Limits{}, fmt.Errorf("join: read the limits: %w", err)
	}
	if !l.Valid() {
		q.cfg.Log.Error("join: limits outside their bounds; using the defaults", "waiting", l.Waiting, "per_hour", l.PerHour)
		return DefaultLimits(), nil
	}
	return l, nil
}

// Paused reports whether the owner's limit of live requests already wait.
func (q *Requests) Paused(ctx context.Context) (bool, error) {
	l, err := q.Limits(ctx)
	if err != nil {
		return false, err
	}
	return q.paused(ctx, l)
}

func (q *Requests) paused(ctx context.Context, l Limits) (bool, error) {
	n, err := q.cfg.Store.Count(ctx, q.since())
	return n >= l.Waiting, err
}

// room returns the limits, or ErrPaused when the queue is full.
func (q *Requests) room(ctx context.Context) (Limits, error) {
	limits, err := q.Limits(ctx)
	if err != nil {
		return Limits{}, err
	}
	paused, err := q.paused(ctx, limits)
	if err != nil {
		return Limits{}, err
	}
	if paused {
		return Limits{}, ErrPaused
	}
	return limits, nil
}

// Text returns what a form shows for a Problem: its own text, or the app's
// wording for a taken username.
func (q *Requests) Text(err error) string {
	if errors.Is(err, ErrTaken) {
		return q.cfg.Taken
	}
	return err.Error()
}

// Submission is what somebody asking to join sends.
type Submission struct {
	Username string
	// Password and Confirm are required for a password request and must
	// be empty with an Identity.
	Password, Confirm string
	// Message is the note to the owners; it may be empty.
	Message string
	// Via is the app's token for where the request came from; blank means
	// "form", or "provider" with an Identity.
	Via string
	// Identity is set when a provider's first sign-in makes the request.
	Identity Identity
}

// Submit makes a pending account. It returns ErrClosed outside
// ModeRequests, ErrMessage, ErrMismatch, a password.RuleError, ErrUsernameShape or a
// *UsernameError for a bad form, ErrPaused when the queue is full and
// ErrTaken when the username is held. The checks run in that order, so a
// closed or paused form reveals nothing about which usernames exist.
func (q *Requests) Submit(ctx context.Context, s Submission) (Request, error) {
	account, limits, err := q.prepare(ctx, s)
	if err != nil {
		return Request{}, err
	}
	request, err := q.cfg.Store.Create(ctx, account, limits.Waiting)
	if err != nil {
		return Request{}, err
	}
	if q.cfg.Notify != nil {
		if err := q.cfg.Notify(ctx, request); err != nil {
			q.cfg.Log.Error("join: notify owners", "error", err)
		}
	}
	return request, nil
}

func (q *Requests) prepare(ctx context.Context, s Submission) (NewAccount, Limits, error) {
	open, err := q.Open(ctx)
	if err != nil {
		return NewAccount{}, Limits{}, err
	}
	if !open {
		return NewAccount{}, Limits{}, ErrClosed
	}
	message, err := Clean(s.Message)
	if err != nil {
		return NewAccount{}, Limits{}, err
	}
	via, err := viaOf(s)
	if err != nil {
		return NewAccount{}, Limits{}, err
	}
	if err := q.credentials(s); err != nil {
		return NewAccount{}, Limits{}, err
	}
	if err := baseUsername(s.Username); err != nil {
		return NewAccount{}, Limits{}, err
	}
	if err := q.cfg.Username(s.Username); err != nil {
		return NewAccount{}, Limits{}, &UsernameError{Err: err}
	}
	limits, err := q.room(ctx)
	if err != nil {
		return NewAccount{}, Limits{}, err
	}
	account := NewAccount{Username: s.Username, Message: message, Via: via, Requested: q.now(), Nonce: NewNonce(), Identity: s.Identity}
	if s.Identity.IsZero() {
		if account.PasswordHash, err = q.cfg.Hash(s.Password); err != nil {
			return NewAccount{}, Limits{}, fmt.Errorf("join: hash the password: %w", err)
		}
		if account.PasswordHash == "" {
			return NewAccount{}, Limits{}, fmt.Errorf("join: the password hash is empty: %w", ErrConfig)
		}
	}
	return account, limits, nil
}

// viaOf returns the submission's Via, or its default.
func viaOf(s Submission) (string, error) {
	switch {
	case s.Via == "" && s.Identity.IsZero():
		return "form", nil
	case s.Via == "":
		return "provider", nil
	case !ValidVia(s.Via):
		return "", fmt.Errorf("join: via %q: %w", s.Via, ErrConfig)
	}
	return s.Via, nil
}

// credentials checks the password, or that a provider request carries none.
func (q *Requests) credentials(s Submission) error {
	if !s.Identity.IsZero() {
		if s.Password != "" || s.Confirm != "" || s.Identity.Issuer == "" || s.Identity.Subject == "" {
			return fmt.Errorf("join: a provider request carries a whole identity and no password: %w", ErrConfig)
		}
		return nil
	}
	if err := password.Validate(s.Password); err != nil {
		return err
	}
	if s.Password != s.Confirm {
		return ErrMismatch
	}
	return nil
}

// List returns the live requests, oldest first.
func (q *Requests) List(ctx context.Context) ([]Request, error) {
	return q.cfg.Store.List(ctx, q.since())
}

// Count counts the live requests, for the owners' badge.
func (q *Requests) Count(ctx context.Context) (int, error) {
	return q.cfg.Store.Count(ctx, q.since())
}

// Approve makes a live request an ordinary member, recording approver, the
// owner's account id, and the time. The account keeps its message and
// request time as a record of how it joined. A request that is gone,
// expired, already answered, or a key that names an ordinary member returns
// ErrNotFound and changes nothing.
func (q *Requests) Approve(ctx context.Context, key Key, approver int64) error {
	if approver <= 0 {
		return fmt.Errorf("join: an approval needs the approving owner's id: %w", ErrConfig)
	}
	if !validKey(key) || approver == key.ID {
		return ErrNotFound
	}
	ok, err := q.cfg.Store.Approve(ctx, key, approver, q.now(), q.since())
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// Decline deletes a pending account, which frees its username. It returns
// ErrNotFound for anything but a pending account with the key. An expired
// request that Expire has not yet deleted can still be declined.
func (q *Requests) Decline(ctx context.Context, key Key) error {
	if !validKey(key) {
		return ErrNotFound
	}
	ok, err := q.cfg.Store.Remove(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

// Withdraw is Decline on the requester's behalf.
func (q *Requests) Withdraw(ctx context.Context, key Key) error { return q.Decline(ctx, key) }

// Expire deletes every expired request and reports how many. Run it on a
// timer, such as hourly; expired requests are already left out of List,
// Count and the cap, and cannot be approved, before it runs.
func (q *Requests) Expire(ctx context.Context) (int, error) {
	return q.cfg.Store.Expire(ctx, q.since())
}

// Decide applies an owner's decision from the queue form. owner is the
// deciding owner's account id. The app checks that the actor is an owner and
// checks CSRF first.
func (q *Requests) Decide(ctx context.Context, d Decision, owner int64) error {
	switch d.Action {
	case Approve:
		return q.Approve(ctx, d.Key, owner)
	case Decline:
		return q.Decline(ctx, d.Key)
	}
	return ErrDecision
}

// Lookup returns the account with the id, as the Store does.
func (q *Requests) Lookup(ctx context.Context, id int64) (Request, error) {
	if id <= 0 {
		return Request{}, ErrNotFound
	}
	return q.cfg.Store.Lookup(ctx, id)
}

func validKey(k Key) bool { return k.ID > 0 && ValidNonce(k.Nonce) }

// IsProblem reports whether err is one the request form shows the requester
// as it is, rather than a server error.
func IsProblem(err error) bool {
	var problem Problem
	var rule password.RuleError
	var name *UsernameError
	return errors.As(err, &problem) || errors.As(err, &rule) || errors.As(err, &name)
}
