// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

func TestRelyingPartyComesFromThePublicURL(t *testing.T) {
	for _, fixture := range []struct{ base, id, origin string }{
		{"https://photos.example.org", "photos.example.org", "https://photos.example.org"},
		{"https://Photos.Example.org:8443/app/", "photos.example.org", "https://photos.example.org:8443"},
		{"http://localhost:8080", "localhost", "http://localhost:8080"},
	} {
		rp, err := newRelyingParty(fixture.base, "Imvault")
		if err != nil || rp.id != fixture.id || rp.origin != fixture.origin || rp.idHash != sha256.Sum256([]byte(fixture.id)) {
			t.Errorf("%s: %+v %v", fixture.base, rp, err)
		}
	}
	for _, base := range []string{"", "photos.example.org", "http://photos.example.org", "https://192.0.2.1",
		"https://[2001:db8::1]", "https://intranet", "ftp://example.org", "https://user@example.org", "http://127.0.0.1:8080"} {
		if _, err := newRelyingParty(base, "Imvault"); err == nil {
			t.Errorf("accepted %q", base)
		}
	}
	if _, err := newRelyingParty("https://example.org", " "); err == nil {
		t.Error("accepted an empty app name")
	}
}

func testRP(t *testing.T) relyingParty {
	t.Helper()
	rp, err := newRelyingParty("https://photos.example.org", "Imvault")
	if err != nil {
		t.Fatal(err)
	}
	return rp
}

func clientJSON(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestClientDataIsStrict(t *testing.T) {
	rp := testRP(t)
	challenge := b64.EncodeToString(bytes.Repeat([]byte{1}, challengeLength))
	good := map[string]any{"type": "webauthn.get", "challenge": challenge, "origin": "https://photos.example.org"}
	if got, err := rp.parseClientData(clientJSON(t, good), "webauthn.get"); err != nil || len(got) != challengeLength {
		t.Fatal(got, err)
	}
	for name, edit := range map[string]func(map[string]any){
		"other ceremony":     func(m map[string]any) { m["type"] = "webauthn.create" },
		"other origin":       func(m map[string]any) { m["origin"] = "https://evil.example" },
		"origin with slash":  func(m map[string]any) { m["origin"] = "https://photos.example.org/" },
		"http origin":        func(m map[string]any) { m["origin"] = "http://photos.example.org" },
		"subdomain origin":   func(m map[string]any) { m["origin"] = "https://a.photos.example.org" },
		"cross origin":       func(m map[string]any) { m["crossOrigin"] = true },
		"short challenge":    func(m map[string]any) { m["challenge"] = b64.EncodeToString([]byte{1}) },
		"padded challenge":   func(m map[string]any) { m["challenge"] = challenge + "=" },
		"standard base64":    func(m map[string]any) { m["challenge"] = strings.Repeat("+", 43) },
		"challenge not text": func(m map[string]any) { m["challenge"] = 5 },
		"missing type":       func(m map[string]any) { delete(m, "type") },
	} {
		fields := map[string]any{}
		for k, v := range good {
			fields[k] = v
		}
		edit(fields)
		if _, err := rp.parseClientData(clientJSON(t, fields), "webauthn.get"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for name, raw := range map[string][]byte{"empty": nil, "not JSON": []byte("{"), "oversized": bytes.Repeat([]byte(" "), maxClientData+1)} {
		if _, err := rp.parseClientData(raw, "webauthn.get"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func authBytes(rp relyingParty, flags byte, counter uint32, tail ...byte) []byte {
	out := append(append([]byte(nil), rp.idHash[:]...), flags)
	out = binary.BigEndian.AppendUint32(out, counter)
	return append(out, tail...)
}

func TestAuthDataFlagsAndShape(t *testing.T) {
	rp := testRP(t)
	if a, err := rp.parseAuthData(authBytes(rp, flagUP|flagUV, 9), false, true); err != nil || a.signCount != 9 {
		t.Fatal(a, err)
	}
	other := sha256.Sum256([]byte("evil.example"))
	for name, fixture := range map[string]struct {
		raw       []byte
		attested  bool
		requireUV bool
	}{
		"short":                  {make([]byte, 36), false, false},
		"other RP":               {append(append(other[:], flagUP), 0, 0, 0, 0), false, false},
		"no user presence":       {authBytes(rp, flagUV, 0), false, false},
		"verification required":  {authBytes(rp, flagUP, 0), false, true},
		"backed up not eligible": {authBytes(rp, flagUP|flagBS, 0), false, false},
		"unexpected credential":  {authBytes(rp, flagUP|flagAT, 0), false, false},
		"missing credential":     {authBytes(rp, flagUP, 0), true, false},
		"trailing bytes":         {authBytes(rp, flagUP, 0, 0), false, false},
		"extensions not a map":   {authBytes(rp, flagUP|flagED, 0, 0x01), false, false},
		"missing extensions":     {authBytes(rp, flagUP|flagED, 0), false, false},
		"oversized":              {authBytes(rp, flagUP, 0, make([]byte, maxAuthData)...), false, false},
	} {
		if _, err := rp.parseAuthData(fixture.raw, fixture.attested, fixture.requireUV); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := rp.parseAuthData(authBytes(rp, flagUP|flagED|flagBE|flagBS, 0, 0xa0), false, false); err != nil {
		t.Fatalf("empty extensions map and backup flags refused: %v", err)
	}
}

func TestSignatureCounterRule(t *testing.T) {
	for _, fixture := range []struct {
		stored, presented uint32
		ok                bool
	}{
		{0, 0, true}, {0, 1, true}, {5, 6, true}, {5, 5, false}, {5, 4, false}, {5, 0, false}, {1 << 31, 1<<31 + 1, true},
	} {
		if got := counterAccepted(fixture.stored, fixture.presented); got != fixture.ok {
			t.Errorf("counterAccepted(%d, %d) = %v", fixture.stored, fixture.presented, got)
		}
	}
}

// Property: once a counter has been nonzero, no accepted sequence of
// counters ever repeats or decreases.
func TestSignatureCounterPropertyNeverRegresses(t *testing.T) {
	random := rand.New(rand.NewSource(2))
	for range 1000 {
		var stored uint32
		for range 20 {
			presented := random.Uint32() % 8
			if counterAccepted(stored, presented) {
				if stored != 0 && presented <= stored {
					t.Fatalf("accepted %d after %d", presented, stored)
				}
				stored = presented
			}
		}
	}
}

func FuzzClientData(f *testing.F) {
	f.Add([]byte(`{"type":"webauthn.get","challenge":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE","origin":"https://photos.example.org"}`))
	f.Add([]byte(`{"type":1}`))
	rp, err := newRelyingParty("https://photos.example.org", "Imvault")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		challenge, err := rp.parseClientData(raw, "webauthn.get")
		if err == nil && len(challenge) != challengeLength {
			t.Fatal("accepted a challenge of the wrong length")
		}
	})
}

func FuzzAuthData(f *testing.F) {
	rp, err := newRelyingParty("https://photos.example.org", "Imvault")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(authBytes(rp, flagUP, 1), false)
	f.Add(authBytes(rp, flagUP|flagAT, 0, make([]byte, 18)...), true)
	f.Fuzz(func(t *testing.T, raw []byte, attested bool) {
		a, err := rp.parseAuthData(raw, attested, false)
		if err != nil {
			return
		}
		if !bytes.Equal(raw[:32], rp.idHash[:]) || a.flags&flagUP == 0 {
			t.Fatal("accepted data for another RP or without presence")
		}
		if attested && (len(a.credentialID) == 0 || len(a.publicKey) == 0) {
			t.Fatal("accepted registration data without a credential")
		}
	})
}
