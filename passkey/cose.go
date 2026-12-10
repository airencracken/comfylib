// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"math/big"
)

// COSE algorithm identifiers this package accepts, in the order a browser is
// asked to prefer them.
const (
	algEdDSA = -8
	algES256 = -7
	algRS256 = -257
)

const (
	coseKty    = 1
	coseAlg    = 3
	coseCrv    = -1
	coseX      = -2
	coseY      = -3
	coseRSAN   = -1
	coseRSAE   = -2
	ktyOKP     = 1
	ktyEC2     = 2
	ktyRSA     = 3
	crvP256    = 1
	crvEd25519 = 6

	minRSABits = 2048
	maxRSABits = 8192
)

var errKey = errors.New("passkey: unsupported or malformed public key")

type publicKey struct {
	alg int64
	ec  *ecdsa.PublicKey
	ed  ed25519.PublicKey
	rsa *rsa.PublicKey
}

func coseInt(m map[any]any, label int64) (int64, bool) {
	v, ok := m[label].(int64)
	return v, ok
}

func coseBytes(m map[any]any, label int64) ([]byte, bool) {
	v, ok := m[label].([]byte)
	return v, ok
}

// parseCOSEKey reads a COSE_Key that must fill raw.
func parseCOSEKey(raw []byte) (publicKey, error) {
	v, err := decodeCBORExact(raw)
	if err != nil {
		return publicKey{}, errKey
	}
	m, ok := v.(map[any]any)
	if !ok {
		return publicKey{}, errKey
	}
	return keyFromMap(m)
}

func keyFromMap(m map[any]any) (publicKey, error) {
	kty, ok1 := coseInt(m, coseKty)
	alg, ok2 := coseInt(m, coseAlg)
	if !ok1 || !ok2 {
		return publicKey{}, errKey
	}
	switch {
	case kty == ktyEC2 && alg == algES256:
		return ec2Key(m)
	case kty == ktyOKP && alg == algEdDSA:
		return okpKey(m)
	case kty == ktyRSA && alg == algRS256:
		return rsaKey(m)
	default:
		return publicKey{}, errKey
	}
}

func ec2Key(m map[any]any) (publicKey, error) {
	crv, ok := coseInt(m, coseCrv)
	x, okX := coseBytes(m, coseX)
	y, okY := coseBytes(m, coseY)
	if !ok || crv != crvP256 || !okX || !okY || len(x) != 32 || len(y) != 32 {
		return publicKey{}, errKey
	}
	point := append(append([]byte{4}, x...), y...)
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	if err != nil {
		return publicKey{}, errKey
	}
	return publicKey{alg: algES256, ec: key}, nil
}

func okpKey(m map[any]any) (publicKey, error) {
	crv, ok := coseInt(m, coseCrv)
	x, okX := coseBytes(m, coseX)
	if !ok || crv != crvEd25519 || !okX || len(x) != ed25519.PublicKeySize {
		return publicKey{}, errKey
	}
	if _, hasY := m[int64(coseY)]; hasY {
		return publicKey{}, errKey
	}
	return publicKey{alg: algEdDSA, ed: ed25519.PublicKey(x)}, nil
}

func rsaKey(m map[any]any) (publicKey, error) {
	n, okN := coseBytes(m, coseRSAN)
	e, okE := coseBytes(m, coseRSAE)
	if !okN || !okE || len(n) == 0 || n[0] == 0 || len(e) == 0 || len(e) > 4 || e[0] == 0 {
		return publicKey{}, errKey
	}
	modulus := new(big.Int).SetBytes(n)
	if bits := modulus.BitLen(); bits < minRSABits || bits > maxRSABits {
		return publicKey{}, errKey
	}
	var exponent int
	for _, b := range e {
		exponent = exponent<<8 | int(b)
	}
	if exponent < 3 || exponent%2 == 0 {
		return publicKey{}, errKey
	}
	return publicKey{alg: algRS256, rsa: &rsa.PublicKey{N: modulus, E: exponent}}, nil
}

// verify checks a WebAuthn assertion signature over message, which is the
// authenticator data followed by the SHA-256 of the client data.
func (k publicKey) verify(message, signature []byte) bool {
	switch k.alg {
	case algES256:
		digest := sha256.Sum256(message)
		return ecdsa.VerifyASN1(k.ec, digest[:], signature)
	case algEdDSA:
		return len(signature) == ed25519.SignatureSize && ed25519.Verify(k.ed, message, signature)
	case algRS256:
		digest := sha256.Sum256(message)
		return rsa.VerifyPKCS1v15(k.rsa, crypto.SHA256, digest[:], signature) == nil
	default:
		return false
	}
}
