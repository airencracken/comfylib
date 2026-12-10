// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/airencracken/comfylib/totp"
)

const (
	modeStep   = "step"
	modeSignIn = "sign-in"
	timeoutMS  = 300000
	// failed is the one answer to every failed sign-in, so a response never
	// says whether a passkey is known.
	failed = "That passkey did not work. Try again, or sign in another way."
)

var errCounter = errors.New("passkey: signature counter did not advance")

type descriptor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type requestOptions struct {
	Challenge        string       `json:"challenge"`
	RPID             string       `json:"rpId"`
	Timeout          int          `json:"timeout"`
	UserVerification string       `json:"userVerification"`
	AllowCredentials []descriptor `json:"allowCredentials"`
}

func (h *HTTP) allowed(r *http.Request) bool {
	return h.config.Hooks.Allow == nil || h.config.Hooks.Allow(r)
}

func (h *HTTP) signInOptions(w http.ResponseWriter, r *http.Request) {
	_, csrf := h.config.Hooks.Request(r)
	if !readForm(w, r, csrf) {
		refuseForm(w)
		return
	}
	if !h.allowed(r) {
		refuseRate(w, "60")
		return
	}
	options := requestOptions{RPID: h.rp.id, Timeout: timeoutMS, AllowCredentials: []descriptor{}}
	entry := pending{purpose: purposeSignIn}
	switch r.PostForm.Get("mode") {
	case modeStep:
		member, ok := h.ledger.peek(h.ticket(r), purposeTicket, csrf, h.now())
		if !h.config.SecondStep || !ok {
			writeJSON(w, http.StatusGone, reply{Error: "Your sign-in has expired. Start again.", Redirect: "/login"})
			return
		}
		credentials, err := h.config.Store.Credentials(r.Context(), member)
		if err != nil {
			h.config.Hooks.Fail(w, r, err)
			return
		}
		for _, c := range credentials {
			options.AllowCredentials = append(options.AllowCredentials, descriptor{Type: "public-key", ID: b64.EncodeToString(c.ID)})
		}
		options.UserVerification = "preferred"
		entry = pending{purpose: purposeStep, member: member}
	case modeSignIn:
		if !h.config.Passwordless {
			writeJSON(w, http.StatusNotFound, reply{Error: "Passkey sign-in is not available."})
			return
		}
		options.UserVerification = "required"
	default:
		refuseForm(w)
		return
	}
	challenge, err := h.ledger.issue(entry, csrf, challengeTTL, h.now())
	if err != nil {
		h.busy(w, r, err)
		return
	}
	options.Challenge = b64.EncodeToString(challenge)
	writeJSON(w, http.StatusOK, reply{PublicKey: options})
}

func (h *HTTP) busy(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errBusy) {
		w.Header().Set("Retry-After", "60")
		writeJSON(w, http.StatusServiceUnavailable, reply{Error: "Too many sign-ins are in progress. Try again in a minute."})
		return
	}
	h.config.Hooks.Fail(w, r, err)
}

func (h *HTTP) verify(w http.ResponseWriter, r *http.Request) {
	_, csrf := h.config.Hooks.Request(r)
	if !readForm(w, r, csrf) {
		refuseForm(w)
		return
	}
	if !h.allowed(r) {
		refuseRate(w, "60")
		return
	}
	var a assertion
	if err := json.Unmarshal([]byte(r.PostForm.Get("credential")), &a); err != nil {
		writeJSON(w, http.StatusUnauthorized, reply{Error: failed})
		return
	}
	switch r.PostForm.Get("mode") {
	case modeStep:
		h.verifyStep(w, r, csrf, a)
	case modeSignIn:
		h.verifySignIn(w, r, csrf, a)
	default:
		refuseForm(w)
	}
}

func (h *HTTP) verifyStep(w http.ResponseWriter, r *http.Request, csrf string, a assertion) {
	ticket := h.ticket(r)
	member, ok := h.ledger.spend(ticket, purposeTicket, csrf, h.now())
	if !h.config.SecondStep || !ok {
		h.cookie(w, r, "", -1)
		writeJSON(w, http.StatusGone, reply{Error: "Your sign-in has expired. Start again.", Redirect: "/login"})
		return
	}
	key := strconv.FormatInt(member, 10)
	if ok, _ := h.attempts.Allow(key); !ok {
		refuseRate(w, "900")
		return
	}
	p, err := h.rp.parseAssertion(a, false)
	if err == nil {
		err = h.redeem(p.challenge, purposeStep, csrf, member)
	}
	if err == nil {
		err = h.check(r, p, member)
	}
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	h.attempts.Refund(key)
	h.ledger.forget(ticket)
	h.cookie(w, r, "", -1)
	h.signIn(w, r, member)
}

func (h *HTTP) verifySignIn(w http.ResponseWriter, r *http.Request, csrf string, a assertion) {
	if !h.config.Passwordless {
		writeJSON(w, http.StatusNotFound, reply{Error: "Passkey sign-in is not available."})
		return
	}
	p, err := h.rp.parseAssertion(a, true)
	if err == nil {
		err = h.redeem(p.challenge, purposeSignIn, csrf, 0)
	}
	var member int64
	if err == nil {
		member, _, err = h.config.Store.Find(r.Context(), p.id)
		if errors.Is(err, ErrNotFound) {
			err = errCeremony
		}
	}
	if err == nil && len(p.userHandle) == 0 {
		err = errCeremony
	}
	key := strconv.FormatInt(member, 10)
	if err == nil {
		if ok, _ := h.attempts.Allow(key); !ok {
			refuseRate(w, "900")
			return
		}
		err = h.check(r, p, member)
	}
	if err != nil {
		h.refuse(w, r, err)
		return
	}
	h.attempts.Refund(key)
	h.signIn(w, r, member)
}

func (h *HTTP) redeem(challenge []byte, p purpose, csrf string, member int64) error {
	entry, ok := h.ledger.take(challenge, p, csrf, h.now())
	if !ok || entry.member != member {
		return errCeremony
	}
	return nil
}

// check verifies the assertion against the member's saved passkey and
// advances its counter.
func (h *HTTP) check(r *http.Request, p parsedAssertion, member int64) error {
	owner, c, err := h.config.Store.Find(r.Context(), p.id)
	if errors.Is(err, ErrNotFound) {
		return errCeremony
	}
	if err != nil {
		return err
	}
	if owner != member || (len(p.userHandle) > 0 && !bytes.Equal(p.userHandle, c.UserHandle)) {
		return errCeremony
	}
	if err = p.verifySignature(c.PublicKey); err != nil {
		return err
	}
	if !counterAccepted(c.SignCount, p.auth.signCount) {
		if h.config.Hooks.Suspicious != nil {
			h.config.Hooks.Suspicious(r, member, c.ID)
		}
		return errCounter
	}
	recorded, err := h.config.Store.RecordUse(r.Context(), c.ID, c.SignCount, p.auth.signCount, h.now().UTC())
	if err != nil {
		return err
	}
	if !recorded {
		return errCounter
	}
	return nil
}

func (h *HTTP) refuse(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errCeremony) || errors.Is(err, errCounter) || errors.Is(err, errKey) || errors.Is(err, errCBOR) {
		writeJSON(w, http.StatusUnauthorized, reply{Error: failed})
		return
	}
	h.config.Hooks.Fail(w, r, err)
}

func (h *HTTP) signIn(w http.ResponseWriter, r *http.Request, member int64) {
	if err := h.config.Hooks.SignIn(w, r, member); err != nil {
		h.config.Hooks.Fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, reply{Redirect: h.config.Home})
}

func (h *HTTP) stepPage(w http.ResponseWriter, r *http.Request) {
	_, csrf := h.config.Hooks.Request(r)
	if _, ok := h.ledger.peek(h.ticket(r), purposeTicket, csrf, h.now()); !h.config.SecondStep || !ok {
		h.expired(w, r)
		return
	}
	h.render(w, r, http.StatusOK, "Confirm it is you", stepView{CSRF: csrf})
}

func (h *HTTP) expired(w http.ResponseWriter, r *http.Request) {
	h.cookie(w, r, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// recover accepts a recovery code in place of the passkey. It needs no
// script, so a member whose browser lacks passkey support can still finish.
func (h *HTTP) recover(w http.ResponseWriter, r *http.Request) {
	_, csrf := h.config.Hooks.Request(r)
	if !readForm(w, r, csrf) {
		http.Error(w, "Invalid form", http.StatusForbidden)
		return
	}
	ticket := h.ticket(r)
	member, ok := h.ledger.spend(ticket, purposeTicket, csrf, h.now())
	if !h.config.SecondStep || !ok {
		h.expired(w, r)
		return
	}
	key := strconv.FormatInt(member, 10)
	if allowed, _ := h.attempts.Allow(key); !allowed || !h.allowed(r) {
		w.Header().Set("Retry-After", "900")
		h.render(w, r, http.StatusTooManyRequests, "Confirm it is you", stepView{CSRF: csrf, Error: "Too many attempts. Wait 15 minutes, then start sign-in again."})
		return
	}
	code := r.PostForm.Get("code")
	used := false
	if len(code) <= 32 && !totp.IsCode(code) {
		var err error
		if used, err = h.config.Recovery.UseRecoveryCode(r.Context(), member, totp.HashRecoveryCode(code)); err != nil {
			h.config.Hooks.Fail(w, r, err)
			return
		}
	}
	if !used {
		h.render(w, r, http.StatusUnauthorized, "Confirm it is you", stepView{CSRF: csrf, Error: "That recovery code did not work. Check it and try again."})
		return
	}
	h.attempts.Refund(key)
	h.ledger.forget(ticket)
	if err := h.config.Hooks.SignIn(w, r, member); err != nil {
		h.config.Hooks.Fail(w, r, err)
		return
	}
	h.cookie(w, r, "", -1)
	http.Redirect(w, r, h.config.Home, http.StatusSeeOther)
}
