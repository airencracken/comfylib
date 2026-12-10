// SPDX-License-Identifier: AGPL-3.0-or-later

// Package passkeytest helps an app test its passkey wiring: a software
// authenticator that answers the browser script's options the way a real
// one does, an in-memory store, and contract checks for an app's own store.
package passkeytest

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
)

// COSE algorithms the authenticator can use.
const (
	ES256 = -7
	EdDSA = -8
	RS256 = -257
)

var b64 = base64.RawURLEncoding

// Authenticator is a software passkey for tests. It is not safe for
// concurrent use.
type Authenticator struct {
	// Origin is what the browser reports as the page's origin.
	Origin string
	// Algorithm is the key type for new passkeys; zero means ES256.
	Algorithm int
	// UserVerified sets the flag that says a PIN or biometric was checked.
	UserVerified bool
	// CounterStep is added to a passkey's counter on every use. Zero keeps
	// the counter at zero, as many synced passkeys do.
	CounterStep uint32
	// Edit, when set, may change the client data and authenticator data just
	// before they are signed, to test how a server refuses bad responses.
	Edit func(clientData, authData []byte) ([]byte, []byte)

	credentials []*softCredential
}

type softCredential struct {
	id, handle []byte
	rpID       string
	signer     crypto.Signer
	alg        int
	counter    uint32
}

// NewAuthenticator returns an authenticator for pages served from origin.
func NewAuthenticator(origin string) *Authenticator {
	return &Authenticator{Origin: origin, UserVerified: true}
}

// Count reports how many passkeys the authenticator holds.
func (a *Authenticator) Count() int { return len(a.credentials) }

// SetCounter changes the stored counter of the newest passkey, as a copied
// key that has fallen behind would present.
func (a *Authenticator) SetCounter(counter uint32) {
	if len(a.credentials) > 0 {
		a.credentials[len(a.credentials)-1].counter = counter
	}
}

// Clone returns an authenticator holding copies of the same passkeys.
func (a *Authenticator) Clone() *Authenticator {
	c := *a
	c.credentials = nil
	for _, cred := range a.credentials {
		copied := *cred
		c.credentials = append(c.credentials, &copied)
	}
	return &c
}

type creation struct {
	Challenge string `json:"challenge"`
	RP        struct {
		ID string `json:"id"`
	} `json:"rp"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	Params []struct {
		Alg int `json:"alg"`
	} `json:"pubKeyCredParams"`
	Exclude []struct {
		ID string `json:"id"`
	} `json:"excludeCredentials"`
}

// Create answers creation options, the publicKey member of the options
// response, with the JSON the browser script posts back.
func (a *Authenticator) Create(options []byte) ([]byte, error) {
	var o creation
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, err
	}
	for _, ex := range o.Exclude {
		if a.find(ex.ID, o.RP.ID) != nil {
			return nil, errors.New("passkeytest: this authenticator is already registered")
		}
	}
	alg := a.Algorithm
	if alg == 0 {
		alg = ES256
	}
	if !offered(o.Params, alg) {
		return nil, errors.New("passkeytest: algorithm not offered")
	}
	handle, err := b64.DecodeString(o.User.ID)
	if err != nil {
		return nil, err
	}
	cred, err := newCredential(alg, o.RP.ID, handle)
	if err != nil {
		return nil, err
	}
	cose, err := coseKey(cred)
	if err != nil {
		return nil, err
	}
	attested := make([]byte, 16, 18+len(cred.id)+len(cose))
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(cred.id))) // #nosec G115 -- IDs are 16 bytes.
	attested = append(append(attested, cred.id...), cose...)
	clientData, authData := a.data("webauthn.create", o.Challenge, cred, 0x40, attested)
	attestation := encode(map[any]any{"fmt": "none", "attStmt": map[any]any{}, "authData": authData})
	a.credentials = append(a.credentials, cred)
	id := b64.EncodeToString(cred.id)
	return json.Marshal(map[string]any{"id": id, "rawId": id, "type": "public-key", "response": map[string]string{
		"clientDataJSON": b64.EncodeToString(clientData), "attestationObject": b64.EncodeToString(attestation)}})
}

func offered(params []struct {
	Alg int `json:"alg"`
}, alg int) bool {
	for _, p := range params {
		if p.Alg == alg {
			return true
		}
	}
	return false
}

type request struct {
	Challenge string `json:"challenge"`
	RPID      string `json:"rpId"`
	Allow     []struct {
		ID string `json:"id"`
	} `json:"allowCredentials"`
}

// Get answers request options with an assertion. With an empty allow list
// it uses its newest passkey for the RP ID, as a discoverable passkey would.
func (a *Authenticator) Get(options []byte) ([]byte, error) {
	var o request
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, err
	}
	var cred *softCredential
	for _, allowed := range o.Allow {
		if cred = a.find(allowed.ID, o.RPID); cred != nil {
			break
		}
	}
	if len(o.Allow) == 0 {
		for _, c := range a.credentials {
			if c.rpID == o.RPID {
				cred = c
			}
		}
	}
	if cred == nil {
		return nil, errors.New("passkeytest: no matching passkey")
	}
	cred.counter += a.CounterStep
	clientData, authData := a.data("webauthn.get", o.Challenge, cred, 0, nil)
	digest := sha256.Sum256(clientData)
	signature, err := sign(cred, append(append([]byte(nil), authData...), digest[:]...))
	if err != nil {
		return nil, err
	}
	id := b64.EncodeToString(cred.id)
	return json.Marshal(map[string]any{"id": id, "rawId": id, "type": "public-key", "response": map[string]string{
		"clientDataJSON": b64.EncodeToString(clientData), "authenticatorData": b64.EncodeToString(authData),
		"signature": b64.EncodeToString(signature), "userHandle": b64.EncodeToString(cred.handle)}})
}

func (a *Authenticator) find(id, rpID string) *softCredential {
	for _, c := range a.credentials {
		if b64.EncodeToString(c.id) == id && c.rpID == rpID {
			return c
		}
	}
	return nil
}

func (a *Authenticator) data(kind, challenge string, cred *softCredential, extra byte, attested []byte) ([]byte, []byte) {
	clientData, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": a.Origin, "crossOrigin": false})
	hash := sha256.Sum256([]byte(cred.rpID))
	flags := byte(0x01) | extra
	if a.UserVerified {
		flags |= 0x04
	}
	authData := append(hash[:], flags)
	authData = binary.BigEndian.AppendUint32(authData, cred.counter)
	authData = append(authData, attested...)
	if a.Edit != nil {
		clientData, authData = a.Edit(clientData, authData)
	}
	return clientData, authData
}

func newCredential(alg int, rpID string, handle []byte) (*softCredential, error) {
	c := &softCredential{id: make([]byte, 16), rpID: rpID, handle: handle, alg: alg}
	if _, err := rand.Read(c.id); err != nil {
		return nil, err
	}
	var err error
	switch alg {
	case ES256:
		c.signer, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	case EdDSA:
		_, c.signer, err = ed25519.GenerateKey(rand.Reader)
	case RS256:
		c.signer, err = rsa.GenerateKey(rand.Reader, 2048)
	default:
		err = fmt.Errorf("passkeytest: unsupported algorithm %d", alg)
	}
	return c, err
}

func coseKey(c *softCredential) ([]byte, error) {
	switch key := c.signer.Public().(type) {
	case *ecdsa.PublicKey:
		raw, err := key.Bytes()
		if err != nil {
			return nil, err
		}
		return encode(map[any]any{1: 2, 3: ES256, -1: 1, -2: raw[1:33], -3: raw[33:65]}), nil
	case ed25519.PublicKey:
		return encode(map[any]any{1: 1, 3: EdDSA, -1: 6, -2: []byte(key)}), nil
	case *rsa.PublicKey:
		return encode(map[any]any{1: 3, 3: RS256, -1: key.N.Bytes(), -2: big.NewInt(int64(key.E)).Bytes()}), nil
	default:
		return nil, errors.New("passkeytest: unknown key")
	}
}

func sign(c *softCredential, message []byte) ([]byte, error) {
	switch c.alg {
	case EdDSA:
		return c.signer.Sign(rand.Reader, message, crypto.Hash(0))
	default:
		digest := sha256.Sum256(message)
		return c.signer.Sign(rand.Reader, digest[:], crypto.SHA256)
	}
}
