// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"testing/quick"
)

const homeReader = "http://192.168.1.20:8086"

func TestParsePlainHTTP(t *testing.T) {
	for value, want := range map[string]PlainHTTP{"": ThisMachine, "false": ThisMachine, "true": HomeNetwork} {
		if got, err := ParsePlainHTTP("tidings", value); err != nil || got != want {
			t.Errorf("%q: %v %v", value, got, err)
		}
	}
	for _, value := range []string{"TRUE", "1", "yes", "YES", "no", " true ,yes", "0", "off", "on", "t", "enabled", "nas.local,", ",", " ", "nas.local,,nas",
		"http://nas.local", "nas.local:80", "*.local", ".local", "nas..local", "nas.local.", "-nas", "nas-", "nas_1", "n\u00e4s.local", "nas local", "nas.local;x",
		"3232235777", "0xc0a80101", "192.168.1", "192.168.1.0x1", "nas.1", "0.0.0.0", "::", "0.0.0.0/0", "::/0", "128.0.0.0/1", "8.0.0.0/7", "2000::/3", "::/32", "::ffff:0:0/96",
		"fe80::1%eth0", "10.0.0.0/33", "false,nas.local", strings.Repeat("a", 64) + ".local"} {
		if got, err := ParsePlainHTTP("tidings", value); got != ThisMachine || err == nil || !strings.Contains(err.Error(), "TIDINGS_HOME_HTTP") {
			t.Errorf("%q: %v %v", value, got, err)
		}
	}
}

func TestListedHomeAddresses(t *testing.T) {
	p, err := ParsePlainHTTP("tidings", "true, NAS.local ,media, 100.64.0.0/10,203.0.113.7,2001:db8:1::/48, 198.51.100.9/24")
	if err != nil || !p.AtHome() || ThisMachine.AtHome() || !HomeNetwork.AtHome() {
		t.Fatal(err)
	}
	for _, host := range []string{"nas.local", "Nas.Local:8086", "media:80", "100.64.0.1", "100.127.255.255:1", "203.0.113.7:80", "[2001:db8:1::5]:80", "198.51.100.200", "::ffff:100.64.0.1", "192.168.1.2", "10.0.0.1", "127.0.0.1", "localhost"} {
		if !p.Allows(host) {
			t.Errorf("refused %q", host)
		}
	}
	for _, host := range []string{"", "nas", "local", "x.nas.local", "nas.local.example.org", "evilnas.local", "nas.local.", "media.example.org", "100.63.255.255", "100.128.0.1", "203.0.113.8", "[2001:db8:2::5]:80", "198.51.101.1", "[2001:db8:1::5%eth0]", "example.org"} {
		if p.Allows(host) {
			t.Errorf("allowed %q", host)
		}
	}
	if origin, err := p.Origin("http://NAS.local:8086"); err != nil || origin != "http://nas.local:8086" {
		t.Errorf("%q %v", origin, err)
	}
	if _, err := p.Origin("http://nas.local.example.org"); err == nil {
		t.Error("a longer name was accepted")
	}
}

// Advice never names an address that could belong to somebody else.
func TestHomeAdvice(t *testing.T) {
	for host, want := range map[string]string{
		"192.168.1.20:8086": "true", "[fd12::1]:80": "true", "nas.local:8086": "nas.local", "NAS": "nas", "pi.home.arpa": "pi.home.arpa", "a.lan": "a.lan", "100.100.1.2:80": "100.100.1.2",
		"example.org": "", "news.example.org:80": "", "8.8.8.8": "", "local.example.org": "", "evil.org.": "", "<b>.local": "", "": "", "2130706433": "", "yes": "", "[fe80::1]": "", "a.local.com": "",
	} {
		if want != "" {
			want = "OVERLOOK_HOME_HTTP=" + want
		}
		if got := HomeAdvice("overlook", host); got != want {
			t.Errorf("%q: %q, want %q", host, got, want)
		}
		// Following the advice works.
		if want != "" {
			_, value, _ := strings.Cut(want, "=")
			if p, err := ParsePlainHTTP("overlook", value); err != nil || !p.Allows(host) {
				t.Errorf("the advice for %q does not allow it: %v", host, err)
			}
		}
	}
}

func FuzzParsePlainHTTP(f *testing.F) {
	for _, seed := range []string{"true", "nas.local,100.64.0.0/10", "::/0", "a,b,c"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, value string) {
		p, err := ParsePlainHTTP("tidings", value)
		if err != nil && p != ThisMachine {
			t.Fatalf("%q failed open", value)
		}
		if err != nil || !p.AtHome() {
			return
		}
		for _, host := range []string{"", "8.8.8.8 ", "0.0.0.0", "::", "a b"} {
			if p.Allows(host) {
				t.Fatalf("%q allows %q", value, host)
			}
		}
	})
}

func TestPlainHTTPHosts(t *testing.T) {
	loopback := []string{"localhost", "LOCALHOST:80", "127.0.0.1", "127.9.9.9:1", "[::1]:8080", "[::1]", "::1", "::ffff:127.0.0.1"}
	home := []string{"10.0.0.1", "10.255.255.255:8086", "172.16.0.1", "172.31.255.255", "192.168.0.1:80", "[fd12::1]:8086", "[fc00::1]", "::ffff:192.168.1.2"}
	never := []string{"", "nas.local", "nas.local:8086", "home", "8.8.8.8", "172.15.255.255", "172.32.0.1", "192.169.0.1", "11.0.0.1", "169.254.1.1", "100.64.0.1", "0.0.0.0",
		"224.0.0.1", "[fe80::1]:80", "[fe80::1%eth0]", "[::1%eth0]:80", "::1%lo", "[fd12::1%eth0]:80", "[2001:db8::1]:80", "192.168.1", "0xc0a80101", "3232235777", "192.168.1.1.example.org", "192.168.1.1@8.8.8.8", "192.168.001.1", "localhost.example.org"}
	for _, host := range loopback {
		if !ThisMachine.Allows(host) || !HomeNetwork.Allows(host) {
			t.Errorf("refused %q", host)
		}
	}
	for _, host := range home {
		if ThisMachine.Allows(host) || !HomeNetwork.Allows(host) {
			t.Errorf("home address %q: this machine %v, home %v", host, ThisMachine.Allows(host), HomeNetwork.Allows(host))
		}
	}
	for _, host := range never {
		if ThisMachine.Allows(host) || HomeNetwork.Allows(host) {
			t.Errorf("allowed %q", host)
		}
	}
}

// Whatever the address, home mode adds only private ones, and both ways of
// asking agree.
func TestPlainHTTPProperties(t *testing.T) {
	check := func(ip netip.Addr) bool {
		private := ip.Unmap().IsPrivate()
		host := ip.String()
		if ip.Is6() {
			host = "[" + host + "]"
		}
		return HomeNetwork.AllowsIP(ip) == (private || ip.Unmap().IsLoopback()) && ThisMachine.AllowsIP(ip) == ip.Unmap().IsLoopback() &&
			HomeNetwork.Allows(host+":80") == HomeNetwork.AllowsIP(ip) && HomeNetwork.Allows(host) == HomeNetwork.AllowsIP(ip)
	}
	if err := quick.Check(func(a [4]byte) bool { return check(netip.AddrFrom4(a)) }, &quick.Config{MaxCount: 5000}); err != nil {
		t.Error(err)
	}
	if err := quick.Check(func(a [16]byte, local bool) bool {
		if local {
			a[0] = 0xfd
		}
		return check(netip.AddrFrom16(a))
	}, &quick.Config{MaxCount: 5000}); err != nil {
		t.Error(err)
	}
}

func TestHomeNetworkIsOffUntilAllowed(t *testing.T) {
	q, _ := testRequest()
	q.From = homeReader
	form := allowForm(q)
	p, _ := provider(t, nil)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"page": serve(p, http.MethodGet, Path+"?"+q.Values().Encode(), nil, "X-Member", "a"),
		"form": post(p, "a", form),
	} {
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "TIDINGS_HOME_HTTP=true") || strings.Contains(w.Body.String(), "<form") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	// A name is advised only when it can belong to a home.
	for from, advised := range map[string]string{"http://nas.local:8086": "TIDINGS_HOME_HTTP=nas.local", "http://evil.example": ""} {
		q.From = from
		body := serve(p, http.MethodGet, Path+"?"+q.Values().Encode(), nil, "X-Member", "a").Body.String()
		if strings.Contains(body, "HOME_HTTP") != (advised != "") || !strings.Contains(body, advised) || strings.Contains(body, "evil.example") {
			t.Errorf("%s: %s", from, body)
		}
	}
	// The app itself opened over plain HTTP on the network.
	q.From = reader
	w := serve(p, http.MethodPost, Path, strings.NewReader(allowForm(q).Encode()), "Content-Type", "application/x-www-form-urlencoded", "X-Member", "a", "Origin", "http://192.168.1.30:8085")
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "TIDINGS_HOME_HTTP=true") {
		t.Errorf("plain app: %d %s", w.Code, w.Body)
	}
	if _, err := (&Flows{}).Begin("me", "overlook", "tidings", "http://192.168.1.30:8085", reader); err == nil {
		t.Error("began a connection to a plain address")
	}
	if _, err := (&Flows{}).Begin("me", "overlook", "tidings", "https://a.example", homeReader); err == nil {
		t.Error("began a connection from a plain address")
	}
}

func TestHomeNetworkConnection(t *testing.T) {
	const app = "http://192.168.1.30:8085"
	p, _ := provider(t, func(c *Config) { c.PlainHTTP = HomeNetwork })
	flows := &Flows{PlainHTTP: HomeNetwork}
	target, err := flows.Begin("me", "overlook", "tidings", app, homeReader)
	if err != nil {
		t.Fatal(err)
	}
	w := serve(p, http.MethodGet, target, nil, "X-Member", "a")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Not encrypted.") || !strings.Contains(w.Body.String(), homeReader) || !strings.Contains(w.Header().Get("Content-Security-Policy"), homeReader) {
		t.Fatalf("page: %d %v %s", w.Code, w.Header(), w.Body)
	}
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	q, err := HomeNetwork.ParseRequest(u.Query())
	if err != nil {
		t.Fatal(err)
	}
	w = serve(p, http.MethodPost, app+Path, strings.NewReader(allowForm(q).Encode()), "Content-Type", "application/x-www-form-urlencoded", "X-Member", "a", "Origin", app)
	back, err := url.Parse(w.Header().Get("Location"))
	if err != nil || !strings.HasPrefix(back.String(), homeReader+ReturnPath+"?") {
		t.Fatalf("approval: %d %q", w.Code, w.Header().Get("Location"))
	}
	flow, code, err := flows.Return("me", back.Query())
	if err != nil {
		t.Fatal(err)
	}
	// The client reaches the provider at the home address through a stand-in.
	client := Client{PlainHTTP: HomeNetwork, HTTP: &http.Client{Transport: roundTrip(func(r *http.Request) *http.Response {
		if r.URL.Host != "192.168.1.30:8085" || r.URL.Scheme != "http" {
			t.Errorf("sent to %s", r.URL)
		}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w.Result()
	})}}
	access, err := client.Exchange(t.Context(), flow, code)
	if err != nil || access.Key != testKey {
		t.Fatalf("exchange: %v %v", access, err)
	}
	client.PlainHTTP = ThisMachine
	if err := client.End(t.Context(), app, access.Key); err == nil {
		t.Error("sent a key over plain HTTP without permission")
	}
}

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func TestOnlyExposedConnectionsAreWarnedAbout(t *testing.T) {
	for _, test := range []struct {
		name, from, app string
		secure, warns   bool
	}{
		{"both private", reader, "https://news.example", true, false},
		{"plain reader", homeReader, "https://news.example", true, true},
		{"plain app", reader, "http://192.168.1.30:8085", false, true},
		{"app behind HTTPS at a private address", reader, "http://192.168.1.30:8085", true, false},
		{"this machine", "http://127.0.0.1:8086", "http://localhost:8085", false, false},
	} {
		p, _ := provider(t, func(c *Config) {
			c.PlainHTTP = HomeNetwork
			c.Secure = func(*http.Request) bool { return test.secure }
		})
		q, _ := testRequest()
		q.From = test.from
		w := serve(p, http.MethodGet, test.app+Path+"?"+q.Values().Encode(), nil, "X-Member", "a")
		if warns := strings.Contains(w.Body.String(), "Not encrypted."); w.Code != http.StatusOK || warns != test.warns {
			t.Errorf("%s: %d, warns %v", test.name, w.Code, warns)
		}
	}
}

func TestSignInKeepsAHomeRequest(t *testing.T) {
	q, _ := testRequest()
	q.From = homeReader
	for mode, want := range map[PlainHTTP]string{HomeNetwork: Path + "?" + q.Values().Encode(), ThisMachine: "/"} {
		p, _ := provider(t, func(c *Config) { c.PlainHTTP = mode })
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "tidings_connect", Value: url.QueryEscape(q.Values().Encode())}) // #nosec G124 -- a request cookie in a test
		if got := p.AfterSignIn(r, "/"); got != want {
			t.Errorf("%v: %q", mode, got)
		}
	}
}
