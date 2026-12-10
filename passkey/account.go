// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/airencracken/comfylib/password"
	"github.com/airencracken/comfylib/plaintext"
	"github.com/airencracken/comfylib/totp"
)

var (
	errPassword = errors.New("passkey: wrong password")
	errLast     = errors.New("passkey: last way to sign in")
	errGone     = errors.New("passkey: no such passkey for this member")
	errAction   = errors.New("passkey: unknown account action")
)

type user struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

type creationOptions struct {
	Challenge string `json:"challenge"`
	RP        struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"rp"`
	User               user         `json:"user"`
	Params             []param      `json:"pubKeyCredParams"`
	Timeout            int          `json:"timeout"`
	Attestation        string       `json:"attestation"`
	Selection          selection    `json:"authenticatorSelection"`
	ExcludeCredentials []descriptor `json:"excludeCredentials"`
}

type param struct {
	Type string `json:"type"`
	Alg  int    `json:"alg"`
}

type selection struct {
	ResidentKey      string `json:"residentKey"`
	UserVerification string `json:"userVerification"`
}

// signedIn returns the member for an account request, or redirects a
// signed-out browser to sign in.
func (h *HTTP) signedIn(w http.ResponseWriter, r *http.Request) (int64, string, bool) {
	member, csrf := h.config.Hooks.Request(r)
	if member == 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return 0, "", false
	}
	return member, csrf, true
}

func (h *HTTP) confirmPassword(r *http.Request, member int64) error {
	plain := r.PostForm.Get("password")
	if plain == "" || !password.Fits(plain) || !h.config.Hooks.CheckPassword(r, member, plain) {
		return errPassword
	}
	return nil
}

func (h *HTTP) registerOptions(w http.ResponseWriter, r *http.Request) {
	member, csrf := h.config.Hooks.Request(r)
	if member == 0 || !readForm(w, r, csrf) {
		refuseForm(w)
		return
	}
	limit := strconv.FormatInt(member, 10)
	if ok, _ := h.changes.Allow(limit); !ok {
		refuseRate(w, "60")
		return
	}
	if h.confirmPassword(r, member) != nil {
		writeJSON(w, http.StatusForbidden, reply{Error: "Check your password and try again."})
		return
	}
	credentials, err := h.config.Store.Credentials(r.Context(), member)
	if err != nil {
		h.config.Hooks.Fail(w, r, err)
		return
	}
	if len(credentials) >= maxPasskeys {
		writeJSON(w, http.StatusConflict, reply{Error: "You already have the most passkeys allowed. Remove one first."})
		return
	}
	options, handle, err := h.creation(r, member, credentials)
	if err != nil {
		h.config.Hooks.Fail(w, r, err)
		return
	}
	challenge, err := h.ledger.issue(pending{purpose: purposeRegister, member: member, handle: handle}, csrf, challengeTTL, h.now())
	if err != nil {
		h.busy(w, r, err)
		return
	}
	options.Challenge = b64.EncodeToString(challenge)
	h.changes.Refund(limit)
	writeJSON(w, http.StatusOK, reply{PublicKey: options})
}

// creation builds the options for navigator.credentials.create. A member's
// first passkey gets a fresh random user handle; later ones share it.
func (h *HTTP) creation(r *http.Request, member int64, existing []Credential) (creationOptions, []byte, error) {
	var handle []byte
	if len(existing) > 0 {
		handle = existing[0].UserHandle
	} else {
		handle = make([]byte, userHandleLength)
		if _, err := rand.Read(handle); err != nil {
			return creationOptions{}, nil, err
		}
	}
	name := "account-" + strconv.FormatInt(member, 10)
	if h.config.Hooks.AccountName != nil {
		chosen, err := h.config.Hooks.AccountName(r.Context(), member)
		if err != nil {
			return creationOptions{}, nil, err
		}
		if chosen = plaintext.Line(chosen, maxNameRunes); chosen != "" {
			name = chosen
		}
	}
	o := creationOptions{User: user{ID: b64.EncodeToString(handle), Name: name, DisplayName: name},
		Params:      []param{{"public-key", algEdDSA}, {"public-key", algES256}, {"public-key", algRS256}},
		Timeout:     timeoutMS,
		Attestation: "none",
		Selection:   selection{ResidentKey: "discouraged", UserVerification: "preferred"}}
	o.RP.ID, o.RP.Name = h.rp.id, h.rp.name
	if h.config.Passwordless {
		o.Selection.ResidentKey = "preferred"
	}
	o.ExcludeCredentials = []descriptor{}
	for _, c := range existing {
		o.ExcludeCredentials = append(o.ExcludeCredentials, descriptor{Type: "public-key", ID: b64.EncodeToString(c.ID)})
	}
	return o, handle, nil
}

func (h *HTTP) register(w http.ResponseWriter, r *http.Request) {
	member, csrf := h.config.Hooks.Request(r)
	if member == 0 || !readForm(w, r, csrf) {
		refuseForm(w)
		return
	}
	var resp registration
	if err := json.Unmarshal([]byte(r.PostForm.Get("credential")), &resp); err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, reply{Error: "That passkey could not be added. Try again."})
		return
	}
	codes, err := h.save(r, member, csrf, resp)
	switch {
	case errors.Is(err, ErrDuplicate):
		writeJSON(w, http.StatusConflict, reply{Error: "That passkey is already saved."})
	case errors.Is(err, errCeremony) || errors.Is(err, errKey) || errors.Is(err, errCBOR):
		writeJSON(w, http.StatusUnprocessableEntity, reply{Error: "That passkey could not be added. Try again."})
	case err != nil:
		h.config.Hooks.Fail(w, r, err)
	default:
		writeJSON(w, http.StatusOK, reply{Codes: codes, Redirect: AccountPath})
	}
}

func (h *HTTP) save(r *http.Request, member int64, csrf string, resp registration) ([]string, error) {
	v, err := h.rp.parseRegistration(resp)
	if err != nil {
		return nil, err
	}
	entry, ok := h.ledger.take(v.challenge, purposeRegister, csrf, h.now())
	if !ok || entry.member != member {
		return nil, errCeremony
	}
	existing, err := h.config.Store.Credentials(r.Context(), member)
	if err != nil {
		return nil, err
	}
	// Two first passkeys started at once would carry different handles; the
	// later one is refused so a member's passkeys always share one handle.
	if len(existing) > 0 && !bytes.Equal(existing[0].UserHandle, entry.handle) || len(existing) >= maxPasskeys {
		return nil, errCeremony
	}
	name := plaintext.Line(r.PostForm.Get("name"), maxNameRunes)
	if name == "" {
		name = "Passkey"
	}
	now := h.now().UTC()
	err = h.config.Store.Add(r.Context(), member, Credential{ID: v.auth.credentialID, PublicKey: v.auth.publicKey,
		SignCount: v.auth.signCount, UserHandle: entry.handle, Name: name, Created: now})
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 || !h.config.SecondStep {
		return nil, nil
	}
	return h.newCodes(r, member)
}

func (h *HTTP) newCodes(r *http.Request, member int64) ([]string, error) {
	codes := make([]string, 0, totp.RecoveryCodeCount)
	digests := make([]string, 0, totp.RecoveryCodeCount)
	for range totp.RecoveryCodeCount {
		code, err := totp.GenerateRecoveryCode()
		if err != nil {
			return nil, err
		}
		codes = append(codes, code)
		digests = append(digests, totp.HashRecoveryCode(code))
	}
	if err := h.config.Recovery.ReplaceRecoveryCodes(r.Context(), member, digests); err != nil {
		return nil, err
	}
	return codes, nil
}

func (h *HTTP) account(w http.ResponseWriter, r *http.Request) {
	member, csrf, ok := h.signedIn(w, r)
	if ok {
		h.accountView(w, r, http.StatusOK, accountView{CSRF: csrf}, member)
	}
}

func (h *HTTP) accountView(w http.ResponseWriter, r *http.Request, status int, data accountView, member int64) {
	credentials, err := h.config.Store.Credentials(r.Context(), member)
	if err != nil {
		h.config.Hooks.Fail(w, r, err)
		return
	}
	data.SecondStep, data.Passwordless = h.config.SecondStep, h.config.Passwordless
	data.Full = len(credentials) >= maxPasskeys
	for _, c := range credentials {
		data.Passkeys = append(data.Passkeys, listed{ID: b64.EncodeToString(c.ID), Name: c.Name,
			Created: c.Created.UTC().Format("2 January 2006"), LastUsed: lastUsed(c)})
	}
	if h.config.SecondStep && len(credentials) > 0 {
		data.ShowCodes = true
		if data.CodesLeft, err = h.config.Recovery.RecoveryCodesLeft(r.Context(), member); err != nil {
			h.config.Hooks.Fail(w, r, err)
			return
		}
	}
	h.render(w, r, status, "Passkeys", data)
}

func lastUsed(c Credential) string {
	if c.LastUsed.IsZero() {
		return "Not used yet"
	}
	return c.LastUsed.UTC().Format("2 January 2006")
}

func (h *HTTP) update(w http.ResponseWriter, r *http.Request) {
	member, csrf, ok := h.signedIn(w, r)
	if !ok {
		return
	}
	if !readForm(w, r, csrf) {
		http.Error(w, "Invalid form", http.StatusForbidden)
		return
	}
	limit := strconv.FormatInt(member, 10)
	if allowed, _ := h.changes.Allow(limit); !allowed {
		w.Header().Set("Retry-After", "60")
		h.accountView(w, r, http.StatusTooManyRequests, accountView{CSRF: csrf, Error: "Too many attempts. Try again in a minute."}, member)
		return
	}
	codes, err := h.change(r, member)
	switch {
	case errors.Is(err, errAction):
		http.Error(w, "Invalid form", http.StatusBadRequest)
	case errors.Is(err, errPassword):
		h.accountView(w, r, http.StatusForbidden, accountView{CSRF: csrf, Error: "Check your password and try again."}, member)
	case errors.Is(err, errLast):
		h.accountView(w, r, http.StatusConflict, accountView{CSRF: csrf, Error: "This is your only way to sign in, so it cannot be removed. Add another passkey first."}, member)
	case errors.Is(err, errGone):
		h.accountView(w, r, http.StatusNotFound, accountView{CSRF: csrf, Error: "That passkey is no longer saved."}, member)
	case err != nil:
		h.config.Hooks.Fail(w, r, err)
	case len(codes) > 0:
		h.changes.Refund(limit)
		h.accountView(w, r, http.StatusOK, accountView{CSRF: csrf, Codes: codes}, member)
	default:
		h.changes.Refund(limit)
		http.Redirect(w, r, AccountPath, http.StatusSeeOther)
	}
}

func (h *HTTP) change(r *http.Request, member int64) ([]string, error) {
	action := r.PostForm.Get("action")
	if action != "remove" && (action != "codes" || !h.config.SecondStep) {
		return nil, errAction
	}
	if err := h.confirmPassword(r, member); err != nil {
		return nil, err
	}
	if action == "codes" {
		return h.newCodes(r, member)
	}
	id, err := b64.DecodeString(r.PostForm.Get("id"))
	if err != nil || len(id) == 0 || len(id) > maxCredentialID {
		return nil, errGone
	}
	return nil, h.remove(r, member, id)
}

func (h *HTTP) remove(r *http.Request, member int64, id []byte) error {
	keepLast := false
	if h.config.Hooks.OtherSignIn != nil {
		other, err := h.config.Hooks.OtherSignIn(r.Context(), member)
		if err != nil {
			return err
		}
		keepLast = !other
	}
	removed, err := h.config.Store.Remove(r.Context(), member, id, keepLast)
	if err != nil || removed {
		return err
	}
	if !keepLast {
		return errGone
	}
	credentials, err := h.config.Store.Credentials(r.Context(), member)
	if err != nil {
		return err
	}
	for _, c := range credentials {
		if bytes.Equal(c.ID, id) {
			return errLast
		}
	}
	return errGone
}
