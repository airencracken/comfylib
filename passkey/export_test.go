// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import "time"

// Hooks into unexported parts for the external tests, which also use
// passkeytest and so cannot live in this package.

var DecodeCBOR = decodeCBOR

func SetClock(h *HTTP, now func() time.Time) { h.now = now }

func ParseCOSEKey(raw []byte) error {
	_, err := parseCOSEKey(raw)
	return err
}

func VerifyWithCOSE(raw, message, signature []byte) bool {
	key, err := parseCOSEKey(raw)
	return err == nil && key.verify(message, signature)
}

// CheckAttestation parses an attestation object for the RP of base.
func CheckAttestation(base string, raw []byte) error {
	rp, err := newRelyingParty(base, "Test")
	if err != nil {
		return err
	}
	_, err = rp.parseAttestation(raw)
	return err
}
