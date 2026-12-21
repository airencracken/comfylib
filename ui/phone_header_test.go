// SPDX-License-Identifier: AGPL-3.0-or-later

package ui_test

import (
	"regexp"
	"strings"
	"testing"
)

// The wrapper must not exist as far as wide screens are concerned, and every
// phone rule must need the wrapper, so older headers keep their layout.
func TestPhoneHeaderStylesAreScoped(t *testing.T) {
	css := asset(t, "components.css")
	if !strings.Contains(css, "\n.comfy-nav-links { display: contents; }\n@media(max-width: 760px) {\n") {
		t.Fatal("header links must keep the app's own layout on a wide screen")
	}
	_, phone, _ := strings.Cut(css, "/* App headers.")
	rules := regexp.MustCompile(`(?m)^  ([^{}\n]+) \{`).FindAllStringSubmatch(phone, -1)
	if len(rules) < 10 {
		t.Fatalf("found only %d phone header rules", len(rules))
	}
	for _, rule := range rules {
		if !strings.Contains(rule[1], ".comfy-nav-links") {
			t.Errorf("%q would restyle a header without the wrapper", rule[1])
		}
	}
	if !strings.Contains(phone, "and (forced-colors: none) {") {
		t.Error("the drawn symbol must give way to words in forced colors")
	}
}
