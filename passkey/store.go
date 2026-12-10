// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"context"
	"errors"
	"time"
)

// ErrNotFound is returned by Store.Find when no passkey has the ID.
var ErrNotFound = errors.New("passkey: no such passkey")

// ErrDuplicate is returned by Store.Add when the credential ID is already
// saved for any member. Credential IDs must be unique across the app.
var ErrDuplicate = errors.New("passkey: that passkey is already saved")

// Credential is one saved passkey.
type Credential struct {
	// ID is the credential ID the authenticator chose, up to 1023 bytes.
	ID []byte
	// PublicKey is the COSE key exactly as the authenticator sent it.
	PublicKey []byte
	// SignCount is the last signature counter accepted.
	SignCount uint32
	// UserHandle is a random 32-byte value shared by one member's passkeys.
	// It is never derived from a username or email address.
	UserHandle []byte
	// Name is the member's label for the passkey, such as "Laptop".
	Name string
	// Created and LastUsed are in UTC. LastUsed is zero until first use.
	Created, LastUsed time.Time
}

// Store keeps passkeys in the app's database. Every method must be safe for
// concurrent use; passkeytest.Store checks the guarantees below.
type Store interface {
	// Credentials lists one member's passkeys, oldest first.
	Credentials(ctx context.Context, member int64) ([]Credential, error)
	// Find returns the passkey with the ID and its member, or ErrNotFound.
	Find(ctx context.Context, id []byte) (member int64, c Credential, err error)
	// Add saves a passkey, or returns ErrDuplicate if the ID is taken.
	Add(ctx context.Context, member int64, c Credential) error
	// RecordUse sets the counter to next and LastUsed to at, only while the
	// stored counter still equals previous. It reports whether it changed a
	// row, so two sign-ins racing with one counter value cannot both win.
	RecordUse(ctx context.Context, id []byte, previous, next uint32, at time.Time) (bool, error)
	// Remove deletes one of a member's passkeys. With keepLast it must
	// refuse, in the same statement or transaction, to delete the member's
	// only remaining passkey. It reports whether it deleted a row.
	Remove(ctx context.Context, member int64, id []byte, keepLast bool) (bool, error)
}

// RecoveryCodes keeps hashed one-time recovery codes for members who use a
// passkey as their second sign-in step. It is required only when the second
// step is turned on.
type RecoveryCodes interface {
	// ReplaceRecoveryCodes atomically swaps a member's codes for digests.
	ReplaceRecoveryCodes(ctx context.Context, member int64, digests []string) error
	// UseRecoveryCode deletes one matching digest and reports whether it did,
	// so a code works once even when two requests race.
	UseRecoveryCode(ctx context.Context, member int64, digest string) (bool, error)
	// RecoveryCodesLeft counts a member's unused codes.
	RecoveryCodesLeft(ctx context.Context, member int64) (int, error)
}
