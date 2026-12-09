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
	"net/url"
	"strings"
	"time"
)

const (
	// DefaultTimeout bounds one whole check: connecting, TLS, redirects and
	// reading the answer.
	DefaultTimeout = 5 * time.Second
	// MaxRedirects is how many same-origin redirects a check follows.
	MaxRedirects = 3
	// MaxHeaderBytes caps the response headers a check reads.
	MaxHeaderBytes = 16 << 10
	// MaxBodyBytes caps the response body a check reads. "ok" with a line
	// ending fits many times over; anything longer is not a health answer.
	MaxBodyBytes = 64
)

var (
	// ErrOrigin reports an address that is not an http or https origin.
	ErrOrigin = errors.New("health: the address must be an http or https origin without credentials")
	// ErrOffOrigin reports a redirect to another scheme, host or port.
	ErrOffOrigin = errors.New("health: redirected off the checked origin")
	// ErrTooManyRedirects reports more than MaxRedirects redirects.
	ErrTooManyRedirects = errors.New("health: too many redirects")
	// ErrBodyTooLarge reports a body longer than MaxBodyBytes.
	ErrBodyTooLarge = errors.New("health: the response was larger than a health answer")
	// ErrUnexpectedBody reports a 200 answer whose body is not "ok".
	ErrUnexpectedBody = errors.New("health: the response was not ok")
)

// StatusError reports a health answer with a status other than 200.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("health: answered HTTP %d", e.Code) }

// ClientOptions configures a Client. The zero value is ready to use.
type ClientOptions struct {
	// Timeout bounds each check. Zero means DefaultTimeout.
	Timeout time.Duration
	// UserAgent is sent with each check. Empty means "Comfyware health check".
	UserAgent string
	// RootCAs replaces the system roots, for tests or a private CA.
	RootCAs *x509.CertPool
}

// Client checks the health endpoint of operator-configured origins. It
// never uses a proxy, sends no cookies, follows at most MaxRedirects
// redirects and only within the same scheme, host and port, and reads at most
// MaxHeaderBytes of headers and MaxBodyBytes of body. A Client is safe for
// concurrent use.
//
// The client trusts the origin it is given: it does not refuse private
// addresses, because a health check usually targets the operator's own
// network. Never pass it an address taken from a request.
type Client struct {
	http      *http.Client
	timeout   time.Duration
	userAgent string
}

// Result describes a healthy answer.
type Result struct {
	// Version is the VersionHeader value, or "" when it was missing or
	// failed ValidVersion.
	Version string
	// Elapsed is the time from sending the request to reading the body.
	Elapsed time.Duration
}

// NewClient returns a Client with the hardened transport described above.
func NewClient(options ClientOptions) *Client {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	userAgent := options.UserAgent
	if userAgent == "" {
		userAgent = "Comfyware health check"
	}
	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		Proxy:                  nil, // straight to the configured origin, never through a proxy
		DialContext:            dialer.DialContext,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: options.RootCAs},
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		MaxResponseHeaderBytes: MaxHeaderBytes,
		DisableCompression:     true,
		MaxIdleConnsPerHost:    1,
		IdleConnTimeout:        2 * time.Minute,
	}
	return &Client{
		timeout:   timeout,
		userAgent: userAgent,
		http: &http.Client{
			Transport:     transport,
			CheckRedirect: sameOrigin,
		},
	}
}

func sameOrigin(req *http.Request, via []*http.Request) error {
	if len(via) > MaxRedirects {
		return ErrTooManyRedirects
	}
	first := via[0].URL
	if req.URL.Scheme != first.Scheme || !strings.EqualFold(req.URL.Host, first.Host) {
		return ErrOffOrigin
	}
	return nil
}

// Endpoint returns the health URL for an origin such as
// "https://photos.example.com". Only the scheme, host and port are used; any
// path is ignored, because apps serve Path at the root of their origin.
// Credentials, a missing host and other schemes return ErrOrigin.
func Endpoint(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" ||
		u.User != nil || u.Opaque != "" {
		return "", ErrOrigin
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: Path}).String(), nil
}

// Check requests Path at origin. It returns a Result and nil error only for
// HTTP 200 with the body "ok" (surrounding whitespace allowed). Otherwise the
// error is ErrOrigin, ErrOffOrigin, ErrTooManyRedirects, ErrBodyTooLarge,
// ErrUnexpectedBody, a *StatusError or a transport error such as a timeout;
// test with errors.Is and errors.As. Errors never include response data.
func (c *Client) Check(ctx context.Context, origin string) (Result, error) {
	endpoint, err := Endpoint(origin)
	if err != nil {
		return Result{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
	if err != nil {
		return Result{}, ErrOrigin
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "text/plain")
	started := time.Now()
	response, err := c.http.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(response.Body, MaxBodyBytes+1))
	elapsed := time.Since(started)
	switch {
	case err != nil:
		return Result{}, err
	case len(body) > MaxBodyBytes:
		return Result{}, ErrBodyTooLarge
	case response.StatusCode != http.StatusOK:
		return Result{}, &StatusError{Code: response.StatusCode}
	case strings.TrimSpace(string(body)) != "ok":
		return Result{}, ErrUnexpectedBody
	}
	result := Result{Elapsed: elapsed}
	if version := response.Header.Get(VersionHeader); ValidVersion(version) {
		result.Version = version
	}
	return result, nil
}
