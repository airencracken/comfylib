// SPDX-License-Identifier: AGPL-3.0-or-later

package publicweb

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseNormalizesPublicAddresses(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.com":                   "https://example.com/",
		"  HTTPS://News.Example.COM/Feed.xml  ": "https://news.example.com/Feed.xml",
		"http://example.org:80/a?b=c#frag":      "http://example.org:80/a?b=c",
		"https://example.org:443/":              "https://example.org:443/",
		"https://8.8.8.8/":                      "https://8.8.8.8/",
		"https://[2606:4700::1111]/x":           "https://[2606:4700::1111]/x",
		"https://xn--bcher-kva.example.net/":    "https://xn--bcher-kva.example.net/",
		"https://my_site.example.com/":          "https://my_site.example.com/",
		"https://example.com./":                 "https://example.com./",
		"https://example.com/caf%C3%A9":         "https://example.com/caf%C3%A9",
	} {
		got, err := String(raw)
		if err != nil || got != want {
			t.Errorf("String(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestParseRefusesWhatCannotBeAPublicWebAddress(t *testing.T) {
	cases := map[error][]string{
		ErrTooLong: {"https://example.com/" + strings.Repeat("a", MaxLength)},
		ErrInvalid: {"", "example.com", "//example.com", "ftp://example.com", "file:///etc/passwd", "javascript:alert(1)",
			"data:text/html,x", "http:example.com", "https://exa mple.com", "https://example.com/a b",
			"https://example.com/\x00", "https://example.com/\x7f", "https://example.com/a\u0085b",
			"https://example.com\r\n/x", "https://example.com/a\tb", "https://example.com\\@evil.example/",
			"https:\\\\example.com", "https://example.com/a\u2028b", "https://example.com/a\ufeffb",
			"https://example.com/\xff", "http:///path", "http://exa%6dple.com/", "https://example.com/a\u00a0b"},
		ErrCredentials: {"https://user@example.com", "https://user:pass@example.com", "https://:pass@example.com",
			"https://example.com@evil.example.org"},
		ErrPort: {"https://example.com:8443/", "http://example.com:22", "https://example.com:0", "https://example.com:",
			"http://example.com:080", "https://example.com:443443"},
		ErrHost: {"http://localhost/", "http://LOCALHOST./", "http://api.localhost/", "http://printer.local/",
			"http://db.internal/", "http://nas.home.arpa/", "http://router.localdomain/", "http://intranet/",
			"http://site.test/", "http://site.example/", "http://x.invalid/", "http://abc.onion/",
			"http://2130706433/", "http://127.1/", "http://0x7f.1/", "http://0177.0.0.1/", "http://1.2.3.4.5/",
			"http://b\u00fccher.example.com/", "http://-bad.example.com/", "http://bad-.example.com/",
			"http://a..example.com/", "http://" + strings.Repeat("a", 64) + ".example.com/", "https://:443/",
			"http://" + strings.Repeat("abcdefghi.", 26) + "com/", "http://example.0x1f/",
			"http://x;frame-src/episode.mp3", "http://a'b.example.com/", "http://a(b).example.com/"},
		ErrPrivate: {"http://127.0.0.1/", "http://10.0.0.1/", "http://172.16.5.4/", "http://192.168.1.1/",
			"http://169.254.169.254/latest/meta-data", "http://0.0.0.0/", "http://100.64.0.1/", "http://[::1]/",
			"http://[::]/", "http://[fe80::1]/", "http://[fe80::1%25eth0]/", "http://[fd00::1]/",
			"http://[::ffff:127.0.0.1]/", "http://[::ffff:10.0.0.1]/", "http://[64:ff9b::a00:1]/",
			"http://[2002:a00:1::]/", "http://[2001:db8::1]/", "http://224.0.0.1/", "http://255.255.255.255/",
			"http://192.0.2.1/", "http://198.18.0.1/", "http://[ff02::1]/", "http://[::127.0.0.1]/"},
	}
	for want, raws := range cases {
		for _, raw := range raws {
			if got, err := Parse(raw); !errors.Is(err, want) || got != nil {
				t.Errorf("Parse(%q) = %v, %v; want %v", raw, got, err, want)
			}
		}
	}
}

func TestPublicAddr(t *testing.T) {
	for _, public := range []string{"8.8.8.8", "1.1.1.1", "93.184.215.14", "2606:4700::1111", "2a00:1450:4001::200e",
		"::ffff:8.8.8.8", "100.63.255.255", "100.128.0.0", "172.32.0.1", "192.0.1.255"} {
		if !PublicAddr(netip.MustParseAddr(public)) {
			t.Errorf("%s refused", public)
		}
	}
	for _, private := range []string{"127.0.0.1", "127.255.255.254", "10.1.2.3", "172.31.255.255", "192.168.0.1",
		"169.254.1.1", "100.64.0.0", "100.127.255.255", "0.1.2.3", "192.0.0.8", "192.88.99.1", "203.0.113.9",
		"198.51.100.2", "240.0.0.1", "::1", "::", "fc00::1", "fe80::1", "ff00::1", "2001::1", "2001:db8::",
		"3fff::1", "64:ff9b::1.2.3.4", "64:ff9b:1::1", "2002::1", "::ffff:192.168.1.1", "100::1", "4000::1"} {
		if PublicAddr(netip.MustParseAddr(private)) {
			t.Errorf("%s accepted", private)
		}
	}
	if PublicAddr(netip.Addr{}) {
		t.Fatal("the zero address was accepted")
	}
}

// Whatever Parse accepts is an http(s) address with a public host, a web
// port, no credentials and no control characters, and parsing it again
// returns it unchanged.
func TestParsePropertyAcceptedAddressesAreSafeAndStable(t *testing.T) {
	pieces := []string{"http://", "https://", "HTTP://", "example.com", "127.0.0.1", "[::1]", "localhost", "a.b",
		"user@", ":80", ":443", ":8080", "/", "/path", "?q=1", "#f", "%00", "%2e", " ", "\t", "\\", "@", ".", "..",
		"0x7f", "1", "-", "_", ".local", ".internal", "xn--", "\u00e9", "[fe80::1%25en0]", "8.8.8.8", "::ffff:"}
	r := rand.New(rand.NewPCG(3, 4))
	accepted := 0
	for range 50000 {
		var b strings.Builder
		for range 1 + r.IntN(6) {
			b.WriteString(pieces[r.IntN(len(pieces))])
		}
		raw := b.String()
		u, err := Parse(raw)
		if err != nil {
			continue
		}
		accepted++
		normalized := u.String()
		if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || CheckHost(u.Hostname()) != nil ||
			(u.Port() != "" && u.Port() != "80" && u.Port() != "443") || u.Fragment != "" ||
			strings.IndexFunc(normalized, unwanted) >= 0 {
			t.Fatalf("Parse(%q) accepted %q", raw, normalized)
		}
		again, err := String(normalized)
		if err != nil || again != normalized {
			t.Fatalf("Parse is not stable: %q -> %q -> %q, %v", raw, normalized, again, err)
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d addresses accepted; the property proved little", accepted)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{"https://example.com/", "http://127.0.0.1/", "http://[::ffff:7f00:1]/", "http://0x7f.1/",
		"https://user@example.com", "https://example.com:443", "http://exa%6dple.com"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := Parse(raw)
		if err != nil {
			return
		}
		host := u.Hostname()
		if ip, err := netip.ParseAddr(host); err == nil && !PublicAddr(ip) {
			t.Fatalf("Parse(%q) accepted private %s", raw, ip)
		}
		if u.User != nil || strings.IndexFunc(u.String(), unwanted) >= 0 {
			t.Fatalf("Parse(%q) = %q", raw, u)
		}
		// Whatever the standard library would dial must also pass.
		reparsed, err := url.Parse(u.String())
		if err != nil || CheckHost(reparsed.Hostname()) != nil {
			t.Fatalf("Parse(%q) = %q does not survive a round trip", raw, u)
		}
	})
}

type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ips, ok := f[host]; ok {
		return ips, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func addrs(values ...string) []netip.Addr {
	var out []netip.Addr
	for _, v := range values {
		out = append(out, netip.MustParseAddr(v))
	}
	return out
}

func TestDialerRefusesPrivateAnswersAndRebinding(t *testing.T) {
	resolver := fakeResolver{
		"rebind.example.com": addrs("127.0.0.1"),
		"mixed.example.com":  addrs("93.184.215.14", "10.0.0.5"),
		"mapped.example.com": addrs("::ffff:192.168.1.1"),
		"meta.example.com":   addrs("169.254.169.254"),
		"empty.example.com":  nil,
	}
	dialer := &Dialer{Resolver: resolver}
	for address, want := range map[string]error{
		"rebind.example.com:443":  ErrPrivate,
		"mixed.example.com:443":   ErrPrivate,
		"mapped.example.com:80":   ErrPrivate,
		"meta.example.com:80":     ErrPrivate,
		"empty.example.com:443":   ErrNoAddress,
		"127.0.0.1:443":           ErrPrivate,
		"[::1]:80":                ErrPrivate,
		"[fe80::1%eth0]:80":       ErrPrivate,
		"localhost:443":           ErrHost,
		"intranet:80":             ErrHost,
		"rebind.example.com:8080": ErrPort,
		"rebind.example.com":      ErrInvalid,
	} {
		conn, err := dialer.DialContext(t.Context(), "tcp", address)
		if !errors.Is(err, want) || conn != nil {
			t.Errorf("DialContext(%q) = %v; want %v", address, err, want)
		}
	}
	if _, err := dialer.DialContext(t.Context(), "udp", "rebind.example.com:443"); err == nil {
		t.Fatal("UDP was allowed")
	}
	var dns *net.DNSError
	if _, err := dialer.DialContext(t.Context(), "tcp", "missing.example.com:443"); !errors.As(err, &dns) {
		t.Fatal("a lookup failure must pass through", err)
	}
}

// A fetch through the Dialer reaches a server only through the checked
// address, even when the name later resolves elsewhere. The test counts the
// loopback server as public so the connection can complete.
func TestDialerConnectsToTheCheckedAddressAndRedirectsAreChecked(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "feed")
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	loopback := netip.MustParseAddr("127.0.0.1")
	dialer := &Dialer{
		Resolver: fakeResolver{"feeds.example.com": addrs("127.0.0.1")},
		public:   func(ip netip.Addr) bool { return ip == loopback },
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			// Ports 80 and 443 need privileges, so map the request's port to
			// the test server's after the port check has run.
			if _, err := dialer.DialContext(ctx, network, "feeds.example.com:1"); !errors.Is(err, ErrPort) {
				t.Errorf("port check: %v", err)
			}
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return dialer.dial(ctx, network, host, port)
		},
	}
	client := &http.Client{Transport: transport, CheckRedirect: CheckRedirect(5)}
	response, err := client.Get("http://feeds.example.com/feed")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if string(body) != "feed" {
		t.Fatalf("body %q", body)
	}
	away, err := client.Get("http://feeds.example.com/away")
	if away != nil {
		_ = away.Body.Close()
	}
	if !errors.Is(err, ErrPrivate) {
		t.Fatal("a redirect to a private address must be refused", err)
	}
	if hits.Load() != 2 {
		t.Fatal("unexpected hits", hits.Load())
	}
}

func TestCheckRedirectLimits(t *testing.T) {
	check := CheckRedirect(2)
	req := httptest.NewRequest(http.MethodGet, "https://example.com/next", nil)
	via := []*http.Request{req}
	if err := check(req, via); err != nil {
		t.Fatal(err)
	}
	if err := check(req, []*http.Request{req, req}); err != nil {
		t.Fatal(err)
	}
	if err := check(req, []*http.Request{req, req, req}); err == nil {
		t.Fatal("a third redirect was followed")
	}
	private := httptest.NewRequest(http.MethodGet, "http://10.0.0.1/", nil)
	if err := check(private, via); !errors.Is(err, ErrPrivate) {
		t.Fatal(err)
	}
}
