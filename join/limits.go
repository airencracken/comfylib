// SPDX-License-Identifier: AGPL-3.0-or-later

package join

import (
	"html/template"
	"net/url"
	"strconv"
	"strings"
)

// Bounds of the two limits an owner can change.
const (
	// MinWaiting and MaxWaiting bound how many requests may wait at once.
	MinWaiting = 1
	MaxWaiting = 1000
	// DefaultPerHour is how many requests one visitor may send an hour.
	DefaultPerHour = 5
	// MinPerHour and MaxPerHour bound the requests one visitor may send an
	// hour.
	MinPerHour = 1
	MaxPerHour = 60
)

// Names of the owner's limits form fields.
const (
	FieldWaiting = "waiting_limit"
	FieldPerHour = "hourly_limit"
)

// ErrLimits reports limits outside their bounds.
const ErrLimits Problem = "Choose 1 to 1000 waiting requests and 1 to 60 requests an hour from one visitor."

// Limits are the two abuse limits an owner can change while the app runs.
type Limits struct {
	// Waiting caps the requests waiting at once; at the cap the form says
	// requests are paused.
	Waiting int
	// PerHour caps the requests one visitor, by the app's rate key, may send
	// in an hour.
	PerHour int
}

// DefaultLimits returns 50 waiting requests and 5 requests an hour.
func DefaultLimits() Limits { return Limits{Waiting: DefaultLimit, PerHour: DefaultPerHour} }

// Valid reports whether both limits are within their bounds.
func (l Limits) Valid() bool {
	return l.Waiting >= MinWaiting && l.Waiting <= MaxWaiting && l.PerHour >= MinPerHour && l.PerHour <= MaxPerHour
}

// ParseLimits reads the two limits as an app stores them or an owner types
// them: plain decimal numbers, surrounding spaces ignored. Blank means the
// default. Anything else, or a number outside the bounds, returns ErrLimits.
func ParseLimits(waiting, perHour string) (Limits, error) {
	w, err1 := limitNumber(waiting, DefaultLimit)
	h, err2 := limitNumber(perHour, DefaultPerHour)
	l := Limits{Waiting: w, PerHour: h}
	if err1 != nil || err2 != nil || !l.Valid() {
		return Limits{}, ErrLimits
	}
	return l, nil
}

func limitNumber(raw string, fallback int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	if len(raw) > 4 || strings.Trim(raw, "0123456789") != "" {
		return 0, ErrLimits
	}
	return strconv.Atoi(raw)
}

// ParseLimitsForm reads the owner's limits form.
func ParseLimitsForm(values url.Values) (Limits, error) {
	if len(values[FieldWaiting]) > 1 || len(values[FieldPerHour]) > 1 {
		return Limits{}, ErrLimits
	}
	return ParseLimits(values.Get(FieldWaiting), values.Get(FieldPerHour))
}

// LimitsForm is the owner's form for the two limits. It works without
// JavaScript and posts to Action; the app checks the owner and CSRF, reads
// it with ParseLimitsForm and stores the result with its other settings.
type LimitsForm struct {
	// Action is the root-relative path the form posts to. Required.
	Action          string
	CSRFField, CSRF string
	// Limits are the current values; invalid ones show the defaults.
	Limits        Limits
	Error, Notice string
}

type limitsView struct {
	LimitsForm
	MinWaiting, MaxWaiting, MinPerHour, MaxPerHour int
	DefaultWaiting, DefaultPerHour                 int
}

var limitsTemplate = template.Must(template.New("limits").Parse(
	`<form class="comfy-join-limits" action="{{.Action}}" method="post">` +
		`{{if .CSRFField}}<input type="hidden" name="{{.CSRFField}}" value="{{.CSRF}}">{{end}}` +
		`<label for="comfy-join-waiting">Requests that may wait at once</label>` +
		`<input id="comfy-join-waiting" name="waiting_limit" type="number" inputmode="numeric" required min="{{.MinWaiting}}" max="{{.MaxWaiting}}" value="{{.Limits.Waiting}}" aria-describedby="comfy-join-waiting-hint">` +
		`<p id="comfy-join-waiting-hint" class="comfy-join-hint">When this many are waiting, the form says requests are paused. {{.MinWaiting}} to {{.MaxWaiting}}; the default is {{.DefaultWaiting}}.</p>` +
		`<label for="comfy-join-hourly">Requests one visitor may send an hour</label>` +
		`<input id="comfy-join-hourly" name="hourly_limit" type="number" inputmode="numeric" required min="{{.MinPerHour}}" max="{{.MaxPerHour}}" value="{{.Limits.PerHour}}" aria-describedby="comfy-join-hourly-hint">` +
		`<p id="comfy-join-hourly-hint" class="comfy-join-hint">Counted per network. {{.MinPerHour}} to {{.MaxPerHour}}; the default is {{.DefaultPerHour}}. Changing it starts every visitor's hour afresh.</p>` +
		`{{if .Error}}<p class="comfy-notice comfy-notice-error" role="alert">{{.Error}}</p>{{end}}{{if .Notice}}<p class="comfy-notice" role="status">{{.Notice}}</p>{{end}}` +
		`<button type="submit">Save</button></form>`))

// HTML renders the form, or nothing when Action is not a root-relative path.
func (f LimitsForm) HTML() template.HTML {
	if f.Action = local(f.Action); f.Action == "" {
		return ""
	}
	if !f.Limits.Valid() {
		f.Limits = DefaultLimits()
	}
	var out strings.Builder
	v := limitsView{LimitsForm: f, MinWaiting: MinWaiting, MaxWaiting: MaxWaiting, MinPerHour: MinPerHour, MaxPerHour: MaxPerHour,
		DefaultWaiting: DefaultLimit, DefaultPerHour: DefaultPerHour}
	if err := limitsTemplate.Execute(&out, v); err != nil {
		return ""
	}
	return template.HTML(out.String()) // #nosec G203 -- escaped by html/template above.
}
