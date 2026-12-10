// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Size limits for everything a browser sends. Real responses are far
// smaller; the limits only stop an oversized request from costing memory.
const (
	maxClientData    = 4 << 10
	maxAttestation   = 16 << 10
	maxAuthData      = 8 << 10
	maxSignature     = 1 << 10
	maxCredentialID  = 1023
	maxUserHandle    = 64
	userHandleLength = 32
	challengeLength  = 32
)

// Authenticator data flags from WebAuthn Level 3, section 6.1.
const (
	flagUP = 1 << 0
	flagUV = 1 << 2
	flagBE = 1 << 3
	flagBS = 1 << 4
	flagAT = 1 << 6
	flagED = 1 << 7
)

var errCeremony = errors.New("passkey: the response did not verify")

var b64 = base64.RawURLEncoding

// relyingParty holds what the browser and authenticator must agree on: the
// RP ID, which is the host name of the app's public URL, and its one origin.
type relyingParty struct {
	id, origin, name string
	idHash           [32]byte
}

// newRelyingParty derives the RP ID and origin from the app's configured
// public URL. WebAuthn needs a secure context, so it must be https with a
// host name, or http on localhost for development. Browsers refuse IP
// addresses as an RP ID.
func newRelyingParty(base, name string) (relyingParty, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return relyingParty{}, errors.New("passkey: the public URL must be an absolute http or https address")
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case u.Scheme == "https" && host != "" && net.ParseIP(host) == nil && strings.Contains(host, "."):
	case u.Scheme == "https" && host == "localhost":
	case u.Scheme == "http" && host == "localhost":
	default:
		return relyingParty{}, errors.New("passkey: the public URL must use https and a host name (or http://localhost)")
	}
	if strings.TrimSpace(name) == "" {
		return relyingParty{}, errors.New("passkey: the app name is required")
	}
	origin := u.Scheme + "://" + host
	if port := u.Port(); port != "" {
		origin += ":" + port
	}
	return relyingParty{id: host, origin: origin, name: name, idHash: sha256.Sum256([]byte(host))}, nil
}

type clientData struct {
	Type        string `json:"type"`
	Challenge   string `json:"challenge"`
	Origin      string `json:"origin"`
	CrossOrigin bool   `json:"crossOrigin"`
}

// parseClientData checks the browser's own statement of what it signed and
// returns the challenge it names, so the caller can redeem it.
func (rp relyingParty) parseClientData(raw []byte, ceremony string) ([]byte, error) {
	if len(raw) == 0 || len(raw) > maxClientData {
		return nil, errCeremony
	}
	var c clientData
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errCeremony
	}
	if c.Type != ceremony || c.Origin != rp.origin || c.CrossOrigin {
		return nil, errCeremony
	}
	challenge, err := b64.DecodeString(c.Challenge)
	if err != nil || len(challenge) != challengeLength {
		return nil, errCeremony
	}
	return challenge, nil
}

type authData struct {
	flags        byte
	signCount    uint32
	credentialID []byte
	publicKey    []byte
}

// parseAuthData reads authenticator data and checks the RP ID hash and the
// flags every ceremony needs. attested says whether attested credential data
// must be present (registration) or absent (sign-in).
func (rp relyingParty) parseAuthData(raw []byte, attested, requireUV bool) (authData, error) {
	if len(raw) < 37 || len(raw) > maxAuthData {
		return authData{}, errCeremony
	}
	if !bytes.Equal(raw[:32], rp.idHash[:]) {
		return authData{}, errCeremony
	}
	a := authData{flags: raw[32], signCount: binary.BigEndian.Uint32(raw[33:37])}
	if !flagsAccepted(a.flags, attested, requireUV) {
		return authData{}, errCeremony
	}
	rest := raw[37:]
	if attested {
		var err error
		if rest, err = a.attestedCredential(rest); err != nil {
			return authData{}, err
		}
	}
	if a.flags&flagED != 0 {
		ext, after, err := decodeCBOR(rest)
		if err != nil {
			return authData{}, errCeremony
		}
		if _, ok := ext.(map[any]any); !ok {
			return authData{}, errCeremony
		}
		rest = after
	}
	if len(rest) != 0 {
		return authData{}, errCeremony
	}
	return a, nil
}

// flagsAccepted requires user presence, verification when asked, a backup
// state only on a backup-eligible passkey, and attested credential data
// exactly when registering.
func flagsAccepted(flags byte, attested, requireUV bool) bool {
	if flags&flagUP == 0 || (requireUV && flags&flagUV == 0) {
		return false
	}
	if flags&flagBS != 0 && flags&flagBE == 0 {
		return false
	}
	return (flags&flagAT != 0) == attested
}

func (a *authData) attestedCredential(rest []byte) ([]byte, error) {
	// AAGUID (16 bytes) and a two-byte credential ID length.
	if len(rest) < 18 {
		return nil, errCeremony
	}
	size := int(binary.BigEndian.Uint16(rest[16:18]))
	rest = rest[18:]
	if size == 0 || size > maxCredentialID || len(rest) < size {
		return nil, errCeremony
	}
	a.credentialID = append([]byte(nil), rest[:size]...)
	rest = rest[size:]
	key, after, err := decodeCBOR(rest)
	if err != nil {
		return nil, errCeremony
	}
	m, ok := key.(map[any]any)
	if !ok {
		return nil, errCeremony
	}
	if _, err := keyFromMap(m); err != nil {
		return nil, err
	}
	a.publicKey = append([]byte(nil), rest[:len(rest)-len(after)]...)
	return after, nil
}

// registration is what the browser returns from navigator.credentials.create,
// with binary fields encoded as unpadded base64url.
type registration struct {
	ID       string `json:"id"`
	RawID    string `json:"rawId"`
	Type     string `json:"type"`
	Response struct {
		ClientDataJSON    string `json:"clientDataJSON"`
		AttestationObject string `json:"attestationObject"`
	} `json:"response"`
}

// assertion is what the browser returns from navigator.credentials.get.
type assertion struct {
	ID       string `json:"id"`
	RawID    string `json:"rawId"`
	Type     string `json:"type"`
	Response struct {
		ClientDataJSON    string `json:"clientDataJSON"`
		AuthenticatorData string `json:"authenticatorData"`
		Signature         string `json:"signature"`
		UserHandle        string `json:"userHandle"`
	} `json:"response"`
}

func decodeField(value string, limit int) ([]byte, error) {
	if len(value) == 0 || len(value) > b64.EncodedLen(limit) {
		return nil, errCeremony
	}
	raw, err := b64.DecodeString(value)
	if err != nil {
		return nil, errCeremony
	}
	return raw, nil
}

// credentialID checks that id and rawId agree and returns the raw bytes.
func credentialID(id, rawID string) ([]byte, error) {
	raw, err := decodeField(rawID, maxCredentialID)
	if err != nil || id != rawID {
		return nil, errCeremony
	}
	return raw, nil
}

type verifiedRegistration struct {
	challenge []byte
	clientRaw []byte
	auth      authData
}

// parseRegistration checks everything about a new credential that does not
// depend on the challenge store. The caller redeems the returned challenge
// before trusting the result.
func (rp relyingParty) parseRegistration(r registration) (verifiedRegistration, error) {
	if r.Type != "public-key" {
		return verifiedRegistration{}, errCeremony
	}
	id, err := credentialID(r.ID, r.RawID)
	if err != nil {
		return verifiedRegistration{}, err
	}
	clientRaw, err := decodeField(r.Response.ClientDataJSON, maxClientData)
	if err != nil {
		return verifiedRegistration{}, err
	}
	challenge, err := rp.parseClientData(clientRaw, "webauthn.create")
	if err != nil {
		return verifiedRegistration{}, err
	}
	attRaw, err := decodeField(r.Response.AttestationObject, maxAttestation)
	if err != nil {
		return verifiedRegistration{}, err
	}
	auth, err := rp.parseAttestation(attRaw)
	if err != nil {
		return verifiedRegistration{}, err
	}
	if !bytes.Equal(auth.credentialID, id) {
		return verifiedRegistration{}, errCeremony
	}
	return verifiedRegistration{challenge: challenge, clientRaw: clientRaw, auth: auth}, nil
}

// parseAttestation accepts only "none" attestation: this package does not
// judge authenticator makes, so it asks browsers not to reveal them.
func (rp relyingParty) parseAttestation(raw []byte) (authData, error) {
	v, err := decodeCBORExact(raw)
	if err != nil {
		return authData{}, errCeremony
	}
	m, ok := v.(map[any]any)
	if !ok || len(m) != 3 {
		return authData{}, errCeremony
	}
	format, _ := m["fmt"].(string)
	statement, okStatement := m["attStmt"].(map[any]any)
	data, okData := m["authData"].([]byte)
	if format != "none" || !okStatement || len(statement) != 0 || !okData {
		return authData{}, errCeremony
	}
	return rp.parseAuthData(data, true, false)
}

type parsedAssertion struct {
	id, userHandle, authRaw, clientRaw, signature []byte
	challenge                                     []byte
	auth                                          authData
}

// parseAssertion checks an assertion's shape, client data and authenticator
// data. The signature is checked against a stored key by verifySignature.
func (rp relyingParty) parseAssertion(a assertion, requireUV bool) (parsedAssertion, error) {
	if a.Type != "public-key" {
		return parsedAssertion{}, errCeremony
	}
	var p parsedAssertion
	var err error
	if p.id, err = credentialID(a.ID, a.RawID); err != nil {
		return parsedAssertion{}, err
	}
	if a.Response.UserHandle != "" {
		if p.userHandle, err = decodeField(a.Response.UserHandle, maxUserHandle); err != nil {
			return parsedAssertion{}, err
		}
	}
	if p.clientRaw, err = decodeField(a.Response.ClientDataJSON, maxClientData); err != nil {
		return parsedAssertion{}, err
	}
	if p.challenge, err = rp.parseClientData(p.clientRaw, "webauthn.get"); err != nil {
		return parsedAssertion{}, err
	}
	if p.authRaw, err = decodeField(a.Response.AuthenticatorData, maxAuthData); err != nil {
		return parsedAssertion{}, err
	}
	if p.auth, err = rp.parseAuthData(p.authRaw, false, requireUV); err != nil {
		return parsedAssertion{}, err
	}
	if p.signature, err = decodeField(a.Response.Signature, maxSignature); err != nil {
		return parsedAssertion{}, err
	}
	return p, nil
}

// verifySignature checks the assertion against the stored COSE key.
func (p parsedAssertion) verifySignature(stored []byte) error {
	key, err := parseCOSEKey(stored)
	if err != nil {
		return fmt.Errorf("passkey: stored public key: %w", err)
	}
	digest := sha256.Sum256(p.clientRaw)
	message := append(append([]byte(nil), p.authRaw...), digest[:]...)
	if !key.verify(message, p.signature) {
		return errCeremony
	}
	return nil
}

// counterAccepted applies the signature counter rule. Many authenticators,
// including synced passkeys, always send zero; that is accepted. Otherwise
// the counter must grow, and a counter that stays or goes back suggests the
// key was copied.
func counterAccepted(stored, presented uint32) bool {
	if stored == 0 && presented == 0 {
		return true
	}
	return presented > stored
}
