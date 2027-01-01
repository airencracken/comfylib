// SPDX-License-Identifier: AGPL-3.0-or-later

package sharelink

import (
	"html/template"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/airencracken/comfylib/displaytime"
	"github.com/airencracken/comfylib/navigation"
	"github.com/airencracken/comfylib/plaintext"
)

// Names of the create form's fields.
const (
	FieldLifetime = "lifetime"
	FieldNote     = "note"
	FieldInclude  = "include"
	// FieldEnabled is the owner switch's checkbox.
	FieldEnabled = "enabled"
)

// FormInput is a submitted create form.
type FormInput struct {
	Lifetime Lifetime
	Note     string
	Include  []string
}

// ParseForm reads the create form. It returns the input as far as it could
// read it, so a form that comes back with an error keeps what the member
// typed, and ErrLifetime, ErrInclude, ErrJoin or ErrNote for the first
// problem. The join choice comes back among Include. The
// app still checks that each include value names something the member may
// share.
func ParseForm(values url.Values) (FormInput, error) {
	in := FormInput{Note: values.Get(FieldNote)}
	lifetime, lifetimeErr := ParseLifetime(values.Get(FieldLifetime))
	in.Lifetime = lifetime
	include := values[FieldInclude]
	if len(include) > MaxInclude {
		return in, ErrInclude
	}
	in.Include = append([]string(nil), include...)
	join, joinErr := ParseJoin(values)
	if join != "" {
		in.Include = append(in.Include, join)
	}
	switch {
	case lifetimeErr != nil:
		return in, lifetimeErr
	case slices.ContainsFunc(include, IsJoinInclude), !validInclude(in.Include):
		return in, ErrInclude
	case joinErr != nil:
		return in, joinErr
	}
	note, err := plaintext.Note(in.Note, MaxNote)
	if err != nil {
		return in, ErrNote
	}
	in.Note = note
	return in, nil
}

// Form is the create form. It works without JavaScript and posts to Action.
type Form struct {
	// Action is the root-relative path the form posts to. Required.
	Action string
	// CSRFField and CSRF are the app's CSRF field name and token.
	CSRFField, CSRF string
	// Lifetime is the selected choice in days; zero selects the default.
	Lifetime int
	// Note is the note to show again after an error.
	Note string
	// OptionsLegend heads Options, such as "Highlights to include".
	OptionsLegend string
	// Options are checkboxes the app supplies, sent as FieldInclude.
	Options []Option
	// Join offers letting the link's visitors join. Its zero value offers
	// nothing.
	Join JoinChoice
	// Error is shown above the button, such as a limit message.
	Error string
	// Submit labels the button; blank means "Make a link".
	Submit string
}

// Option is one checkbox on the create form.
type Option struct {
	Value, Label string
	Checked      bool
}

type formView struct {
	Form
	Lifetimes []Lifetime
	NoteMax   int
}

var manageTemplates = template.Must(template.New("manage").Funcs(template.FuncMap{
	"line": func(s string) string { return plaintext.Line(s, MaxTitle) },
}).Parse(`{{define "form"}}<form class="comfy-share-form" action="{{.Action}}" method="post">` +
	`{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}` +
	`<label for="comfy-share-lifetime">Link works for</label>` +
	`<select id="comfy-share-lifetime" name="lifetime">{{$sel := .Lifetime}}{{range .Lifetimes}}<option value="{{.Days}}"{{if eq .Days $sel}} selected{{end}}>{{.Label}}</option>{{end}}</select>` +
	`<label for="comfy-share-note">Note <span class="comfy-share-hint">(optional, shown with the link)</span></label>` +
	`<textarea id="comfy-share-note" name="note" rows="3" maxlength="{{.NoteMax}}" dir="auto">{{.Note}}</textarea>` +
	`{{if .Options}}<fieldset class="comfy-share-options"><legend>{{if .OptionsLegend}}{{line .OptionsLegend}}{{else}}Also include{{end}}</legend>` +
	`{{range $i, $o := .Options}}<label><input type="checkbox" name="include" value="{{$o.Value}}"{{if $o.Checked}} checked{{end}}> <span dir="auto">{{line $o.Label}}</span></label>{{end}}</fieldset>{{end}}` +
	`{{.Join.HTML}}` +
	`{{if .Error}}<p class="comfy-notice comfy-notice-error" role="alert">{{.Error}}</p>{{end}}` +
	`<button type="submit">{{if .Submit}}{{.Submit}}{{else}}Make a link{{end}}</button></form>{{end}}` +

	`{{define "join"}}<fieldset class="comfy-share-options comfy-share-join"><legend>Can people who open this link join?</legend>` +
	`<label><input type="radio" name="join" value=""{{if not (or .Asks .Places)}} checked{{end}}> <span>No, it only shows what you shared</span></label>` +
	`{{if .Ask}}<label><input type="radio" name="join" value="ask"{{if .Asks}} checked{{end}}> <span>They can ask, and an owner decides</span></label>{{end}}` +
	`{{if .Invite}}<label><input type="radio" name="join" value="invite"{{if .Places}} checked{{end}} aria-describedby="comfy-share-join-help"> <span>They can join straight away, without approval</span></label>` +
	`<label class="comfy-share-places" for="comfy-share-places"><span>How many people can join straight away</span> <input id="comfy-share-places" name="places" type="number" inputmode="numeric" min="1" max="{{.Max}}" value="{{.Show}}"></label>` +
	`<p id="comfy-share-join-help" class="comfy-share-hint">Places go to whoever uses the link first, even if it was passed on to them. Revoking the link stops anybody else joining.</p>{{end}}` +
	`</fieldset>{{end}}` +

	`{{define "copy"}}<section class="comfy-share-copy comfy-notice" aria-labelledby="comfy-share-copy-title">` +
	`<h2 id="comfy-share-copy-title">Copy this link now</h2>` +
	`<p>It is shown only once. If you lose it, make another and revoke this one.</p>` +
	`<label for="comfy-share-copy-url">Share link</label>` +
	`<input id="comfy-share-copy-url" type="text" readonly data-comfy-copy value="{{.}}" spellcheck="false" autocomplete="off">` +
	`</section>{{end}}` +

	`{{define "list"}}{{if .Rows}}<ul class="comfy-share-links">{{range .Rows}}<li class="comfy-share-link" data-status="{{.Status}}">` +
	`<div class="comfy-share-link-main"><p class="comfy-share-link-title">{{if .ItemURL}}<a href="{{.ItemURL}}" dir="auto">{{.Title}}</a>{{else}}<span dir="auto">{{.Title}}</span>{{end}}</p>` +
	`<p class="comfy-share-link-meta"><span class="comfy-share-status">{{.StatusLabel}}</span> <time datetime="{{.WhenISO}}">{{.When}}</time>` +
	`{{if .Member}} · made by <bdi>{{.Member}}</bdi>{{end}}{{if .Join}} · {{.Join}}{{end}}` +
	` · <code>{{.Prefix}}</code></p>` +
	`{{if .Note}}<p class="comfy-share-link-note" dir="auto">{{.Note}}</p>{{end}}</div>` +
	`{{if .RevokeURL}}<form action="{{.RevokeURL}}" method="post">{{if $.CSRFField}}<input type="hidden" name="{{$.CSRFField}}" value="{{$.CSRF}}">{{end}}` +
	`<button type="submit" class="comfy-share-revoke" aria-label="Revoke the link to {{.Title}} made {{.Created}}">Revoke</button></form>{{end}}` +
	`</li>{{end}}</ul>{{else}}<p class="comfy-share-empty">{{.Empty}}</p>{{end}}{{end}}` +

	`{{define "switch"}}<form class="comfy-share-switch" action="{{.Action}}" method="post">` +
	`{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}` +
	`<label><input type="checkbox" name="enabled" value="1"{{if .Enabled}} checked{{end}} aria-describedby="comfy-share-{{if .Joining}}joining-{{end}}switch-help"> {{if .Joining}}Let share links admit people without approval{{else}}Let members share items by link with people who have no account{{end}}</label>` +
	`{{if .Joining}}<p id="comfy-share-joining-switch-help" class="comfy-share-hint">Members who can invite people can then make a link that lets the first people who use it join straight away. Turning this off stops every existing link letting people in, and the links still show what was shared.</p>` +
	`{{else}}<p id="comfy-share-switch-help" class="comfy-share-hint">Turning this off stops every existing link working until you turn it back on. Links still expire on their own dates.</p>{{end}}` +
	`{{if .Error}}<p class="comfy-notice comfy-notice-error" role="alert">{{.Error}}</p>{{end}}{{if .Notice}}<p class="comfy-notice" role="status">{{.Notice}}</p>{{end}}` +
	`<button type="submit">Save{{if .Joining}} joining choice{{end}}</button></form>{{end}}` +

	`{{define "revokeall"}}<section class="comfy-share-revoke-all" aria-labelledby="comfy-share-revoke-all-title">` +
	`<h2 id="comfy-share-revoke-all-title">Revoke all your links</h2>` +
	`{{if .Notice}}<p class="comfy-notice" role="status">{{.Notice}}</p>{{end}}` +
	`{{if .Error}}<p class="comfy-notice comfy-notice-error" role="alert">{{.Error}}</p>{{end}}` +
	`{{if gt .Working 0}}<p id="comfy-share-revoke-all-help">{{.Summary}} Anyone holding one of your links will see that it is no longer available.</p>` +
	`<details class="comfy-confirm comfy-share-revoke-all-confirm"{{if .Error}} open{{end}}><summary>Revoke all my links…</summary>` +
	`<form class="comfy-share-revoke-all-form" action="{{.Action}}" method="post">` +
	`{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}` +
	`<label><input type="checkbox" name="confirm" value="1" required aria-describedby="comfy-share-revoke-all-help"> {{.Confirm}}</label>` +
	`<button type="submit" class="comfy-share-revoke">Revoke all my links</button></form></details>{{end}}</section>{{end}}` +

	`{{define "memberlinks"}}<div class="comfy-share-mine">` +
	`{{if .Disabled}}<p class="comfy-notice" role="status">{{.Disabled}}</p>{{end}}` +
	`{{.RevokeAll}}{{.List}}</div>{{end}}`))

func render(name string, data any) template.HTML {
	var out strings.Builder
	if err := manageTemplates.ExecuteTemplate(&out, name, data); err != nil {
		return ""
	}
	return template.HTML(out.String()) // #nosec G203 -- escaped by html/template above.
}

// HTML renders the form, or nothing when Action is not a root-relative path.
func (f Form) HTML() template.HTML {
	u := navigation.Local(f.Action)
	if u == nil {
		return ""
	}
	f.Action = u.String()
	if !offered(f.Lifetime) {
		f.Lifetime = DefaultLifetimeDays
	}
	return render("form", formView{Form: f, Lifetimes: Lifetimes(), NoteMax: MaxNote})
}

// offered reports whether days is one of the lifetime choices.
func offered(days int) bool {
	for _, l := range lifetimes {
		if l.Days == days {
			return true
		}
	}
	return false
}

// CopyPanel renders the "copy this link now" panel for a link just made.
// url is the absolute link, such as https://reader.example/share/tds_...; it
// must be http or https. suite.js from ui.Assets() adds a copy button; without
// JavaScript the member copies from the read-only field.
func CopyPanel(link string) template.HTML {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		strings.ContainsFunc(link, notVisibleASCII) {
		return ""
	}
	return render("copy", link)
}

// List is the management list of links: a member's own, or every member's
// for the owner.
type List struct {
	Rows []Row
	// CSRFField and CSRF go into each revoke form.
	CSRFField, CSRF string
	// Now decides each link's status; zero means time.Now.
	Now time.Time
	// Times formats dates; the zero value uses UTC.
	Times displaytime.Formatter
	// Empty is shown when there are no rows; blank means "No share links yet."
	Empty string
}

// Row is one link in a List.
type Row struct {
	Link Link
	// Title names the item, such as the story's headline.
	Title string
	// ItemURL is a root-relative path to the item in the app, or blank.
	ItemURL string
	// Member is the creator's display name, for the owner's list. Leave it
	// blank in a member's own list.
	Member string
	// RevokeURL is the root-relative path the revoke button posts to. A
	// link that is not working gets no button.
	RevokeURL string
}

type rowView struct {
	Status                     Status
	StatusLabel, Title, Member string
	ItemURL, RevokeURL         string
	When, WhenISO, Created     string
	Prefix, Note               string
	Join                       string
}

type listView struct {
	Rows            []rowView
	CSRFField, CSRF string
	Empty           string
}

// HTML renders the list.
func (l List) HTML() template.HTML {
	now := l.Now
	if now.IsZero() {
		now = time.Now()
	}
	v := listView{CSRFField: l.CSRFField, CSRF: l.CSRF, Empty: l.Empty}
	if v.Empty == "" {
		v.Empty = "No share links yet."
	}
	for _, r := range l.Rows {
		v.Rows = append(v.Rows, r.view(now, l.Times))
	}
	return render("list", v)
}

func (r Row) view(now time.Time, times displaytime.Formatter) rowView {
	v := rowView{
		Status: r.Link.Status(now), Title: plaintext.Line(r.Title, MaxTitle), Member: plaintext.Line(r.Member, MaxSharer),
		Created: times.Date(r.Link.Created), Prefix: r.Link.Prefix + "…", Join: r.Link.JoinLabel(), Note: plaintext.Line(r.Link.Note, 140),
	}
	if v.Title == "" {
		v.Title = "Shared item"
	}
	if u := navigation.Local(r.ItemURL); u != nil {
		v.ItemURL = u.String()
	}
	switch v.Status {
	case Working:
		v.StatusLabel, v.When, v.WhenISO = "Works until", times.Stamp(r.Link.Expires), displaytime.ISO(r.Link.Expires)
		if u := navigation.Local(r.RevokeURL); u != nil {
			v.RevokeURL = u.String()
		}
	case Expired:
		v.StatusLabel, v.When, v.WhenISO = "Expired", times.Stamp(r.Link.Expires), displaytime.ISO(r.Link.Expires)
	default:
		v.StatusLabel, v.When, v.WhenISO = "Revoked", times.Stamp(r.Link.Revoked), displaytime.ISO(r.Link.Revoked)
	}
	return v
}

// Switch is the owner's on and off control for outside sharing. The app
// stores the setting and passes it to Config.Enabled.
type Switch struct {
	Action, CSRFField, CSRF string
	// Joining makes this the switch for links that let people join straight
	// away, a setting of its own. Apps start it off.
	Joining       bool
	Enabled       bool
	Error, Notice string
}

// HTML renders the switch, or nothing when Action is not a root-relative path.
func (s Switch) HTML() template.HTML {
	u := navigation.Local(s.Action)
	if u == nil {
		return ""
	}
	s.Action = u.String()
	return render("switch", s)
}

// ParseSwitch reads the switch form: whether the box was ticked.
func ParseSwitch(values url.Values) bool { return values.Get(FieldEnabled) == "1" }
