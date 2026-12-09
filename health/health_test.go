// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"
)

func TestHandlerAnswersOkWithVersionAndRefusesOtherMethods(t *testing.T) {
	handler, err := Handler("0.14.0", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, Path, nil))
		if w.Code != http.StatusOK || w.Header().Get(VersionHeader) != "0.14.0" ||
			w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" ||
			w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("%s: %d %v", method, w.Code, w.Header())
		}
		if method == http.MethodGet && w.Body.String() != "ok\n" {
			t.Fatalf("body %q", w.Body.String())
		}
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, "PATCH", "OPTIONS", "TRACE"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, Path, nil))
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" || strings.Contains(w.Body.String(), "ok") {
			t.Fatalf("%s: %d %q", method, w.Code, w.Body.String())
		}
	}
}

func TestHandlerReportsUnavailableWithoutTheReason(t *testing.T) {
	var seen context.Context
	handler, err := Handler("", func(ctx context.Context) error {
		seen = ctx
		return errors.New("database at /var/lib/app/secret.db is locked")
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, Path, nil)
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || w.Body.String() != "unavailable\n" || seen != r.Context() {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if _, ok := w.Header()[VersionHeader]; ok {
		t.Fatal("an empty version must send no header")
	}
	healthy, err := Handler("", func(context.Context) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	healthy.ServeHTTP(w, httptest.NewRequest(http.MethodGet, Path, nil))
	if w.Code != http.StatusOK || w.Body.String() != "ok\n" {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
}

func TestVersionValidation(t *testing.T) {
	for _, good := range []string{"0.14.0", "v1.2.3", "1.0.0-rc.1+build.5", "a", strings.Repeat("9", MaxVersion)} {
		if !ValidVersion(good) {
			t.Errorf("%q refused", good)
		}
		if _, err := Handler(good, nil); err != nil {
			t.Errorf("Handler(%q): %v", good, err)
		}
	}
	for _, bad := range []string{"", " 1.0", "1.0 ", "1.0\r\nSet-Cookie: x=1", "-1.0", ".1", "+1", "1_0", "1/0",
		"1.0\x00", "\uff11.\uff10", "1.0\u200b", strings.Repeat("9", MaxVersion+1), "dev build"} {
		if ValidVersion(bad) {
			t.Errorf("%q accepted", bad)
		}
		if bad == "" {
			continue
		}
		if _, err := Handler(bad, nil); !errors.Is(err, ErrVersion) {
			t.Errorf("Handler(%q) = %v, want ErrVersion", bad, err)
		}
	}
}

// Whatever ValidVersion accepts is short, printable ASCII without spaces, so
// it is always a safe header value.
func TestVersionPropertyAcceptedValuesAreSafeHeaderTokens(t *testing.T) {
	alphabet := []rune("0123456789abcXYZ.+-_ /\r\n\x00\u00e9")
	r := rand.New(rand.NewPCG(1, 2))
	accepted := 0
	property := func() bool {
		var b strings.Builder
		for range r.IntN(40) {
			b.WriteRune(alphabet[r.IntN(len(alphabet))])
		}
		value := b.String()
		if !ValidVersion(value) {
			return true
		}
		accepted++
		if len(value) < 1 || len(value) > MaxVersion {
			return false
		}
		for _, c := range value {
			if c > unicode.MaxASCII || unicode.IsSpace(c) || unicode.IsControl(c) || strings.ContainsRune("_/", c) {
				return false
			}
		}
		w := httptest.NewRecorder()
		handler, err := Handler(value, nil)
		if err != nil {
			return false
		}
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, Path, nil))
		return w.Header().Get(VersionHeader) == value
	}
	for i := range 20000 {
		if !property() {
			t.Fatalf("case %d broke the property", i)
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d generated versions were valid; the property proved little", accepted)
	}
}
