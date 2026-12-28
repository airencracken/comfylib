// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"bytes"
	"html/template"
	"net/http"
)

// Every passkey control starts hidden and carries data-passkey. The script
// reveals it only in a browser that supports passkeys, so without script or
// support the option is simply absent.

var signInButton = template.Must(template.New("sign-in").Parse(`<div class="passkey-sign-in" data-passkey hidden>
<button type="button" data-passkey-sign-in="sign-in" data-csrf="{{.}}">Sign in with a passkey</button>
<p role="status" data-passkey-status></p>
</div>
<script src="/static/comfyware/passkey.js" defer></script>`))

type stepView struct {
	CSRF, Error string
}

type listed struct {
	ID, Name, Created, LastUsed string
}

type accountView struct {
	CSRF, Error                               string
	Codes                                     []string
	Passkeys                                  []listed
	SecondStep, Passwordless, Full, ShowCodes bool
	CodesLeft                                 int
}

var pages = template.Must(template.New("passkey").Parse(`
{{define "step"}}
{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}
<div data-passkey hidden>
<p>Use your passkey to finish signing in.</p>
<button type="button" data-passkey-sign-in="step" data-csrf="{{.CSRF}}">Use your passkey</button>
<p role="status" data-passkey-status></p>
</div>
<form method="post" action="/login/passkey">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <label for="passkey-recovery">Or enter a recovery code</label>
  <input id="passkey-recovery" name="code" autocomplete="one-time-code" maxlength="24" required>
  <button type="submit">Sign in with recovery code</button>
</form>
<p><a href="/login">Start sign-in again</a></p>
<script src="/static/comfyware/passkey.js" defer></script>
{{end}}
{{define "account"}}
{{if .Error}}<p role="alert">{{.Error}}</p>{{end}}
{{if .Codes}}
<section><h2>Save your recovery codes</h2>
<p>Each code works once, if you cannot use a passkey. Store these somewhere safe. They are shown only now.</p>
<ul>{{range .Codes}}<li><code>{{.}}</code></li>{{end}}</ul></section>
{{end}}
<section data-passkey-codes hidden><h2>Save your recovery codes</h2>
<p>Each code works once, if you cannot use a passkey. Store these somewhere safe. They are shown only now.</p>
<ul></ul>
<p><a href="/account/passkeys">I have saved them</a></p></section>
{{if .Passkeys}}
<p>{{if .SecondStep}}After your password, you confirm it is you with a passkey.{{end}}{{if .Passwordless}} You can also sign in with a passkey alone.{{end}}</p>
<ul class="passkey-list">{{range .Passkeys}}
  <li><strong>{{.Name}}</strong> <span>Added {{.Created}}. Last used: {{.LastUsed}}.</span></li>{{end}}
</ul>
<form method="post" action="/account/passkeys">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <label for="passkey-remove">Passkey to remove</label>
  <select id="passkey-remove" name="id" required>{{range .Passkeys}}<option value="{{.ID}}">{{.Name}}, added {{.Created}}</option>{{end}}</select>
  <label for="passkey-remove-password">Current password</label>
  <input id="passkey-remove-password" type="password" name="password" autocomplete="current-password" required>
  <button name="action" value="remove">Remove passkey</button>
</form>
{{if .ShowCodes}}
<p>Recovery codes left: {{.CodesLeft}}.</p>
<form method="post" action="/account/passkeys">
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <label for="passkey-codes-password">Current password</label>
  <input id="passkey-codes-password" type="password" name="password" autocomplete="current-password" required>
  <button name="action" value="codes">Replace recovery codes</button>
</form>
{{end}}
{{else}}
<p>You have no passkeys.</p>
{{end}}
{{if not .Full}}
<form method="post" action="/account/passkeys/options" data-passkey data-passkey-register hidden>
  <h2>Add a passkey</h2>
  <p>A passkey lets you sign in with your device's screen lock or a security key.</p>
  <input type="hidden" name="csrf" value="{{.CSRF}}">
  <label for="passkey-name">Name for this passkey</label>
  <input id="passkey-name" name="name" maxlength="64" placeholder="Laptop">
  <label for="passkey-password">Current password</label>
  <input id="passkey-password" type="password" name="password" autocomplete="current-password" required>
  <button type="submit">Add a passkey</button>
  <p role="status" data-passkey-status></p>
</form>
{{end}}
<p><a href="/account">Back to your account</a></p>
<script src="/static/comfyware/passkey.js" defer></script>
{{end}}
`))

func (h *HTTP) render(w http.ResponseWriter, r *http.Request, status int, title string, data any) {
	w.Header().Set("Cache-Control", "no-store")
	// Forms need their origin: no-referrer hides it, and over plain HTTP the
	// cross-origin check then has nothing to go by. Other sites still learn nothing.
	w.Header().Set("Referrer-Policy", "same-origin")
	name := "account"
	if _, ok := data.(stepView); ok {
		name = "step"
	}
	var content bytes.Buffer
	if err := pages.ExecuteTemplate(&content, name, data); err != nil {
		h.config.Hooks.Fail(w, r, err)
		return
	}
	h.config.Hooks.Render(w, r, status, title, template.HTML(content.String())) // #nosec G203 -- All interpolated values have already passed through html/template.
}
