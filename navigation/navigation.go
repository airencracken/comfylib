// SPDX-License-Identifier: AGPL-3.0-or-later

// Package navigation carries return locations between a list and its details.
package navigation

import (
	"net/url"
	"strings"
	"unicode"
)

// Local parses a root-relative URL without encoded path separators, dot
// segments, or control characters. Callers apply their own route and anchor rules.
func Local(raw string) *url.URL {
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.ContainsRune(raw, '\\') || strings.ContainsFunc(raw, unicode.IsControl) {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host != "" || u.EscapedPath() != u.Path || strings.Contains(u.Path, "//") {
		return nil
	}
	for part := range strings.SplitSeq(u.Path, "/") {
		if part == "." || part == ".." {
			return nil
		}
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil || strings.ContainsFunc(u.Fragment, unicode.IsControl) {
		return nil
	}
	return u
}

// Anchor returns the list URL with fragment as its row anchor.
func Anchor(list, fragment string) string {
	u := Local(list)
	if u == nil {
		return ""
	}
	u.Fragment, u.RawFragment = fragment, ""
	return u.String()
}

// Link carries a validated return location in a same-site destination. Any
// existing anchor on the destination is retained.
func Link(destination, returnTo string) string {
	target := Local(destination)
	if target == nil {
		return ""
	}
	if Local(returnTo) == nil {
		return destination
	}
	q := target.Query()
	q.Set("return_to", returnTo)
	target.RawQuery = q.Encode()
	return target.String()
}

// Return reads a single return_to value from a query or form. Callers apply
// their own route and anchor rules to the result.
func Return(values url.Values) *url.URL {
	if input := values["return_to"]; len(input) == 1 {
		return Local(input[0])
	}
	return nil
}
