// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey_test

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"math/big"
	"testing"

	"github.com/airencracken/comfylib/passkey"
	"github.com/airencracken/comfylib/passkey/passkeytest"
)

func ecKey(t testing.TB) (*ecdsa.PrivateKey, map[any]any) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return key, map[any]any{1: 2, 3: -7, -1: 1, -2: raw[1:33], -3: raw[33:65]}
}

func edKey(t testing.TB) (ed25519.PrivateKey, map[any]any) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return private, map[any]any{1: 1, 3: -8, -1: 6, -2: []byte(public)}
}

func edit(m map[any]any, key any, value any) map[any]any {
	out := map[any]any{}
	for k, v := range m {
		out[k] = v
	}
	if value == nil {
		delete(out, key)
	} else {
		out[key] = value
	}
	return out
}

func TestCOSEKeysVerifyTheirOwnSignatures(t *testing.T) {
	message := []byte("authenticator data and client data hash")
	digest := sha256.Sum256(message)

	ec, ecMap := ecKey(t)
	sig, err := ecdsa.SignASN1(rand.Reader, ec, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if !passkey.VerifyWithCOSE(passkeytest.Encode(ecMap), message, sig) {
		t.Fatal("ES256 signature refused")
	}
	if passkey.VerifyWithCOSE(passkeytest.Encode(ecMap), append(message, 0), sig) {
		t.Fatal("ES256 signature accepted for another message")
	}

	ed, edMap := edKey(t)
	if !passkey.VerifyWithCOSE(passkeytest.Encode(edMap), message, ed25519.Sign(ed, message)) {
		t.Fatal("EdDSA signature refused")
	}
	if passkey.VerifyWithCOSE(passkeytest.Encode(edMap), message, ed25519.Sign(ed, message)[:63]) {
		t.Fatal("short EdDSA signature accepted")
	}

	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaMap := map[any]any{1: 3, 3: -257, -1: rk.N.Bytes(), -2: big.NewInt(int64(rk.E)).Bytes()}
	rsig, err := rsa.SignPKCS1v15(rand.Reader, rk, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if !passkey.VerifyWithCOSE(passkeytest.Encode(rsaMap), message, rsig) {
		t.Fatal("RS256 signature refused")
	}
	rsig[0] ^= 1
	if passkey.VerifyWithCOSE(passkeytest.Encode(rsaMap), message, rsig) {
		t.Fatal("altered RS256 signature accepted")
	}
}

func TestCOSERefusesMalformedAndUnsupportedKeys(t *testing.T) {
	_, ec := ecKey(t)
	_, ed := edKey(t)
	small, err := rsa.GenerateKey(rand.Reader, 1024) // #nosec G403 -- The test proves short keys are refused.
	if err != nil {
		t.Fatal(err)
	}
	offCurve := make([]byte, 32)
	offCurve[31] = 1
	for name, key := range map[string]map[any]any{
		"ES384":                edit(ec, 3, -35),
		"P-384 curve":          edit(ec, -1, 2),
		"missing y":            edit(ec, -3, nil),
		"short x":              edit(ec, -2, make([]byte, 31)),
		"point off curve":      edit(edit(ec, -2, offCurve), -3, offCurve),
		"EC2 claiming EdDSA":   edit(ec, 3, -8),
		"OKP claiming ES256":   edit(ed, 3, -7),
		"X25519 curve":         edit(ed, -1, 4),
		"Ed25519 with y":       edit(ed, -3, make([]byte, 32)),
		"Ed25519 short":        edit(ed, -2, make([]byte, 31)),
		"kty as text":          edit(ec, 1, "EC2"),
		"missing alg":          edit(ec, 3, nil),
		"RSA 1024":             {1: 3, 3: -257, -1: small.N.Bytes(), -2: []byte{1, 0, 1}},
		"RSA even exponent":    {1: 3, 3: -257, -1: make2048(), -2: []byte{2}},
		"RSA exponent 1":       {1: 3, 3: -257, -1: make2048(), -2: []byte{1}},
		"RSA leading zero":     {1: 3, 3: -257, -1: append([]byte{0}, make2048()...), -2: []byte{1, 0, 1}},
		"RSA long exponent":    {1: 3, 3: -257, -1: make2048(), -2: []byte{1, 0, 0, 0, 1}},
		"RSA PSS algorithm":    {1: 3, 3: -37, -1: make2048(), -2: []byte{1, 0, 1}},
		"symmetric key type":   {1: 4, 3: 5, -1: []byte{1}},
		"coordinates as text":  edit(ec, -2, "x"),
		"integer as curve key": edit(ec, -1, []byte{1}),
	} {
		if err := passkey.ParseCOSEKey(passkeytest.Encode(key)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, raw := range map[string][]byte{
		"not a map":      passkeytest.Encode([]any{int64(1)}),
		"trailing bytes": append(passkeytest.Encode(ec), 0),
		"empty":          nil,
	} {
		if err := passkey.ParseCOSEKey(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func make2048() []byte {
	n := make([]byte, 256)
	n[0] = 0xc0
	n[255] = 1
	return n
}

func FuzzParseCOSEKey(f *testing.F) {
	_, ec := ecKey(f)
	_, ed := edKey(f)
	f.Add(passkeytest.Encode(ec))
	f.Add(passkeytest.Encode(ed))
	f.Add([]byte{0xa0})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if passkey.ParseCOSEKey(raw) != nil {
			return
		}
		// An accepted key never verifies an empty signature.
		if passkey.VerifyWithCOSE(raw, []byte("message"), nil) {
			t.Fatal("empty signature verified")
		}
	})
}
