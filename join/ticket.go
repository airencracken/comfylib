// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"time"
)

// TicketLifetime is how long a waiting ticket works. After it the requester
// signs in again to see the waiting page.
const TicketLifetime = 24 * time.Hour

const (
	ticketPurpose = "comfy-join-ticket-v1"
	ticketPayload = 24
	ticketBytes   = ticketPayload + sha256.Size
	// TicketLength is the length of an encoded ticket.
	TicketLength = (ticketBytes*8 + 5) / 6
)

// errTicket is the one answer for every ticket that does not work.
var errTicket = errors.New("join: ticket does not work")

// Ticket is what a waiting ticket proves: which request, until when.
type Ticket struct {
	Key     Key
	Expires time.Time
}

// mintTicket signs a ticket for key that works until expires.
func mintTicket(secret []byte, key Key, expires time.Time) string {
	raw := make([]byte, ticketPayload, ticketBytes)
	binary.BigEndian.PutUint64(raw[0:8], uint64(key.ID))                // #nosec G115 -- ids are positive.
	binary.BigEndian.PutUint64(raw[8:16], uint64(key.Requested.Unix())) // #nosec G115 -- times after 1970.
	binary.BigEndian.PutUint64(raw[16:24], uint64(expires.Unix()))      // #nosec G115 -- times after 1970.
	raw = append(raw, ticketMAC(secret, raw)...)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func ticketMAC(secret, payload []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(ticketPurpose))
	mac.Write(payload)
	return mac.Sum(nil)
}

// ParseTicket checks a presented ticket's shape, signature and expiry at now.
// Every failure returns the same error, and nothing is decoded before the
// length is checked.
func ParseTicket(secret []byte, presented string, now time.Time) (Ticket, error) {
	if len(secret) < 32 || len(presented) != TicketLength {
		return Ticket{}, errTicket
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(presented)
	if err != nil || len(raw) != ticketBytes {
		return Ticket{}, errTicket
	}
	if !hmac.Equal(raw[ticketPayload:], ticketMAC(secret, raw[:ticketPayload])) {
		return Ticket{}, errTicket
	}
	id := binary.BigEndian.Uint64(raw[0:8])
	requested := binary.BigEndian.Uint64(raw[8:16])
	expires := binary.BigEndian.Uint64(raw[16:24])
	const maxUnix = 1 << 40 // far beyond any real date, and safe to convert.
	if id == 0 || id > 1<<62 || requested == 0 || requested > maxUnix || expires > maxUnix {
		return Ticket{}, errTicket
	}
	t := Ticket{
		Key:     Key{ID: int64(id), Requested: time.Unix(int64(requested), 0).UTC()}, // #nosec G115 -- bounded above.
		Expires: time.Unix(int64(expires), 0).UTC(),                                  // #nosec G115 -- bounded above.
	}
	if !now.Before(t.Expires) {
		return Ticket{}, errTicket
	}
	return t, nil
}
