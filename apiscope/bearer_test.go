// SPDX-License-Identifier: AGPL-3.0-or-later

package apiscope_test

import (
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/apiscope"
	"github.com/airencracken/comfylib/token"
)

// The three shapes the apps accept today. These validators are copied from
// the apps so the shared parser is checked against their real token formats.
var (
	imvaultBearer = apiscope.Bearer{Header: "X-API-Key", Shape: apiscope.Prefixed("imv")}
	tidingsBearer = apiscope.Bearer{Shape: func(raw string) bool {
		digits, ok := strings.CutPrefix(raw, "tds_")
		if !ok || len(digits) != 64 {
			return false
		}
		_, err := hex.DecodeString(digits)
		return err == nil
	}}
	overlookBearer = apiscope.Bearer{Shape: func(raw string) bool {
		if len(raw) != 64 || raw != strings.ToLower(raw) {
			return false
		}
		_, err := hex.DecodeString(raw)
		return err == nil
	}}
)

func tokenFrom(b apiscope.Bearer, headers ...string) (string, error) {
	r := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Add(headers[i], headers[i+1])
	}
	return b.Token(r)
}

func TestBearerCoversEveryAppShape(t *testing.T) {
	imv := token.NewPrefixed("imv").Full
	tds := "tds_" + strings.Repeat("ab", 32)
	ovl := strings.Repeat("0f", 32)
	cases := []struct {
		name    string
		bearer  apiscope.Bearer
		headers []string
		want    string
	}{
		{"imvault authorization", imvaultBearer, []string{"Authorization", "Bearer " + imv}, imv},
		{"imvault x-api-key", imvaultBearer, []string{"X-API-Key", imv}, imv},
		{"imvault padded x-api-key", imvaultBearer, []string{"X-API-Key", "  " + imv + " "}, imv},
		{"imvault extra spaces", imvaultBearer, []string{"Authorization", "Bearer   " + imv + "  "}, imv},
		{"imvault basic auth from a proxy", imvaultBearer, []string{"Authorization", "Basic dXNlcjpwYXNz", "X-API-Key", imv}, imv},
		{"tidings", tidingsBearer, []string{"Authorization", "Bearer " + tds}, tds},
		{"tidings lowercase scheme", tidingsBearer, []string{"Authorization", "bearer " + tds}, tds},
		{"tidings uppercase hex", tidingsBearer, []string{"Authorization", "Bearer tds_" + strings.Repeat("AB", 32)}, "tds_" + strings.Repeat("AB", 32)},
		{"overlook", overlookBearer, []string{"Authorization", "BEARER " + ovl}, ovl},
	}
	for _, tc := range cases {
		got, err := tokenFrom(tc.bearer, tc.headers...)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

func TestBearerRefusesMalformedHeaders(t *testing.T) {
	imv := token.NewPrefixed("imv").Full
	other := token.NewPrefixed("imv").Full
	ovl := strings.Repeat("0f", 32)
	cases := []struct {
		name    string
		bearer  apiscope.Bearer
		headers []string
	}{
		{"bearer with no token", imvaultBearer, []string{"Authorization", "Bearer"}},
		{"bearer with only spaces", imvaultBearer, []string{"Authorization", "Bearer    "}},
		{"two tokens", imvaultBearer, []string{"Authorization", "Bearer " + imv + " " + other}},
		{"repeated authorization", imvaultBearer, []string{"Authorization", "Bearer " + imv, "Authorization", "Bearer " + imv}},
		{"repeated x-api-key", imvaultBearer, []string{"X-API-Key", imv, "X-API-Key", imv}},
		{"empty x-api-key", imvaultBearer, []string{"X-API-Key", "   "}},
		{"both headers agree", imvaultBearer, []string{"Authorization", "Bearer " + imv, "X-API-Key", imv}},
		{"both headers differ", imvaultBearer, []string{"Authorization", "Bearer " + imv, "X-API-Key", other}},
		{"wrong scheme prefix", imvaultBearer, []string{"Authorization", "Bearer wit_" + strings.Repeat("a", 12) + "_" + strings.Repeat("b", 32)}},
		{"control character", imvaultBearer, []string{"X-API-Key", imv + "\x01"}},
		{"comma", imvaultBearer, []string{"Authorization", "Bearer " + imv + ",x"}},
		{"quoted token", imvaultBearer, []string{"Authorization", `Bearer "` + imv + `"`}},
		{"only padding", apiscope.Bearer{}, []string{"Authorization", "Bearer ===="}},
		{"padding in the middle", apiscope.Bearer{}, []string{"Authorization", "Bearer ab=cd"}},
		{"huge token", apiscope.Bearer{}, []string{"Authorization", "Bearer " + strings.Repeat("a", apiscope.MaxTokenLen+1)}},
		{"overlook uppercase hex", overlookBearer, []string{"Authorization", "Bearer " + strings.ToUpper(ovl)}},
		{"overlook short", overlookBearer, []string{"Authorization", "Bearer " + ovl[:62]}},
		{"non-ascii", apiscope.Bearer{}, []string{"Authorization", "Bearer tоken"}},
	}
	for _, tc := range cases {
		got, err := tokenFrom(tc.bearer, tc.headers...)
		if !errors.Is(err, apiscope.ErrMalformedToken) || got != "" {
			t.Errorf("%s: got %q, %v; want ErrMalformedToken", tc.name, got, err)
		}
	}
}

func TestBearerAbsentTokens(t *testing.T) {
	for name, headers := range map[string][]string{
		"nothing":            nil,
		"basic only":         {"Authorization", "Basic dXNlcjpwYXNz"},
		"scheme prefix only": {"Authorization", "Bearerx abc"},
		"x-api-key ignored":  {"X-API-Key", "abc"},
		"tab separator":      {"Authorization", "Bearer\ttds_" + strings.Repeat("ab", 32)},
	} {
		_, err := tokenFrom(tidingsBearer, headers...)
		if !errors.Is(err, apiscope.ErrNoToken) {
			t.Errorf("%s: got %v, want ErrNoToken", name, err)
		}
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		for i := 0; i+1 < len(headers); i += 2 {
			r.Header.Add(headers[i], headers[i+1])
		}
		if tidingsBearer.Presented(r) {
			t.Errorf("%s: reported as presented", name)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer nonsense")
	if !tidingsBearer.Presented(r) {
		t.Error("a malformed bearer token was not reported as presented")
	}
}

func TestBearerAcceptsToken68Padding(t *testing.T) {
	got, err := tokenFrom(apiscope.Bearer{}, "Authorization", "Bearer a-b.c_d~e+f/g==")
	if err != nil || got != "a-b.c_d~e+f/g==" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func FuzzBearer(f *testing.F) {
	f.Add("Bearer abc", "")
	f.Add("bearer  imv_aaaaaaaaaaaa_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "")
	f.Add("", "imv_x_y")
	f.Add("Basic abc", "imv_x_y")
	f.Fuzz(func(t *testing.T, auth, key string) {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if auth != "" {
			r.Header["Authorization"] = []string{auth}
		}
		if key != "" {
			r.Header["X-Api-Key"] = []string{key}
		}
		got, err := apiscope.Bearer{Header: "X-API-Key"}.Token(r)
		if err != nil {
			if got != "" {
				t.Fatal("an error came with a token")
			}
			return
		}
		if got == "" || len(got) > apiscope.MaxTokenLen || strings.ContainsAny(got, " \t\r\n\",") {
			t.Fatalf("accepted %q", got)
		}
		if !strings.Contains(auth, got) && !strings.Contains(key, got) {
			t.Fatalf("returned a token that was not presented: %q", got)
		}
	})
}
