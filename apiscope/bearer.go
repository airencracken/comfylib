// SPDX-License-Identifier: AGPL-3.0-or-later

package apiscope

import (
	"errors"
	"net/http"
	"strings"

	"github.com/airencracken/comfylib/token"
)

// MaxTokenLen bounds a presented token. Every Comfyware token is far shorter;
// anything longer is refused before an app looks it up.
const MaxTokenLen = 512

var (
	// ErrNoToken reports that the request carried no bearer token.
	ErrNoToken = errors.New("no bearer token")
	// ErrMalformedToken reports a token that was presented but cannot be one
	// the app issued: wrong shape, repeated or conflicting headers, or too long.
	ErrMalformedToken = errors.New("malformed bearer token")
)

// Bearer reads an API token from a request.
//
// The token travels as "Authorization: Bearer <token>" (RFC 6750 section
// 2.1). The scheme is matched without regard to case, as RFC 9110 requires,
// and the token must be a single token68 value. An Authorization header with
// another scheme, such as Basic credentials added by a reverse proxy, is not
// a bearer token and is ignored rather than refused.
//
// The header shapes the apps already accept map onto it like this:
//
//   - Imvault: Bearer{Header: "X-API-Key", Shape: Prefixed("imv")}
//   - Tidings: Bearer{Shape: a check for "tds_" and 64 hex digits}
//   - Overlook terminal tokens: Bearer{Shape: a check for 64 lowercase hex digits}
type Bearer struct {
	// Header optionally names a second header that carries the bare token,
	// such as "X-API-Key". A request that sends a bearer token in both places
	// is refused as ambiguous, even when the two agree.
	Header string
	// Shape reports whether a token could be one the app issued. A token that
	// fails it is malformed and is never looked up. Nil accepts any token68.
	Shape func(string) bool
}

// Token returns the presented token. It returns ErrNoToken when none was sent
// and ErrMalformedToken when one was sent that cannot be valid; both mean
// the request is unauthenticated, but only the second earns
// error="invalid_token" in the challenge.
func (b Bearer) Token(r *http.Request) (string, error) {
	fromAuth, err := authorizationToken(r.Header.Values("Authorization"))
	if err != nil {
		return "", err
	}
	fromHeader := ""
	if b.Header != "" {
		values := r.Header.Values(b.Header)
		switch {
		case len(values) > 1:
			return "", ErrMalformedToken
		case len(values) == 1:
			fromHeader = strings.Trim(values[0], " \t")
			if fromHeader == "" {
				return "", ErrMalformedToken
			}
		}
	}
	presented := fromAuth
	switch {
	case fromAuth != "" && fromHeader != "":
		return "", ErrMalformedToken
	case fromHeader != "":
		presented = fromHeader
	case fromAuth == "":
		return "", ErrNoToken
	}
	if !token68(presented) || (b.Shape != nil && !b.Shape(presented)) {
		return "", ErrMalformedToken
	}
	return presented, nil
}

// Presented reports whether the request tried to send a bearer token at all,
// well-formed or not.
func (b Bearer) Presented(r *http.Request) bool {
	_, err := b.Token(r)
	return !errors.Is(err, ErrNoToken)
}

// authorizationToken returns the token from a single Bearer Authorization
// header, "" when there is no Bearer header, or ErrMalformedToken.
func authorizationToken(values []string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	if len(values) > 1 {
		return "", ErrMalformedToken
	}
	value := strings.Trim(values[0], " \t")
	scheme, rest, _ := strings.Cut(value, " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return "", nil
	}
	rest = strings.TrimLeft(rest, " ")
	if rest == "" {
		return "", ErrMalformedToken
	}
	return rest, nil
}

// token68 reports whether value is a single RFC 9110 token68 of bounded length.
func token68(value string) bool {
	if value == "" || len(value) > MaxTokenLen {
		return false
	}
	end := len(value)
	for end > 0 && value[end-1] == '=' {
		end--
	}
	if end == 0 {
		return false
	}
	for i := 0; i < end; i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '.', c == '_', c == '~', c == '+', c == '/':
		default:
			return false
		}
	}
	return true
}

// Prefixed returns a Shape for keys minted by token.NewPrefixed with the
// given scheme, such as Imvault's "imv_<prefix>_<secret>".
func Prefixed(scheme string) func(string) bool {
	return func(presented string) bool {
		_, ok := token.SplitPrefixed(scheme, presented)
		return ok
	}
}
