// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"html/template"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/navigation"
	"github.com/airencracken/comfylib/plaintext"
)

// Names of the request form's fields.
const (
	FieldUsername = "username"
	FieldPassword = "password"
	FieldConfirm  = "confirm"
	FieldMessage  = "message"
	// FieldRequest and FieldDecision are the queue form's fields.
	FieldRequest  = "request"
	FieldDecision = "decision"
)

// ParseForm reads a submitted request form. It never fails: Submit checks
// every field, and Form.HTML cleans what it shows again.
func ParseForm(values url.Values) Submission {
	return Submission{
		Username: values.Get(FieldUsername),
		Password: values.Get(FieldPassword),
		Confirm:  values.Get(FieldConfirm),
		Message:  values.Get(FieldMessage),
	}
}

// Action is what an owner decides.
type Action string

// The decisions an owner can make.
const (
	Approve Action = "approve"
	Decline Action = "decline"
)

// Decision is one owner's answer to one request.
type Decision struct {
	Key    Key
	Action Action
}

// maxRequestField is the longest FieldRequest value: a decimal id of at
// most 19 digits, a dot and a nonce.
const maxRequestField = 19 + 1 + NonceLength

// ParseDecision reads the queue form: FieldRequest is "ID.NONCE", the
// account id and the request's nonce, and FieldDecision is approve or
// decline. Anything else returns ErrDecision. The id may name anything; the
// Store acts only on a pending account whose nonce matches.
func ParseDecision(values url.Values) (Decision, error) {
	if len(values[FieldRequest]) != 1 || len(values[FieldDecision]) != 1 {
		return Decision{}, ErrDecision
	}
	key, err := parseRequestField(values.Get(FieldRequest))
	if err != nil {
		return Decision{}, err
	}
	action := Action(values.Get(FieldDecision))
	if action != Approve && action != Decline {
		return Decision{}, ErrDecision
	}
	return Decision{Key: key, Action: action}, nil
}

func parseRequestField(raw string) (Key, error) {
	if len(raw) > maxRequestField {
		return Key{}, ErrDecision
	}
	idText, nonce, ok := strings.Cut(raw, ".")
	if !ok || !ValidNonce(nonce) {
		return Key{}, ErrDecision
	}
	id, err := decimal(idText)
	if err != nil || id <= 0 {
		return Key{}, ErrDecision
	}
	return Key{ID: id, Nonce: nonce}, nil
}

// decimal parses a positive decimal number without sign or leading zeros.
func decimal(s string) (int64, error) {
	if s == "" || s[0] == '0' || strings.Trim(s, "0123456789") != "" {
		return 0, ErrDecision
	}
	return strconv.ParseInt(s, 10, 64)
}

// RequestField returns the FieldRequest value for a key.
func RequestField(k Key) string {
	return strconv.FormatInt(k.ID, 10) + "." + k.Nonce
}

// Form is the request form. It works without JavaScript and posts to Action.
type Form struct {
	// Action is the root-relative path the form posts to. Required.
	Action string
	// CSRFField and CSRF are the form's CSRF field name and token.
	CSRFField, CSRF string
	// Site names the app or household, such as "The Millers' photos".
	Site string
	// Link is the share link the visitor came from, sent back as FieldLink,
	// and From names it to them.
	Link, From string
	// Username and Message are shown again after an error.
	Username, Message string
	// UsernameHint describes the app's username rule.
	UsernameHint string
	// Error is shown above the button.
	Error string
	// Paused shows that requests are paused instead of the form.
	Paused bool
	// SignIn is the root-relative sign-in path for people who already
	// have an account.
	SignIn string
}

// Waiting is what a pending account sees instead of the app.
type Waiting struct {
	Request Request
	// Withdraw and Leave are root-relative paths the two buttons post to.
	Withdraw, Leave string
	CSRFField, CSRF string
	Site            string
	Times           displaytime.Formatter
}

// Queue is the owners' list of requests with Approve and Decline buttons.
type Queue struct {
	Requests []Request
	// Action is the root-relative path each decision posts to. Required.
	Action          string
	CSRFField, CSRF string
	// Labels names Via tokens, such as {"board": "Join page"}, or
	// {LinkVia("abc123"): "Alice’s link to Rivers return"}. Unknown tokens are shown
	// as they are, and a link without a label as "Share link".
	Labels map[string]string
	// Now decides each request's remaining time; zero means time.Now.
	Now   time.Time
	Times displaytime.Formatter
	// Notice is shown above the list, such as "Approved alice."
	Notice string
	// Paused says the cap is reached and new requests are refused.
	Paused bool
}

var defaultLabels = map[string]string{"form": "Request form", "provider": "Provider sign-in", "board": "Join page", "ask": "Ask to join page"}

// defaultLabel names a Via token the app did not.
func defaultLabel(via string) string {
	if label, ok := defaultLabels[via]; ok {
		return label
	}
	if _, ok := ParseLinkVia(via); ok {
		return "Share link"
	}
	return via
}

type queueRow struct {
	Field, Username, Message, Via string
	When, WhenISO, Expires        string
	ExpiresISO                    string
}

type queueView struct {
	Rows                    []queueRow
	Action, CSRFField, CSRF string
	Notice                  string
	Paused                  bool
}

type waitingView struct {
	Username, Message, Site string
	When, WhenISO, Expires  string
	Withdraw, Leave         string
	CSRFField, CSRF         string
	Approved, Gone          bool
	Withdrawn               bool
	SignIn, Problem         string
}

type formView struct {
	Form
	MaxMessage, MaxUsername int
}

var templates = template.Must(template.New("join").Parse(
	`{{define "form"}}<section class="comfy-join" aria-labelledby="comfy-join-title">` +
		`<h1 id="comfy-join-title">Ask to join{{if .Site}} <bdi>{{.Site}}</bdi>{{end}}</h1>` +
		`{{if .Paused}}<p class="comfy-notice" role="status">Requests to join are paused for now because many are waiting. Please try again later.</p>` +
		`{{else}}<p class="comfy-join-lead">Choose a username and password and tell the owners who you are. You can sign in once an owner approves your request. Requests nobody answers are deleted after 30 days.</p>` +
		`<form class="comfy-join-form" action="{{.Action}}" method="post">` +
		`{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}` +
		`{{if .Link}}<input type="hidden" name="link" value="{{.Link}}">{{end}}` +
		`{{if .From}}<p class="comfy-join-from">You came from <bdi>{{.From}}</bdi>. The owners will see that with your request.</p>{{end}}` +
		`<label for="comfy-join-username">Username</label>` +
		`<input id="comfy-join-username" name="username" value="{{.Username}}" required maxlength="{{.MaxUsername}}" autocomplete="username" autocapitalize="none" spellcheck="false"{{if .UsernameHint}} aria-describedby="comfy-join-username-hint"{{end}}>` +
		`{{if .UsernameHint}}<p id="comfy-join-username-hint" class="comfy-join-hint">{{.UsernameHint}}</p>{{end}}` +
		`<label for="comfy-join-password">Password</label>` +
		`<input id="comfy-join-password" name="password" type="password" required minlength="12" autocomplete="new-password" aria-describedby="comfy-join-password-hint">` +
		`<p id="comfy-join-password-hint" class="comfy-join-hint">At least 12 characters.</p>` +
		`<label for="comfy-join-confirm">Password again</label>` +
		`<input id="comfy-join-confirm" name="confirm" type="password" required minlength="12" autocomplete="new-password">` +
		`<label for="comfy-join-message">Message to the owners <span class="comfy-join-hint">(optional)</span></label>` +
		`<textarea id="comfy-join-message" name="message" rows="4" maxlength="{{.MaxMessage}}" dir="auto" aria-describedby="comfy-join-message-hint">{{.Message}}</textarea>` +
		`<p id="comfy-join-message-hint" class="comfy-join-hint">Say who you are, so they know to let you in. Up to {{.MaxMessage}} characters, shown as plain text.</p>` +
		`{{if .Error}}<p class="comfy-notice comfy-notice-error" role="alert">{{.Error}}</p>{{end}}` +
		`<button type="submit">Send request</button></form>{{end}}` +
		`{{if .SignIn}}<p class="comfy-join-aside">Already have an account? <a href="{{.SignIn}}">Sign in</a></p>{{end}}</section>{{end}}` +

		`{{define "waiting"}}<section class="comfy-join comfy-join-waiting" aria-labelledby="comfy-join-title">` +
		`{{if .Approved}}<h1 id="comfy-join-title">Your request was approved</h1><p>Sign in again to start.</p>{{if .SignIn}}<p><a class="comfy-join-button" href="{{.SignIn}}">Sign in</a></p>{{end}}` +
		`{{else if .Withdrawn}}<h1 id="comfy-join-title">Your request was withdrawn</h1><p>It has been deleted. Nobody will see it now.</p>{{if .SignIn}}<p><a href="{{.SignIn}}">Back to sign in</a></p>{{end}}` +
		`{{else if .Gone}}<h1 id="comfy-join-title">No request is waiting</h1><p>This request is no longer waiting. It may have been withdrawn, declined or expired.</p>{{if .SignIn}}<p><a href="{{.SignIn}}">Back to sign in</a></p>{{end}}` +
		`{{else}}<h1 id="comfy-join-title">Your request is waiting for an owner to approve it</h1>` +
		`<p>You asked to join{{if .Site}} <bdi>{{.Site}}</bdi>{{end}} as <bdi class="comfy-join-username">{{.Username}}</bdi> on <time datetime="{{.WhenISO}}">{{.When}}</time>. You can sign in once an owner approves it. If nobody answers by {{.Expires}}, it is deleted.</p>` +
		`{{if .Message}}<figure class="comfy-join-quote"><figcaption>Your message</figcaption><p class="comfy-join-message" dir="auto">{{.Message}}</p></figure>{{end}}` +
		`{{if .Problem}}<p class="comfy-notice comfy-notice-error" role="alert">{{.Problem}}</p>{{end}}` +
		`<div class="comfy-join-actions">` +
		`<form action="{{.Leave}}" method="post">{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}<button type="submit">Sign out</button></form>` +
		`<form action="{{.Withdraw}}" method="post">{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}<button type="submit" class="comfy-join-withdraw">Withdraw and delete my request</button></form>` +
		`</div>{{end}}</section>{{end}}` +

		`{{define "queue"}}<section class="comfy-join-queue" aria-labelledby="comfy-join-queue-title">` +
		`<h2 id="comfy-join-queue-title">Requests to join</h2>` +
		`{{if .Notice}}<p class="comfy-notice" role="status">{{.Notice}}</p>{{end}}` +
		`{{if .Paused}}<p class="comfy-notice comfy-notice-error" role="status">New requests are paused until you answer some of these.</p>{{end}}` +
		`{{if .Rows}}<ul class="comfy-join-requests">{{range .Rows}}<li class="comfy-join-request">` +
		`<p class="comfy-join-request-head"><bdi class="comfy-join-username">{{.Username}}</bdi>` +
		`<span class="comfy-join-meta">{{.Via}} · asked <time datetime="{{.WhenISO}}">{{.When}}</time> · deleted unanswered on <time datetime="{{.ExpiresISO}}">{{.Expires}}</time></span></p>` +
		`{{if .Message}}<p class="comfy-join-message" dir="auto">{{.Message}}</p>{{else}}<p class="comfy-join-hint">No message.</p>{{end}}` +
		`<form class="comfy-join-decide" action="{{$.Action}}" method="post">{{if $.CSRFField}}<input type="hidden" name="{{$.CSRFField}}" value="{{$.CSRF}}">{{end}}` +
		`<input type="hidden" name="request" value="{{.Field}}">` +
		`<button type="submit" name="decision" value="approve" aria-label="Approve {{.Username}}">Approve</button>` +
		`<button type="submit" name="decision" value="decline" class="comfy-join-decline" aria-label="Decline and delete {{.Username}}">Decline</button>` +
		`</form></li>{{end}}</ul>{{else}}<p class="comfy-join-empty">No requests are waiting.</p>{{end}}</section>{{end}}` +

		`{{define "record"}}<section class="comfy-join-record" aria-label="How this account joined">` +
		`<p>Joined by request on <time datetime="{{.RequestedISO}}">{{.Requested}}</time>, approved by {{if .Approver}}<bdi class="comfy-join-username">{{.Approver}}</bdi>{{else if .Gone}}an owner whose account is gone{{else}}an owner{{end}} on <time datetime="{{.ApprovedISO}}">{{.Approved}}</time>.</p>` +
		`{{if .Message}}<figure class="comfy-join-quote"><figcaption>Their message</figcaption><p class="comfy-join-message" dir="auto">{{.Message}}</p></figure>{{end}}` +
		`</section>{{end}}` +

		`{{define "badge"}}<span class="comfy-join-badge" title="{{.Title}}"><span aria-hidden="true">{{.Text}}</span><span class="comfy-join-sr">{{.Title}}</span></span>{{end}}`))

func render(name string, data any) template.HTML {
	var out strings.Builder
	if err := templates.ExecuteTemplate(&out, name, data); err != nil {
		return ""
	}
	return template.HTML(out.String()) // #nosec G203 -- escaped by html/template above.
}

func local(path string) string {
	if u := navigation.Local(path); u != nil {
		return u.String()
	}
	return ""
}

// HTML renders the form, or nothing when Action is not a root-relative path.
func (f Form) HTML() template.HTML {
	if f.Action = local(f.Action); f.Action == "" {
		return ""
	}
	f.SignIn = local(f.SignIn)
	f.Site = plaintext.Line(f.Site, 80)
	f.Username = plaintext.Line(f.Username, MaxUsername)
	f.UsernameHint = plaintext.Line(f.UsernameHint, 200)
	if len(f.Message) > MaxMessage*8 {
		f.Message = ""
	}
	return render("form", formView{Form: f, MaxMessage: MaxMessage, MaxUsername: MaxUsername})
}

// HTML renders the waiting page's content, or nothing when either path is
// not root-relative.
func (w Waiting) HTML() template.HTML {
	v := waitingView{Withdraw: local(w.Withdraw), Leave: local(w.Leave), CSRFField: w.CSRFField, CSRF: w.CSRF}
	if v.Withdraw == "" || v.Leave == "" {
		return ""
	}
	w.fill(&v)
	return render("waiting", v)
}

func (w Waiting) fill(v *waitingView) {
	v.Username = plaintext.Line(w.Request.Username, MaxUsername)
	v.Message = w.Request.Message
	v.Site = plaintext.Line(w.Site, 80)
	v.When, v.WhenISO = w.Times.Stamp(w.Request.Requested), displaytime.ISO(w.Request.Requested)
	v.Expires = w.Times.Date(w.Request.Expires())
}

// HTML renders the queue, or nothing when Action is not a root-relative
// path.
func (q Queue) HTML() template.HTML {
	v := queueView{Action: local(q.Action), CSRFField: q.CSRFField, CSRF: q.CSRF, Notice: q.Notice, Paused: q.Paused}
	if v.Action == "" {
		return ""
	}
	now := q.Now
	if now.IsZero() {
		now = time.Now()
	}
	for _, r := range q.Requests {
		if !r.Live(now) {
			continue
		}
		via, ok := q.Labels[r.Via]
		if !ok {
			via = defaultLabel(r.Via)
		}
		v.Rows = append(v.Rows, queueRow{
			Field: RequestField(r.Key()), Username: plaintext.Line(r.Username, MaxUsername), Message: r.Message,
			Via: plaintext.Line(via, maxFrom), When: q.Times.Stamp(r.Requested), WhenISO: displaytime.ISO(r.Requested),
			Expires: q.Times.Date(r.Expires()), ExpiresISO: displaytime.ISO(r.Expires()),
		})
	}
	return render("queue", v)
}

// Record is the line on a member's admin entry saying the account joined by
// request, with the original message.
type Record struct {
	Request Request
	// Approver is the approving owner's display name. Leave it blank when
	// Request.Approver is zero because that account is gone.
	Approver string
	Times    displaytime.Formatter
}

type recordView struct {
	Requested, RequestedISO, Approved, ApprovedISO string
	Approver, Message                              string
	Gone                                           bool
}

// HTML renders the record, or nothing for an account that did not join by
// request.
func (r Record) HTML() template.HTML {
	if !r.Request.JoinedByRequest() {
		return ""
	}
	v := recordView{
		Requested: r.Times.Date(r.Request.Requested), RequestedISO: displaytime.ISO(r.Request.Requested),
		Approved: r.Times.Date(r.Request.Approved), ApprovedISO: displaytime.ISO(r.Request.Approved),
		Approver: plaintext.Line(r.Approver, 80), Message: r.Request.Message, Gone: r.Request.Approver <= 0,
	}
	return render("record", v)
}

// Badge renders the count of waiting requests to sit beside the owners'
// admin menu link on every page, or nothing for zero. Counts over 99 show
// as "99+". Screen readers hear "3 requests to join".
func Badge(count int) template.HTML {
	if count <= 0 {
		return ""
	}
	text := strconv.Itoa(count)
	if count > 99 {
		text = "99+"
	}
	title := text + " requests to join"
	if count == 1 {
		title = "1 request to join"
	}
	return render("badge", struct{ Text, Title string }{text, title})
}
