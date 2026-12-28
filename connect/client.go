// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/airencracken/comfylib/plaintext"
	"github.com/airencracken/comfylib/suite"
	"github.com/airencracken/comfylib/token"
)

const maxFlows = 1024

var (
	// ErrFlow reports a return that does not match a connection this member
	// started: expired, already used, or started by somebody else.
	ErrFlow = errors.New("connect: no such connection was started")
	// ErrDenied reports that the member pressed Cancel.
	ErrDenied = errors.New("connect: the member said no")
	// ErrUnavailable reports an app that could not be reached.
	ErrUnavailable = errors.New("connect: the app could not be reached")
	// ErrUnsupported reports an address that is not an app with [Provider].
	ErrUnsupported = errors.New("connect: that address is not an app that can connect")
	// ErrBusy reports too many connections waiting for approval.
	ErrBusy = errors.New("connect: too many connections are waiting")
)

// Flow is one connection on its way.
type Flow struct {
	// App is the suite ID of the app being connected.
	App string
	// Base is the app's address and From the reader's own origin.
	Base, From string

	owner, verifier string
	expires         time.Time
}

// Flows remembers the connections members have started. The zero value is
// ready, and it is safe for concurrent use.
type Flows struct {
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// PlainHTTP says where connections may go without HTTPS.
	PlainHTTP PlainHTTP

	mu    sync.Mutex
	flows map[string]Flow
}

func (f *Flows) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// Begin starts connecting app at base for owner, a value only this member's
// session can produce, and returns the address to send the browser to.
func (f *Flows) Begin(owner, reader, app, base, from string) (string, error) {
	target, err := f.PlainHTTP.address(base)
	if err != nil {
		return "", err
	}
	origin, err := f.PlainHTTP.Origin(from)
	if err != nil || owner == "" || (suite.App{ID: app}).Name() == "" {
		return "", ErrRequest
	}
	verifier, state := newSecret(), newSecret()
	now := f.now()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.flows == nil {
		f.flows = map[string]Flow{}
	}
	for digest, flow := range f.flows {
		// Starting again replaces this member's earlier try for the app.
		if !now.Before(flow.expires) || flow.owner == owner && flow.App == app {
			delete(f.flows, digest)
		}
	}
	if len(f.flows) >= maxFlows {
		return "", ErrBusy
	}
	f.flows[token.Hash(state)] = Flow{App: app, Base: target.String(), From: origin, owner: owner, verifier: verifier, expires: now.Add(FlowLifetime)}
	request := Request{Reader: reader, From: origin, State: state, Challenge: challenge(verifier)}
	target.Path += Path
	target.RawQuery = request.Values().Encode()
	return target.String(), nil
}

// Return matches the browser's return with the flow owner started and spends
// it. It returns the code to exchange, or ErrDenied with the flow when the
// member said no. A return for somebody else's flow leaves that flow alone.
func (f *Flows) Return(owner string, query url.Values) (Flow, string, error) {
	state, code := query.Get("state"), query.Get("code")
	if len(query["state"]) != 1 || !secret(state) {
		return Flow{}, "", ErrFlow
	}
	digest := token.Hash(state)
	f.mu.Lock()
	defer f.mu.Unlock()
	flow, ok := f.flows[digest]
	if !ok || !token.Equal(flow.owner, owner) {
		return Flow{}, "", ErrFlow
	}
	delete(f.flows, digest)
	switch {
	case !f.now().Before(flow.expires):
		return Flow{}, "", ErrFlow
	case len(query["iss"]) != 1 || query.Get("iss") != origin(flow.Base):
		// The member approved at another address than the app was asked at:
		// its server could spend the code and verifier there itself.
		return Flow{}, "", ErrFlow
	case query.Get("error") == Denied:
		return flow, "", ErrDenied
	case len(query["code"]) != 1 || !secret(code):
		return Flow{}, "", ErrFlow
	}
	return flow, code, nil
}

// origin is the scheme and host of an address Begin has checked.
func origin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// Client talks to apps, server to server. Every base address must come from
// whoever runs the reader, never from an ordinary member: apps often live on
// private addresses, so the client does not refuse those. It uses no proxy, follows no
// redirects and bounds every reply. The zero value is ready.
type Client struct {
	// HTTP replaces the client in tests.
	HTTP *http.Client
	// PlainHTTP says where codes and keys may go without HTTPS.
	PlainHTTP PlainHTTP
}

var defaultClient = sync.OnceValue(func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.MaxResponseHeaderBytes = 16 << 10
	return &http.Client{Transport: transport, Timeout: 6 * time.Second,
		// A redirect could carry a code or a key somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
})

func (c Client) send(ctx context.Context, method, base, path, bearer string, body any) (int, []byte, error) {
	target, err := c.PlainHTTP.address(base)
	if err != nil {
		return 0, nil, err
	}
	target.Path += path
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), reader)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Comfyware")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	client := c.HTTP
	if client == nil {
		client = defaultClient()
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, ErrUnavailable // the error could name the address
	}
	defer func() { _ = response.Body.Close() }() // read-only; nothing to lose
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxJSON+1))
	if err != nil {
		return 0, nil, ErrUnavailable
	}
	media, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if len(raw) > maxJSON || response.StatusCode != http.StatusNoContent && (err != nil || media != "application/json") {
		return response.StatusCode, nil, nil
	}
	return response.StatusCode, raw, nil
}

// About asks which app answers at base. It returns the suite ID, or
// ErrUnsupported for anything that is not an app with this package.
func (c Client) About(ctx context.Context, base string) (string, error) {
	status, raw, err := c.send(ctx, http.MethodGet, base, AboutPath, "", nil)
	if err != nil {
		return "", err
	}
	var reply about
	if status != http.StatusOK || json.Unmarshal(raw, &reply) != nil || reply.Connect != Version || (suite.App{ID: reply.App}).Name() == "" {
		return "", ErrUnsupported
	}
	return reply.App, nil
}

// Access is a connection's key and whose account it reads.
type Access struct{ Username, Key string }

// Exchange trades a code for the member's key. A Problem carries the app's
// own words for a refusal.
func (c Client) Exchange(ctx context.Context, flow Flow, code string) (Access, error) {
	status, raw, err := c.send(ctx, http.MethodPost, flow.Base, TokenPath, "", tradeRequest{Code: code, Verifier: flow.verifier, From: flow.From})
	if err != nil {
		return Access{}, err
	}
	if status != http.StatusOK {
		var reply refusal
		if json.Unmarshal(raw, &reply) == nil && status < 500 && reply.Message != "" {
			return Access{}, Problem(line(reply.Message, 200))
		}
		return Access{}, ErrUnavailable
	}
	var reply tradeReply
	if json.Unmarshal(raw, &reply) != nil || reply.App != flow.App || !keyShape(reply.Key) {
		return Access{}, ErrUnsupported
	}
	return Access{Username: line(reply.Username, 64), Key: reply.Key}, nil
}

// End asks the app to delete key. The reader forgets the key either way.
func (c Client) End(ctx context.Context, base, key string) error {
	status, _, err := c.send(ctx, http.MethodPost, base, EndPath, key, nil)
	if err != nil {
		return err
	}
	if status != http.StatusNoContent {
		return ErrUnavailable
	}
	return nil
}

func keyShape(key string) bool {
	return len(key) >= 32 && len(key) <= 128 && strings.Trim(key, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func line(raw string, limit int) string { return plaintext.Line(raw, limit) }
