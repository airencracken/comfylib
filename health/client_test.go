// SPDX-License-Identifier: AGPL-3.0-or-later

package health

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClientReadsAHealthyAnswerFromTheSharedHandler(t *testing.T) {
	handler, err := Handler("1.2.3", nil)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("User-Agent") != "Overlook health check" || r.Header.Get("Cookie") != "" {
			t.Errorf("unexpected request headers %v", r.Header)
		}
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()
	client := NewClient(ClientOptions{UserAgent: "Overlook health check"})
	result, err := client.Check(t.Context(), server.URL+"/some/page?x=1#frag")
	if err != nil || result.Version != "1.2.3" || result.Elapsed <= 0 {
		t.Fatal(result, err)
	}
	if len(paths) != 1 || paths[0] != Path {
		t.Fatal("checked", paths)
	}
}

func serve(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func TestClientRefusesAnythingButAnOkAnswer(t *testing.T) {
	client := NewClient(ClientOptions{})
	cases := []struct {
		name    string
		handler http.HandlerFunc
		want    error
	}{
		{"oversize", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok"+strings.Repeat(" ", MaxBodyBytes))
		}, ErrBodyTooLarge},
		{"unexpected", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "okay") }, ErrUnexpectedBody},
		{"empty", func(http.ResponseWriter, *http.Request) {}, ErrUnexpectedBody},
		{"html", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<p>ok</p>") }, ErrUnexpectedBody},
	}
	for _, tc := range cases {
		_, err := client.Check(t.Context(), serve(t, tc.handler))
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	for _, code := range []int{http.StatusNoContent, http.StatusServiceUnavailable, http.StatusNotFound, http.StatusFound} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, "ok")
		})
		var status *StatusError
		if _, err := client.Check(t.Context(), url); !errors.As(err, &status) || status.Code != code {
			t.Errorf("HTTP %d: %v", code, err)
		} else if !strings.Contains(err.Error(), fmt.Sprint(code)) {
			t.Errorf("status error %q", err)
		}
	}
	exact := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok"+strings.Repeat(" ", MaxBodyBytes-2))
	})
	if _, err := client.Check(t.Context(), exact); err != nil {
		t.Fatal("a body of exactly MaxBodyBytes is allowed:", err)
	}
}

func TestClientDropsAnInvalidVersion(t *testing.T) {
	client := NewClient(ClientOptions{})
	for _, version := range []string{"1.0 beta", strings.Repeat("1", 40), "<b>1</b>", ""} {
		url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(VersionHeader, version)
			_, _ = io.WriteString(w, "ok")
		})
		if result, err := client.Check(t.Context(), url); err != nil || result.Version != "" {
			t.Errorf("%q: %+v %v", version, result, err)
		}
	}
}

func TestClientFollowsAtMostThreeSameOriginRedirects(t *testing.T) {
	client := NewClient(ClientOptions{})
	for hops := 0; hops <= MaxRedirects+1; hops++ {
		var requests atomic.Int32
		url := serve(t, func(w http.ResponseWriter, r *http.Request) {
			n := int(requests.Add(1))
			if n <= hops {
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "x", Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
				http.Redirect(w, r, fmt.Sprintf("/hop/%d", n), http.StatusFound)
				return
			}
			if r.Header.Get("Cookie") != "" {
				t.Error("the client kept a cookie across redirects")
			}
			_, _ = io.WriteString(w, "ok")
		})
		_, err := client.Check(t.Context(), url)
		switch {
		case hops <= MaxRedirects && err != nil:
			t.Errorf("%d redirects: %v", hops, err)
		case hops > MaxRedirects && !errors.Is(err, ErrTooManyRedirects):
			t.Errorf("%d redirects: %v, want ErrTooManyRedirects", hops, err)
		}
	}
}

func TestClientRefusesRedirectsOffTheOrigin(t *testing.T) {
	client := NewClient(ClientOptions{})
	var reached atomic.Bool
	other := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)
		_, _ = io.WriteString(w, "ok")
	})
	port := other[strings.LastIndex(other, ":"):]
	for name, target := range map[string]func(*http.Request) string{
		"another port":      func(*http.Request) string { return other + Path },
		"another host name": func(*http.Request) string { return "http://localhost" + port + Path },
		"another scheme":    func(r *http.Request) string { return "https://" + r.Host + Path },
	} {
		url := serve(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target(r), http.StatusMovedPermanently)
		})
		if _, err := client.Check(t.Context(), url); !errors.Is(err, ErrOffOrigin) {
			t.Errorf("redirect to %s: %v, want ErrOffOrigin", name, err)
		}
	}
	if reached.Load() {
		t.Fatal("the client contacted another origin")
	}
}

func TestClientTimesOut(t *testing.T) {
	release := make(chan struct{})
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	client := NewClient(ClientOptions{Timeout: 50 * time.Millisecond})
	started := time.Now()
	_, err := client.Check(t.Context(), url)
	var timeout interface{ Timeout() bool }
	timedOut := errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout()
	if !timedOut {
		t.Fatal("want a timeout, got", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatal("the timeout was not applied", elapsed)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := NewClient(ClientOptions{}).Check(ctx, url); !errors.Is(err, context.Canceled) {
		t.Fatal("a cancelled context must stop the check", err)
	}
}

func TestClientCapsResponseHeaders(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Padding", strings.Repeat("a", MaxHeaderBytes+1024))
		_, _ = io.WriteString(w, "ok")
	})
	if _, err := NewClient(ClientOptions{}).Check(t.Context(), url); err == nil {
		t.Fatal("oversize headers were accepted")
	}
}

func TestClientVerifiesTLS(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()
	var verification *tls.CertificateVerificationError
	if _, err := NewClient(ClientOptions{}).Check(t.Context(), server.URL); !errors.As(err, &verification) {
		t.Fatal("an untrusted certificate must fail", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	if _, err := NewClient(ClientOptions{RootCAs: roots}).Check(t.Context(), server.URL); err != nil {
		t.Fatal(err)
	}
}

// The transport contract: no proxy from the environment, bounded headers,
// no compression, and the same-origin redirect policy.
func TestClientTransportContract(t *testing.T) {
	client := NewClient(ClientOptions{})
	transport, ok := client.http.Transport.(*http.Transport)
	if !ok {
		t.Fatal("unexpected transport")
	}
	if transport.Proxy != nil || transport.MaxResponseHeaderBytes != MaxHeaderBytes || !transport.DisableCompression ||
		transport.ResponseHeaderTimeout != DefaultTimeout || transport.TLSHandshakeTimeout != DefaultTimeout ||
		client.http.Jar != nil || client.http.CheckRedirect == nil || client.timeout != DefaultTimeout {
		t.Fatalf("transport %+v", transport)
	}
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:1")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:1")
	if NewClient(ClientOptions{}).http.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the environment proxy must never apply")
	}
}

func TestEndpointRefusesAdversarialOrigins(t *testing.T) {
	for raw, want := range map[string]string{
		"https://photos.example.com":            "https://photos.example.com/healthz",
		"http://127.0.0.1:8080/":                "http://127.0.0.1:8080/healthz",
		"https://[::1]:8443/app?q=1#x":          "https://[::1]:8443/healthz",
		"https://photos.example.com/../../etc/": "https://photos.example.com/healthz",
	} {
		if got, err := Endpoint(raw); err != nil || got != want {
			t.Errorf("Endpoint(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "photos.example.com", "//photos.example.com", "ftp://example.com", "file:///etc/passwd",
		"https://user:pass@example.com", "https://user@example.com", "https://", "https://:443", "javascript:alert(1)",
		"https://exa mple.com", "https://example.com\r\nHost: evil", "mailto:a@example.com", "http:example.com"} {
		if _, err := Endpoint(raw); !errors.Is(err, ErrOrigin) {
			t.Errorf("Endpoint(%q) accepted", raw)
		}
		if _, err := NewClient(ClientOptions{}).Check(t.Context(), raw); !errors.Is(err, ErrOrigin) {
			t.Errorf("Check(%q) = %v", raw, err)
		}
	}
}

func FuzzEndpoint(f *testing.F) {
	for _, seed := range []string{"https://example.com", "http://[::1]:1/x", "https://u:p@h", "%", "http://a b"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		got, err := Endpoint(raw)
		if err != nil {
			return
		}
		if !strings.HasSuffix(got, Path) || strings.ContainsAny(got, "@?# \r\n") ||
			!strings.HasPrefix(got, "http://") && !strings.HasPrefix(got, "https://") {
			t.Fatalf("Endpoint(%q) = %q", raw, got)
		}
	})
}

// A dead origin fails fast with a transport error rather than hanging.
func TestClientReportsAClosedPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	if _, err := NewClient(ClientOptions{Timeout: time.Second}).Check(t.Context(), "http://"+address); err == nil {
		t.Fatal("a closed port reported healthy")
	}
}
