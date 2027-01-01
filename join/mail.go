// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/plaintext"
	"github.com/airencracken/comfylib/smtp"
)

// Mail is one email telling an owner about a new request.
type Mail struct {
	// To is the owner's bare address. Required.
	To string
	// Site names the app or household. Required.
	Site string
	// Queue is the absolute http or https address of the owners' queue.
	// Required.
	Queue string
	// Request is the new request.
	Request Request
	// From names where the request came from, such as "Alice’s link to
	// Rivers return". Blank leaves the line out.
	From string
	// Waiting is how many requests wait now, including this one.
	Waiting int
	// Times formats dates; the zero value uses UTC.
	Times displaytime.Formatter
}

// OwnerMail builds the plain-text email for an app to send with its own
// mailer, for example from Config.Notify. The requester's message is quoted
// line by line and the username and site are cut to one line, so nothing a
// stranger types can add headers or pass as the app's own words. The email
// carries no approve link that works by itself: the owner decides in the
// app, signed in.
func OwnerMail(m Mail) (smtp.Message, error) {
	queue, err := url.Parse(m.Queue)
	if err != nil || (queue.Scheme != "https" && queue.Scheme != "http") || queue.Host == "" || queue.User != nil ||
		strings.ContainsFunc(m.Queue, func(r rune) bool { return r <= ' ' || r == 0x7f || unicode.IsSpace(r) }) {
		return smtp.Message{}, fmt.Errorf("join: the queue address must be an absolute http or https URL: %w", ErrConfig)
	}
	site := plaintext.Line(m.Site, 60)
	name := plaintext.Line(m.Request.Username, MaxUsername)
	if m.To == "" || site == "" || name == "" {
		return smtp.Message{}, fmt.Errorf("join: an owner email needs an address, a site and a username: %w", ErrConfig)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s asked to join %s on %s.\n\n", name, site, m.Times.Stamp(m.Request.Requested))
	if from := plaintext.Line(m.From, maxFrom); from != "" {
		fmt.Fprintf(&b, "They came from %s.\n\n", from)
	}
	b.WriteString(quoted(m.Request.Message))
	fmt.Fprintf(&b, "Sign in to approve or decline the request:\n%s\n\n", queue.String())
	waiting := "1 request is"
	if m.Waiting > 1 {
		waiting = strconv.Itoa(m.Waiting) + " requests are"
	}
	fmt.Fprintf(&b, "%s waiting. A request nobody answers is deleted on %s.\n", waiting, m.Times.Date(m.Request.Expires()))
	b.WriteString("Replying to this email does not approve anybody.\n")
	return smtp.Message{To: m.To, Subject: "Request to join " + site + " from " + plaintext.Line(name, 32), Body: b.String()}, nil
}

// quoted is the requester's message, every line marked as theirs.
func quoted(message string) string {
	if message == "" {
		return "They left no message.\n\n"
	}
	var b strings.Builder
	b.WriteString("Their message:\n\n")
	for line := range strings.SplitSeq(message, "\n") {
		b.WriteString(strings.TrimRight("> "+line, " ") + "\n")
	}
	return b.String() + "\n"
}
