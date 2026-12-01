// SPDX-License-Identifier: AGPL-3.0-or-later

package navigation

import (
	"net/url"
	"testing"
)

func TestReturnLinkRoundTrip(t *testing.T) {
	list := Anchor("/search?q=ham+radio&page=2", "story-42")
	if list != "/search?q=ham+radio&page=2#story-42" {
		t.Fatal(list)
	}
	target := Local(Link("/posts/42?view=full#reply-5", list))
	if target == nil || target.Fragment != "reply-5" || target.Query().Get("view") != "full" {
		t.Fatalf("lost detail context: %v", target)
	}
	if back := Return(target.Query()); back == nil || back.String() != list {
		t.Fatalf("lost list context: %v", back)
	}
}

func TestRejectUnsafeReturns(t *testing.T) {
	for _, raw := range []string{
		"https://example.org/", "//example.org/", "///example.org/", "foo", "/%2f/example.org",
		"/%5c/example.org", "/a/%2e%2e//example.org", "/../x", "/a//b", "/\\example.org",
		"/?q=%", "/?q=a;b", "/#%00", "/\t", "/\n", "/a%20b", "/a%00b",
	} {
		if Local(raw) != nil || Return(url.Values{"return_to": {raw}}) != nil || Link("/detail", raw) != "/detail" {
			t.Errorf("accepted return %q", raw)
		}
	}
	if Return(url.Values{"return_to": {"/one", "/two"}}) != nil || Link("//example.org", "/list") != "" {
		t.Fatal("accepted an ambiguous return or an external destination")
	}
}

func FuzzLinkRoundTrip(f *testing.F) {
	f.Add("日本語 & radio", "row-9")
	f.Add("text # fragment", "row-1")
	f.Fuzz(func(t *testing.T, query, row string) {
		list := url.URL{Path: "/search", RawQuery: url.Values{"q": {query}}.Encode()}
		target := Anchor(list.String(), row)
		link := Local(Link("/detail#reply-9", target))
		if link == nil || link.Fragment != "reply-9" {
			t.Fatal("lost the detail fragment")
		}
		if Local(target) != nil && Return(link.Query()).String() != target {
			t.Fatal("lost the return URL")
		}
	})
}
