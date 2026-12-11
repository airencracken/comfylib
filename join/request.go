// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airencracken/comfylib/plaintext"
)

// Sizes and times every app shares.
const (
	// MaxMessage is the longest message to the owners, in runes after
	// cleaning.
	MaxMessage = 500
	// MaxUsername is the longest username comfylib passes to the app's own
	// rule, in bytes. Every app's rule is stricter.
	MaxUsername = 64
	// DefaultLimit is how many requests may wait at once before the form
	// says requests are paused.
	DefaultLimit = 50
	// Lifetime is how long a request waits for an answer. At Requested plus
	// Lifetime it has expired: it can no longer be approved, and Expire
	// deletes it.
	Lifetime = 30 * 24 * time.Hour
	// maxVia is the longest Via token.
	maxVia = 32
)

// Problem is a refusal a requester can act on. Its text is a plain sentence
// for the request form; callers compare with errors.Is.
type Problem string

func (p Problem) Error() string { return string(p) }

// The problems a request can meet. ErrTaken's text matches what
// registration already says, so the form reveals nothing more about which
// usernames exist.
const (
	// ErrTaken reports a username held by another account, pending or not.
	ErrTaken Problem = "That username is already taken."
	// ErrPaused reports that the limit of requests is already waiting.
	ErrPaused Problem = "Requests to join are paused for now. Please try again later."
	// ErrClosed reports a request while the app does not accept requests.
	ErrClosed Problem = "This site is not taking requests to join."
	// ErrMessage reports a message that is too long or not valid UTF-8.
	ErrMessage Problem = "Keep the message to 500 characters."
	// ErrMismatch reports a password and confirmation that differ.
	ErrMismatch Problem = "The passwords do not match."
	// ErrLimited reports too many requests from one client.
	ErrLimited Problem = "Too many requests from your network. Please try again later."
	// ErrUsernameShape reports a username comfylib refuses before the app's
	// own rule: empty, too long, or with spaces or invisible characters.
	ErrUsernameShape Problem = "Choose a username without spaces or invisible characters."
)

// Errors for the app rather than the requester.
var (
	// ErrNotFound reports no pending request with the key, including a
	// request that was approved, declined, withdrawn or has expired. A
	// decision on an ordinary member's id is ErrNotFound too.
	ErrNotFound = errors.New("join: no such request")
	// ErrPending is what an app's own credential check returns for a
	// pending account whose password was right, so its sign-in handler
	// calls Pages.SignedIn instead of making a session. Every other
	// credential check, such as an API key or a protocol password, refuses
	// the account outright.
	ErrPending = errors.New("join: this account is waiting for an owner's approval")
	// ErrConfig reports a Config that New refuses.
	ErrConfig = errors.New("join: incomplete configuration")
	// ErrDecision reports a decision form that is not well formed.
	ErrDecision = errors.New("join: malformed decision")
	// ErrMode reports a sign-up mode that ParseMode does not know.
	ErrMode = errors.New("join: sign-up mode must be open, requests, invite-only or closed")
)

// UsernameError carries the app's own reason for refusing a username. Its
// text is shown on the form as it is.
type UsernameError struct{ Err error }

func (e *UsernameError) Error() string { return e.Err.Error() }
func (e *UsernameError) Unwrap() error { return e.Err }

// State is an account's place in joining.
type State string

// The states an account can be in.
const (
	// Member is an ordinary account: approved, invited or made any other way.
	Member State = "member"
	// Pending is an account waiting for an owner's answer.
	Pending State = "pending"
)

// Identity is a provider identity a request was made with, when the app
// creates accounts on a provider's first sign-in, as Imvault's instance OIDC
// does. The zero Identity means a password request.
type Identity struct {
	Issuer, Subject string
}

// IsZero reports whether no identity is set.
func (i Identity) IsZero() bool { return i.Issuer == "" && i.Subject == "" }

// NonceLength is the length of a request's nonce: 128 random bits in
// lowercase hexadecimal.
const NonceLength = 32

// Key names one request: the account's id and the request's random nonce.
// Row ids can repeat, as SQLite reuses the highest id after a delete, and
// so can request times within one second, so a decision or a waiting ticket
// carries the nonce, and can never act on a later account that took the
// same id.
type Key struct {
	ID    int64
	Nonce string
}

// NewNonce returns a fresh request nonce.
func NewNonce() string {
	raw := make([]byte, NonceLength/2)
	_, _ = rand.Read(raw) // crypto/rand.Read never fails
	return hex.EncodeToString(raw)
}

// ValidNonce reports whether s has a nonce's shape.
func ValidNonce(s string) bool {
	return len(s) == NonceLength && strings.Trim(s, "0123456789abcdef") == ""
}

// Request is a pending account, or an account that joined by request, as a
// Store returns it.
type Request struct {
	// ID is the account's id in the app's users table.
	ID int64
	// Username is the account's username.
	Username string
	// Message is the requester's message, already cleaned by Clean.
	Message string
	// Via names what the requester came through: the app's own short token,
	// such as "form", "board" or "provider".
	Via string
	// Requested is when the request was made: UTC and whole seconds. It is
	// zero for a member who did not join by request.
	Requested time.Time
	// Nonce is the request's random nonce, empty for a Member.
	Nonce string
	// State is Pending, or Member once approved.
	State State
	// Approved is when an owner approved the request, and Approver who did:
	// the owner's account id, or zero once that account is gone. Both are
	// zero for a pending account and for a member who did not join by
	// request.
	Approved time.Time
	Approver int64
}

// JoinedByRequest reports whether a member's account began as an approved
// request.
func (r Request) JoinedByRequest() bool { return r.State == Member && !r.Approved.IsZero() }

// Key returns the request's key.
func (r Request) Key() Key { return Key{ID: r.ID, Nonce: r.Nonce} }

// Expires returns the instant the request expires.
func (r Request) Expires() time.Time { return r.Requested.Add(Lifetime) }

// Live reports whether the request is pending and has not expired at now.
func (r Request) Live(now time.Time) bool { return r.State == Pending && now.Before(r.Expires()) }

// NewAccount is a pending account for Store.Create to make.
type NewAccount struct {
	Username string
	// PasswordHash is the app's own hash. It is empty for a request made
	// through a provider: the store must then make an account that cannot
	// sign in with any password, as the app already does for provider
	// accounts.
	PasswordHash string
	Message      string
	Via          string
	// Requested is UTC and whole seconds.
	Requested time.Time
	// Nonce is the request's nonce, made by NewNonce. The store keeps it
	// with the account until approval.
	Nonce string
	// Identity, when set, is linked to the account in the same transaction.
	Identity Identity
}

// Store keeps pending accounts on the app's users table. Every method must
// be safe for concurrent use. jointest.CheckStore checks each promise below.
//
// A request is live while it is pending and its Requested is after since,
// where since is now minus Lifetime.
type Store interface {
	// Create makes a pending account with the role of an ordinary member.
	// In one transaction it must refuse with ErrTaken when any account
	// holds the username (by the app's usual comparison, such as NOCASE),
	// and with ErrPaused when limit live requests already wait, counting
	// requests whose Requested is after account.Requested minus Lifetime.
	// Concurrent creates can never pass the limit or share a username.
	Create(ctx context.Context, account NewAccount, limit int) (Request, error)
	// Lookup returns the account with the id: a pending one with every
	// field, including its nonce; a member who joined by request with every
	// field but the nonce, including Approved and Approver; or another member
	// with ID, Username and State Member alone. It returns ErrNotFound when
	// no account has the id.
	Lookup(ctx context.Context, id int64) (Request, error)
	// List returns the pending requests requested after since, oldest
	// first (by Requested, then by ID).
	List(ctx context.Context, since time.Time) ([]Request, error)
	// Count counts the pending requests requested after since.
	Count(ctx context.Context, since time.Time) (int, error)
	// Approve makes the pending account with the key an ordinary member, in
	// one statement, only while it is pending, its nonce equals key.Nonce
	// and its Requested is after since. It records approver and at, keeps
	// the message, the request time and Via as the account's record, and
	// clears the nonce. It never grants an owner or administrator role. It
	// reports whether it changed a row.
	Approve(ctx context.Context, key Key, approver int64, at, since time.Time) (bool, error)
	// Remove deletes the account with the key only while it is pending and
	// its nonce equals key.Nonce, so it can never delete an ordinary member
	// or a later account that took the same id. It reports whether it
	// deleted a row.
	Remove(ctx context.Context, key Key) (bool, error)
	// Expire deletes every pending account whose Requested is not after
	// before, and reports how many.
	Expire(ctx context.Context, before time.Time) (int, error)
}

// Mode is who may make an account on the web.
type Mode string

// The sign-up modes. An app offers the subset that fits it.
const (
	// ModeOpen lets anybody register at once.
	ModeOpen Mode = "open"
	// ModeRequests lets anybody ask; an owner approves each account.
	ModeRequests Mode = "requests"
	// ModeInviteOnly lets only people with an invitation register.
	ModeInviteOnly Mode = "invite-only"
	// ModeClosed lets nobody register on the web, not even with an
	// invitation.
	ModeClosed Mode = "closed"
)

var modeLabels = map[Mode]string{
	ModeOpen:       "Anyone can join",
	ModeRequests:   "Anyone can ask to join; an owner approves each account",
	ModeInviteOnly: "Only people with an invitation can join",
	ModeClosed:     "Nobody can join, not even with an invitation",
}

// Modes returns every mode, most open first.
func Modes() []Mode { return []Mode{ModeOpen, ModeRequests, ModeInviteOnly, ModeClosed} }

// Label describes the mode for a settings page.
func (m Mode) Label() string { return modeLabels[m] }

// AcceptsRequests reports whether people without an invitation may ask to
// join.
func (m Mode) AcceptsRequests() bool { return m == ModeRequests }

// AdmitsInvitations reports whether a valid invitation makes an account, at
// once and without approval. Every mode admits invitations except
// ModeClosed, in which nobody makes an account on the web.
func (m Mode) AdmitsInvitations() bool {
	return m == ModeOpen || m == ModeRequests || m == ModeInviteOnly
}

// Valid reports whether m is one of the modes.
func (m Mode) Valid() bool { _, ok := modeLabels[m]; return ok }

// ParseMode reads a mode setting. Surrounding spaces and ASCII case are
// ignored; blank means fallback. Only the modes in allowed are accepted, or
// every mode when allowed is empty, so an app that never offers ModeOpen can
// refuse it.
func ParseMode(raw string, fallback Mode, allowed ...Mode) (Mode, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		value = string(fallback)
	}
	if len(value) > len(ModeInviteOnly) {
		return "", ErrMode
	}
	mode := Mode(strings.ToLower(value))
	if !mode.Valid() {
		return "", ErrMode
	}
	if len(allowed) == 0 {
		return mode, nil
	}
	for _, a := range allowed {
		if a == mode {
			return mode, nil
		}
	}
	return "", ErrMode
}

// Clean returns the message as it is stored and shown: without
// bidirectional embedding, override, isolate and mark characters, because
// the text comes from a stranger and is shown to owners beside controls
// that matter, and then cleaned by plaintext.Note. It returns ErrMessage for text that is not valid UTF-8 or
// longer than MaxMessage.
func Clean(message string) (string, error) {
	if !utf8.ValidString(message) {
		return "", ErrMessage
	}
	note, err := plaintext.Note(strings.Map(func(r rune) rune {
		if bidi(r) {
			return -1
		}
		return r
	}, message), MaxMessage)
	if err != nil {
		return "", ErrMessage
	}
	return note, nil
}

func bidi(r rune) bool {
	return (r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') || r == '\u200e' || r == '\u200f' || r == '\u061c'
}

// baseUsername applies the checks every app shares before its own rule:
// valid UTF-8, 1 to MaxUsername bytes, and no spaces, control, format or
// bidirectional characters. Its error is shown on the form.
func baseUsername(name string) error {
	if name == "" || len(name) > MaxUsername || !utf8.ValidString(name) ||
		strings.ContainsFunc(name, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || bidi(r) || r == utf8.RuneError
		}) {
		return ErrUsernameShape
	}
	return nil
}

// ValidVia reports whether a Via token is 1 to 32 characters of a to z, 0 to
// 9 and hyphen.
func ValidVia(via string) bool {
	return via != "" && len(via) <= maxVia && strings.Trim(via, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

// stamp returns t as UTC whole seconds.
func stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Second) }
