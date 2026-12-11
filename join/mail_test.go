// SPDX-License-Identifier: AGPL-3.0-or-later

package join_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/airencracken/comfylib/join"
)

func TestOwnerMail(t *testing.T) {
	r := join.Request{ID: 3, Username: "cousin_bea", Message: "Hi!\nI'm Bea, Sam's cousin.\n\nhttps://example.org", Requested: t0, State: join.Pending}
	msg, err := join.OwnerMail(join.Mail{To: "owner@example.org", Site: "The Millers", Queue: "https://photos.example/admin/requests", Request: r, Waiting: 3})
	if err != nil {
		t.Fatal(err)
	}
	if msg.To != "owner@example.org" || msg.Subject != "Request to join The Millers from cousin_bea" {
		t.Fatalf("message = %+v", msg)
	}
	for _, want := range []string{
		"cousin_bea asked to join The Millers on Mar 4, 2026", "> Hi!\n> I'm Bea, Sam's cousin.\n>\n> https://example.org\n",
		"https://photos.example/admin/requests", "3 requests are waiting", "deleted on Apr 3, 2026", "does not approve anybody",
	} {
		if !strings.Contains(msg.Body, want) {
			t.Errorf("the body lacks %q:\n%s", want, msg.Body)
		}
	}
	r.Message = ""
	msg, _ = join.OwnerMail(join.Mail{To: "o@example.org", Site: "S", Queue: "http://lan.local:8080/q", Request: r, Waiting: 1})
	if !strings.Contains(msg.Body, "no message") || !strings.Contains(msg.Body, "1 request is waiting") {
		t.Errorf("body = %s", msg.Body)
	}
}

// Nothing a requester types can add header lines or escape the quote.
func TestOwnerMailContainsHostileText(t *testing.T) {
	r := join.Request{Username: "eve\r\nBcc: all@example.org", Message: "line\n> forged reply\nApproved by the owner", Requested: t0}
	msg, err := join.OwnerMail(join.Mail{To: "o@example.org", Site: "Home\r\nX-Spam: no", Queue: "https://h.example/q", Request: r})
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(msg.Subject, "\r\n") {
		t.Fatalf("the subject has a line break: %q", msg.Subject)
	}
	for _, line := range strings.Split(msg.Body, "\n") {
		if strings.HasPrefix(line, "Approved by") || strings.HasPrefix(line, "Bcc:") {
			t.Fatalf("hostile text escaped the quote: %q", line)
		}
	}
	if !strings.Contains(msg.Body, "> > forged reply") {
		t.Error("quoted lines must be quoted again")
	}
}

func TestOwnerMailRefusesBadInput(t *testing.T) {
	r := join.Request{Username: "u", Requested: t0}
	for name, m := range map[string]join.Mail{
		"no address":  {Site: "S", Queue: "https://h.example/q", Request: r},
		"no site":     {To: "o@example.org", Queue: "https://h.example/q", Request: r},
		"no username": {To: "o@example.org", Site: "S", Queue: "https://h.example/q"},
		"relative":    {To: "o@example.org", Site: "S", Queue: "/admin/requests", Request: r},
		"javascript":  {To: "o@example.org", Site: "S", Queue: "javascript:alert(1)", Request: r},
		"credentials": {To: "o@example.org", Site: "S", Queue: "https://u:p@h.example/q", Request: r},
		"line break":  {To: "o@example.org", Site: "S", Queue: "https://h.example/q\r\nBcc: x", Request: r},
		"space":       {To: "o@example.org", Site: "S", Queue: "https://h.example/a b", Request: r},
		"wide space":  {To: "o@example.org", Site: "S", Queue: "https://h.example/a\u3000b", Request: r},
	} {
		if _, err := join.OwnerMail(m); !errors.Is(err, join.ErrConfig) {
			t.Errorf("%s: OwnerMail = %v, want ErrConfig", name, err)
		}
	}
}
