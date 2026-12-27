// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// Path is where an app serves [Provider], under its own address.
	Path = "/connect"
	// AboutPath names the app, so a reader can check an address.
	AboutPath = Path + "/about"
	// TokenPath trades a code for a key, server to server.
	TokenPath = Path + "/token"
	// EndPath revokes the key it is presented, server to server.
	EndPath = Path + "/end"
	// ReturnPath is where a reader receives the browser. It is fixed, so an
	// app sends a browser nowhere else.
	ReturnPath = Path + "/return"

	// Version is the protocol version [AboutPath] reports.
	Version = 1
	// CodeLifetime is how long a code may wait to be traded.
	CodeLifetime = 2 * time.Minute
	// FlowLifetime is how long a member may take to approve a connection.
	FlowLifetime = 15 * time.Minute

	// secretLength is the length of every state, verifier, challenge and
	// code: 32 bytes in unpadded base64url.
	secretLength = 43
	maxOrigin    = 300
	maxJSON      = 8 << 10
)

// Denied is the error a browser returns with when the member said no.
const Denied = "access_denied"

// ErrRequest reports a connection request that no reader would make.
var ErrRequest = errors.New("connect: malformed connection request")

// Request is what a reader asks for, as the browser carries it.
type Request struct {
	// Reader is the suite ID of the asking app, such as "overlook".
	Reader string
	// From is the reader's origin, such as https://home.example.org.
	From string
	// State ties the browser's return to the member who asked.
	State string
	// Challenge is the SHA-256 of the verifier the reader kept.
	Challenge string
}

// Origin checks that raw is an address keys and codes may travel to, HTTPS or
// HTTP on this machine, and returns it as a bare origin.
func Origin(raw string) (string, error) {
	u, err := address(raw)
	if err != nil || u.Path != "" {
		return "", ErrRequest
	}
	return u.String(), nil
}

// address parses an app's address: HTTPS, or HTTP on loopback, without
// credentials, query or fragment. A single trailing slash is dropped.
func address(raw string) (*url.URL, error) {
	if raw == "" || len(raw) > maxOrigin || strings.IndexFunc(raw, notAddress) >= 0 {
		return nil, ErrRequest
	}
	u, err := url.Parse(raw)
	if err != nil || !bare(u) || !plainHost(u.Hostname()) || !validPort(u) || !trustworthy(u) {
		return nil, ErrRequest
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	// Browsers leave a default port out of an origin.
	if u.Scheme == "https" {
		u.Host = strings.TrimSuffix(u.Host, ":443")
	} else {
		u.Host = strings.TrimSuffix(u.Host, ":80")
	}
	if u.Path != "" && u.JoinPath().Path != u.Path {
		return nil, ErrRequest // dot segments
	}
	return u, nil
}

// notAddress reports runes an address never holds here; # would start a
// fragment, even an empty one that url.Parse drops.
func notAddress(r rune) bool { return r <= ' ' || r > '~' || r == '\\' || r == '#' }

// bare reports whether u is only a scheme, a host and perhaps a path.
func bare(u *url.URL) bool {
	return u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Opaque == ""
}

func validPort(u *url.URL) bool {
	port := u.Port()
	if port == "" {
		return !strings.HasSuffix(u.Host, ":")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

// plainHost accepts an IP address or a DNS name in ASCII.
func plainHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return !strings.Contains(host, "%")
	}
	return host != "" && len(host) <= 253 && strings.Trim(strings.ToLower(host), "abcdefghijklmnopqrstuvwxyz0123456789-.") == ""
}

// trustworthy reports whether nobody on the way can read what is sent to u.
func trustworthy(u *url.URL) bool {
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		ip, err := netip.ParseAddr(u.Hostname())
		return strings.EqualFold(u.Hostname(), "localhost") || err == nil && ip.Unmap().IsLoopback()
	}
	return false
}

// ParseRequest reads a request from an address or a form. Every field must be
// present exactly once.
func ParseRequest(values url.Values) (Request, error) {
	for _, name := range []string{"reader", "from", "state", "challenge"} {
		if len(values[name]) != 1 {
			return Request{}, ErrRequest
		}
	}
	from, err := Origin(values.Get("from"))
	q := Request{Reader: values.Get("reader"), From: from, State: values.Get("state"), Challenge: values.Get("challenge")}
	if err != nil || q.Reader != "overlook" || !secret(q.State) || !secret(q.Challenge) {
		return Request{}, ErrRequest
	}
	return q, nil
}

// Values is the request as an address or a form carries it.
func (q Request) Values() url.Values {
	return url.Values{"reader": {q.Reader}, "from": {q.From}, "state": {q.State}, "challenge": {q.Challenge}}
}

// returnTo is the address that takes the browser back to the reader. It names
// the app's own origin as the browser saw it (RFC 9207's iss), so a reader
// never hands a code to a server other than the one the member approved at.
func (q Request) returnTo(at string, result url.Values) string {
	result.Set("state", q.State)
	result.Set("iss", at)
	return q.From + ReturnPath + "?" + result.Encode()
}

func newSecret() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(raw)
}

// secret reports whether v has the shape newSecret and challenge produce.
func secret(v string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(v)
	return len(v) == secretLength && err == nil && len(raw) == 32
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}
