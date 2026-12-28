// SPDX-License-Identifier: AGPL-3.0-or-later

package connect

import (
	"bytes"
	"html/template"
	"net/http"
	"strconv"

	"github.com/airencracken/comfylib/csp"
	"github.com/airencracken/comfylib/navigation"
	"github.com/airencracken/comfylib/ui"
)

// Page is how the approval page looks.
type Page struct {
	// Stylesheets are root-relative paths, such as the app's stylesheet and
	// /static/comfyware/components.css. Anything else is left out.
	Stylesheets []string
	// Palette returns the palette for a request; nil means none.
	Palette func(*http.Request) ui.Palette
	// Theme returns "light", "dark" or "" for the member's own setting.
	Theme func(*http.Request) string
}

// pagePolicy allows the app's stylesheets and a form that posts back. There
// is no script. Browsers apply form-action to the redirect that follows a
// form too, so the approval page adds the reader's origin.
var pagePolicy = csp.MustParse("default-src 'none'; style-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")

type pageView struct {
	approvalView
	Attrs       template.HTMLAttr
	Theme       string
	Stylesheets []string
}

func (p *Provider) message(w http.ResponseWriter, r *http.Request, status int, title, text string) {
	p.write(w, r, status, "", approvalView{Title: title, Message: text})
}

func (p *Provider) write(w http.ResponseWriter, r *http.Request, status int, formTarget string, v approvalView) {
	page := pageView{approvalView: v}
	if page.Title == "" {
		page.Title = "Connect " + v.App + " to " + v.Reader
	}
	if p.cfg.Page.Palette != nil {
		page.Attrs = ui.PaletteAttrs(p.cfg.Page.Palette(r))
	}
	if p.cfg.Page.Theme != nil {
		if theme := p.cfg.Page.Theme(r); theme == "light" || theme == "dark" {
			page.Theme = theme
		}
	}
	for _, sheet := range p.cfg.Page.Stylesheets {
		if u := navigation.Local(sheet); u != nil {
			page.Stylesheets = append(page.Stylesheets, u.String())
		}
	}
	policy := pagePolicy
	if formTarget != "" {
		var err error
		if policy, err = policy.With("form-action", formTarget); err != nil {
			p.cfg.Log.Error("connect: page policy", "error", err)
			http.Error(w, "Something went wrong", http.StatusInternalServerError)
			return
		}
	}
	var body bytes.Buffer
	if err := pageTemplate.Execute(&body, page); err != nil {
		p.cfg.Log.Error("connect: render", "error", err)
		http.Error(w, "Something went wrong", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(body.Len()))
	policy.Set(h)
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body.Bytes()) // the client went away; nothing to do
	}
}

var pageTemplate = template.Must(template.New("connect").Parse(`<!doctype html>
<html lang="en"{{with .Theme}} data-theme="{{.}}"{{end}} {{.Attrs}}>
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="light dark">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}}</title>
{{range .Stylesheets}}<link rel="stylesheet" href="{{.}}">
{{end}}</head>
<body class="comfy-connect-page"><main class="comfy-connect">
<h1>{{.Title}}</h1>
{{if .Message}}<p>{{.Message}}</p>
{{else}}<p class="comfy-connect-lead">{{.Reader}} at <strong>{{.Host}}</strong> wants to read from your {{.App}} account{{with .Member}}, <strong>{{.}}</strong>{{end}}.</p>
{{with .Problem}}<p class="comfy-connect-problem" role="alert">{{.}}</p>{{end}}
<h2>{{.Reader}} will be able to</h2>
<ul>{{range .Scopes}}<li>{{.Description}}</li>{{end}}</ul>
<p class="comfy-connect-hint">You can end this at any time from {{.Reader}} or from your {{.App}} account. Only allow it if you just pressed Connect at that address.</p>
{{if .Exposed}}<p class="comfy-connect-notice"><strong>Not encrypted.</strong> This connection uses plain HTTP, so other devices on your home network could read your password and what {{.Reader}} reads.</p>
{{end}}{{with .Prompt.Notice}}<p class="comfy-connect-notice">{{.}}</p>{{end}}
{{with .Prompt.Blocked}}<p class="comfy-connect-problem" role="alert">{{.}}</p>{{end}}
{{if and .Prompt.LinkURL .Prompt.LinkLabel}}<p><a href="{{.Prompt.LinkURL}}">{{.Prompt.LinkLabel}}</a></p>{{end}}
<form method="post" action="{{.Action}}">
<input type="hidden" name="{{.CSRFName}}" value="{{.CSRF}}">
<input type="hidden" name="reader" value="{{.Request.Reader}}">
<input type="hidden" name="from" value="{{.Request.From}}">
<input type="hidden" name="state" value="{{.Request.State}}">
<input type="hidden" name="challenge" value="{{.Request.Challenge}}">
{{if and .Prompt.Password (not .Prompt.Blocked)}}<label for="comfy-connect-password">Your {{.App}} password</label>
<input id="comfy-connect-password" name="{{.Password}}" type="password" autocomplete="current-password" required autofocus>
{{end}}<div class="comfy-connect-actions">
{{if not .Prompt.Blocked}}<button class="button primary" name="{{.Decision}}" value="allow">Allow</button>
{{end}}<button class="button" name="{{.Decision}}" value="cancel" formnovalidate>Cancel</button>
</div>
</form>
{{end}}</main></body></html>
`))
