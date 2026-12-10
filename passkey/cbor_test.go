// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey_test

import (
	"bytes"
	"encoding/hex"
	"math/rand"
	"reflect"
	"testing"

	"github.com/airencracken/comfylib/passkey"
	"github.com/airencracken/comfylib/passkey/passkeytest"
)

func unhex(t testing.TB, s string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Vectors from RFC 8949 appendix A, limited to the subset WebAuthn uses.
func TestCBORDecodesRFCVectors(t *testing.T) {
	for _, fixture := range []struct {
		hex  string
		want any
	}{
		{"00", int64(0)}, {"17", int64(23)}, {"1818", int64(24)}, {"1903e8", int64(1000)},
		{"1b000000e8d4a51000", int64(1000000000000)}, {"20", int64(-1)}, {"3903e7", int64(-1000)},
		{"40", []byte{}}, {"4401020304", []byte{1, 2, 3, 4}}, {"60", ""}, {"6449455446", "IETF"},
		{"f4", false}, {"f5", true}, {"f6", nil},
		{"83010203", []any{int64(1), int64(2), int64(3)}},
		{"a201020304", map[any]any{int64(1): int64(2), int64(3): int64(4)}},
		{"a26161016162820203", map[any]any{"a": int64(1), "b": []any{int64(2), int64(3)}}},
	} {
		got, rest, err := passkey.DecodeCBOR(unhex(t, fixture.hex))
		if err != nil || len(rest) != 0 || !reflect.DeepEqual(got, fixture.want) {
			t.Errorf("%s: %#v %x %v", fixture.hex, got, rest, err)
		}
	}
}

func TestCBORRefusesWhatWebAuthnNeverSends(t *testing.T) {
	deep := bytes.Repeat([]byte{0x81}, 10)
	deep = append(deep, 0)
	many := append([]byte{0x99, 0x02, 0x01}, bytes.Repeat([]byte{0}, 513)...)
	for name, raw := range map[string]string{
		"empty":                  "",
		"indefinite array":       "9f01ff",
		"indefinite bytes":       "5f4101ff",
		"tag":                    "c11a514b67b0",
		"half float":             "f93c00",
		"double":                 "fb3ff199999999999a",
		"undefined":              "f7",
		"reserved info":          "1c",
		"truncated argument":     "19",
		"truncated string":       "4401",
		"huge string length":     "5bffffffffffffffff",
		"huge array length":      "9bffffffffffffffff",
		"huge map length":        "bbffffffffffffffff",
		"integer over int64":     "1bffffffffffffffff",
		"negative under int64":   "3bffffffffffffffff",
		"duplicate key":          "a201020103",
		"byte string key":        "a14100f5",
		"array key":              "a18001f5",
		"too deep":               hex.EncodeToString(deep),
		"too many items":         hex.EncodeToString(many),
		"map missing value":      "a101",
		"array missing elements": "8301",
	} {
		if v, _, err := passkey.DecodeCBOR(unhex(t, raw)); err == nil {
			t.Errorf("%s: accepted as %#v", name, v)
		}
	}
}

func TestCBORReturnsTheBytesAfterAnItem(t *testing.T) {
	v, rest, err := passkey.DecodeCBOR(unhex(t, "a10102ff00"))
	if err != nil || !reflect.DeepEqual(v, map[any]any{int64(1): int64(2)}) || !bytes.Equal(rest, []byte{0xff, 0}) {
		t.Fatal(v, rest, err)
	}
}

func randomValue(random *rand.Rand, depth int) any {
	choice := random.Intn(8)
	if depth > 3 {
		choice %= 5
	}
	switch choice {
	case 0:
		return random.Int63() - random.Int63()
	case 1:
		b := make([]byte, random.Intn(40))
		_, _ = random.Read(b)
		return b
	case 2:
		return string("abcdefghijklmnopqrstuvwxyz"[random.Intn(26)])
	case 3:
		return random.Intn(2) == 0
	case 4:
		return nil
	case 5, 6:
		out := []any{}
		for range random.Intn(4) {
			out = append(out, randomValue(random, depth+1))
		}
		return out
	default:
		out := map[any]any{}
		for range random.Intn(4) {
			if random.Intn(2) == 0 {
				out[int64(random.Intn(50)-25)] = randomValue(random, depth+1)
			} else {
				out[string("abcdefghijklmnopqrstuvwxyz"[random.Intn(26)])] = randomValue(random, depth+1)
			}
		}
		return out
	}
}

// Property: every value in the subset survives encoding and decoding, and
// any trailing bytes come back untouched.
func TestCBORPropertyRoundTrip(t *testing.T) {
	random := rand.New(rand.NewSource(3))
	for i := range 2000 {
		want := randomValue(random, 0)
		tail := []byte{byte(i)}
		got, rest, err := passkey.DecodeCBOR(append(passkeytest.Encode(want), tail...))
		if err != nil || !reflect.DeepEqual(got, want) || !bytes.Equal(rest, tail) {
			t.Fatalf("round trip of %#v gave %#v %x %v", want, got, rest, err)
		}
	}
}

func FuzzDecodeCBOR(f *testing.F) {
	for _, seed := range []string{"a201020304", "9f01ff", "5bffffffffffffffff", "a163666d74646e6f6e65"} {
		f.Add(unhex(f, seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		v, rest, err := passkey.DecodeCBOR(raw)
		if err != nil {
			return
		}
		if len(rest) >= len(raw) || !bytes.HasSuffix(raw, rest) {
			t.Fatal("rest is not a proper suffix of the input")
		}
		// Re-encoding a decoded value must decode to the same value.
		again, tail, err := passkey.DecodeCBOR(passkeytest.Encode(v))
		if err != nil || len(tail) != 0 || !reflect.DeepEqual(again, v) {
			t.Fatalf("value %#v did not survive a round trip: %v", v, err)
		}
	})
}
