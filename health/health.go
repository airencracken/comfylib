// SPDX-License-Identifier: AGPL-3.0-or-later

// Package health serves the standard Comfyware health endpoint and checks it
// from another service. An app is healthy when GET /healthz answers HTTP 200
// with the body "ok". The response may carry the app's version in the
// Comfyware-Version header.
package health

import (
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
)

const (
	// Path is where every Comfyware app serves its health check.
	Path = "/healthz"
	// VersionHeader carries the app's release version on health responses.
	VersionHeader = "Comfyware-Version"
	// MaxVersion is the longest version a health response may carry.
	MaxVersion = 32
)

// ErrVersion reports a version that cannot be sent in VersionHeader.
var ErrVersion = errors.New("health: a version is 1 to 32 letters, digits, dots, plus or minus signs, starting with a letter or digit")

var versionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,31}$`)

// ValidVersion reports whether version may be sent in VersionHeader, such as
// "0.14.0", "v1.2.3" or "1.0.0-rc.1+build.5". Spaces, control characters and
// anything longer than MaxVersion are refused, so a header can never carry
// more than a short, plain release name.
func ValidVersion(version string) bool {
	return versionPattern.MatchString(version)
}

// Handler answers GET and HEAD for Path. A healthy app answers 200 with
// "ok\n"; when ready returns an error it answers 503 with "unavailable\n" and
// never reveals the error. ready may be nil when there is nothing to check,
// and should be cheap, such as a database ping. Other methods get 405.
//
// version is sent in VersionHeader on every answer. Pass "" to send none, for
// example in development builds. A version that fails ValidVersion returns
// ErrVersion, so a malformed build setting fails at startup rather than
// sending a header Overlook would ignore.
func Handler(version string, ready func(context.Context) error) (http.Handler, error) {
	if version != "" && !ValidVersion(version) {
		return nil, ErrVersion
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := w.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Type", "text/plain; charset=utf-8")
		header.Set("X-Content-Type-Options", "nosniff")
		if version != "" {
			header.Set(VersionHeader, version)
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			header.Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = io.WriteString(w, "method not allowed\n")
			return
		}
		if ready != nil {
			if err := ready(r.Context()); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, "unavailable\n")
				return
			}
		}
		_, _ = io.WriteString(w, "ok\n")
	}), nil
}
