// SPDX-License-Identifier: AGPL-3.0-or-later

package passkey_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/airencracken/comfylib/passkey"
	"github.com/airencracken/comfylib/passkey/passkeytest"
)

var routes = []struct{ method, path string }{
	{"GET", passkey.LoginPath}, {"POST", passkey.LoginPath}, {"POST", passkey.OptionsPath}, {"POST", passkey.VerifyPath},
	{"GET", passkey.AccountPath}, {"POST", passkey.AccountPath}, {"POST", passkey.AccountOptionsPath}, {"POST", passkey.AccountRegisterPath},
}

func TestOffByDefaultAndInvisible(t *testing.T) {
	h, err := passkey.New(passkey.Config{PublicURL: "http://192.0.2.1"})
	if err != nil {
		t.Fatalf("an unconfigured instance must not fail: %v", err)
	}
	mux := http.NewServeMux()
	h.Register(mux)
	for _, route := range routes {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(route.method, route.path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s answered %d while passkeys are off", route.method, route.path, w.Code)
		}
	}
	if h.Enabled() || h.SecondStep() || h.Passwordless() || h.SignInButton("token") != "" {
		t.Fatal("disabled handler reports or renders passkeys")
	}
	target, handled, err := h.Start(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/login", nil), 1)
	if handled || target != "" || err != nil {
		t.Fatal("disabled handler took over sign-in")
	}
	var nilHandler *passkey.HTTP
	nilHandler.Register(mux)
	if nilHandler.Enabled() || nilHandler.SignInButton("x") != "" {
		t.Fatal("nil handler is not inert")
	}
}

func TestRoutesExistWhenTurnedOn(t *testing.T) {
	a := newApp(t)
	b := a.browser("token")
	for _, route := range routes {
		w := b.do(route.method, route.path, nil)
		if w.Code == http.StatusNotFound || w.Code == http.StatusMethodNotAllowed {
			t.Errorf("%s %s answered %d", route.method, route.path, w.Code)
		}
	}
}

func TestConfigurationIsChecked(t *testing.T) {
	good := func() passkey.Config {
		m := passkeytest.NewMemory()
		return passkey.Config{SecondStep: true, PublicURL: origin, AppName: "Imvault", Home: "/", Store: m, Recovery: m,
			Hooks: newApp(t).hooks()}
	}
	if _, err := passkey.New(good()); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*passkey.Config){
		"plain http":           func(c *passkey.Config) { c.PublicURL = "http://photos.example.org" },
		"no store":             func(c *passkey.Config) { c.Store = nil },
		"no recovery for step": func(c *passkey.Config) { c.Recovery = nil },
		"no sign-in hook":      func(c *passkey.Config) { c.Hooks.SignIn = nil },
		"no password hook":     func(c *passkey.Config) { c.Hooks.CheckPassword = nil },
		"remote home":          func(c *passkey.Config) { c.Home = "//evil.example" },
		"relative home":        func(c *passkey.Config) { c.Home = "home" },
		"no app name":          func(c *passkey.Config) { c.AppName = "" },
	} {
		c := good()
		change(&c)
		if _, err := passkey.New(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := good()
	c.SecondStep, c.Passwordless, c.Recovery = false, true, nil
	if _, err := passkey.New(c); err != nil {
		t.Fatalf("passwordless alone must not need recovery codes: %v", err)
	}
}

func TestSecondStepWithPasskey(t *testing.T) {
	a := newApp(t)
	b, added := a.enrolled(7, "browser")
	if len(added.Codes) != 10 || added.Redirect != passkey.AccountPath {
		t.Fatalf("first passkey must come with ten recovery codes: %+v", added)
	}
	w := b.post("/login", "member", "7")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != passkey.LoginPath || b.cookies[cookie] == "" {
		t.Fatalf("password step did not hand over: %d %v", w.Code, w.Header())
	}
	page := b.do("GET", passkey.LoginPath, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `data-passkey-sign-in="step"`) ||
		!strings.Contains(page.Body.String(), passkey.ScriptPath) || page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("step page: %d %s", page.Code, page.Body)
	}
	w = b.verify("step", b.assert("step"))
	if w.Code != http.StatusOK || decode(t, w).Redirect != "/home" || b.member() != 7 {
		t.Fatalf("passkey step failed: %d %s", w.Code, w.Body)
	}
	if _, ok := b.cookies[cookie]; ok {
		t.Fatal("step cookie survived sign-in")
	}
}

func TestMemberWithoutPasskeyKeepsTheirUsualSignIn(t *testing.T) {
	a := newApp(t)
	b := a.browser("browser")
	w := b.post("/login", "member", "3")
	if w.Header().Get("Location") != "/home" || b.member() != 3 {
		t.Fatal("a member without passkeys was sent to the passkey step")
	}
}

func TestRecoveryCodeFinishesTheStepOnce(t *testing.T) {
	a := newApp(t)
	b, added := a.enrolled(7, "browser")
	b.post("/login", "member", "7")
	w := b.post(passkey.LoginPath, "code", strings.ToLower(added.Codes[0]))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/home" || b.member() != 7 {
		t.Fatalf("recovery code refused: %d %s", w.Code, w.Body)
	}
	again := a.browser("other")
	again.post("/login", "member", "7")
	w = again.post(passkey.LoginPath, "code", added.Codes[0])
	if w.Code != http.StatusUnauthorized || again.member() != 0 {
		t.Fatalf("a used recovery code worked again: %d", w.Code)
	}
	for _, code := range []string{"123456", strings.Repeat("A", 40), ""} {
		if w := again.post(passkey.LoginPath, "code", code); w.Code == http.StatusSeeOther && again.member() != 0 {
			t.Fatalf("code %q signed in", code)
		}
	}
}

func TestStepAttemptsRunOut(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(7, "browser")
	b.post("/login", "member", "7")
	for range 5 {
		if w := b.post(passkey.LoginPath, "code", "AAAAA-AAAAA"); w.Code != http.StatusUnauthorized {
			t.Fatalf("wrong code answered %d", w.Code)
		}
	}
	if w := b.post(passkey.LoginPath, "code", "AAAAA-AAAAA"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/login" {
		t.Fatalf("sixth attempt answered %d %v", w.Code, w.Header())
	}
}

func TestStepNeedsTheTicketFromThisBrowser(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(7, "browser")
	b.post("/login", "member", "7")
	thief := a.browser("thief")
	thief.cookies[cookie] = b.cookies[cookie]
	if w := thief.post(passkey.OptionsPath, "mode", "step"); w.Code != http.StatusGone {
		t.Fatalf("a stolen ticket opened the step: %d", w.Code)
	}
	if w := thief.do("GET", passkey.LoginPath, nil); w.Code != http.StatusSeeOther {
		t.Fatalf("a stolen ticket showed the step page: %d", w.Code)
	}
	if w := a.browser("fresh").do("GET", passkey.LoginPath, nil); w.Code != http.StatusSeeOther {
		t.Fatal("step page shown without a ticket")
	}
}

func TestPasswordlessSignIn(t *testing.T) {
	for _, alg := range []int{passkeytest.ES256, passkeytest.EdDSA, passkeytest.RS256} {
		a := newApp(t)
		setup := a.browser("setup")
		setup.signIn(9)
		setup.auth.Algorithm = alg
		setup.addPasskey("Phone")
		b := a.browser("browser")
		b.auth = setup.auth
		w := b.verify("sign-in", b.assert("sign-in"))
		if w.Code != http.StatusOK || b.member() != 9 || decode(t, w).Redirect != "/home" {
			t.Fatalf("alg %d: %d %s", alg, w.Code, w.Body)
		}
		creds, _ := a.store.Credentials(context.Background(), 9)
		if creds[0].LastUsed.IsZero() {
			t.Fatal("last use not recorded")
		}
	}
}

func TestPasswordlessRequiresUserVerification(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "browser")
	b.auth.UserVerified = false
	if w := b.verify("sign-in", b.assert("sign-in")); w.Code != http.StatusUnauthorized || b.member() != 0 {
		t.Fatalf("passwordless sign-in without verification: %d", w.Code)
	}
	// The second step only prefers verification: the password came first.
	b.post("/login", "member", "9")
	if w := b.verify("step", b.assert("step")); w.Code != http.StatusOK {
		t.Fatalf("second step without verification refused: %d %s", w.Code, w.Body)
	}
}

func TestPasswordlessDoesNotRevealAccounts(t *testing.T) {
	a := newApp(t)
	known, _ := a.enrolled(9, "known")
	stranger := a.browser("stranger")
	stranger.auth.Algorithm = passkeytest.ES256
	// The stranger's passkey was made for this site but never saved.
	other := newApp(t)
	o := other.browser("o")
	o.signIn(1)
	o.addPasskey("Elsewhere")
	stranger.auth = o.auth

	unknown := stranger.verify("sign-in", stranger.assert("sign-in"))
	bad := known.verify("sign-in", corrupt(t, known.assert("sign-in")))
	if unknown.Code != bad.Code || unknown.Body.String() != bad.Body.String() || unknown.Code != http.StatusUnauthorized {
		t.Fatalf("unknown passkey and bad signature answer differently:\n%d %s\n%d %s", unknown.Code, unknown.Body, bad.Code, bad.Body)
	}
	options := decode(t, stranger.post(passkey.OptionsPath, "mode", "sign-in"))
	var request struct {
		Allow []any `json:"allowCredentials"`
	}
	if err := json.Unmarshal(options.PublicKey, &request); err != nil || len(request.Allow) != 0 {
		t.Fatalf("passwordless options list passkeys: %s", options.PublicKey)
	}
}

// corrupt flips the last bit of an assertion's signature.
func corrupt(t *testing.T, assertion string) string {
	t.Helper()
	var parsed map[string]any
	if err := json.Unmarshal([]byte(assertion), &parsed); err != nil {
		t.Fatal(err)
	}
	response := parsed["response"].(map[string]any)
	sig, err := base64.RawURLEncoding.DecodeString(response["signature"].(string))
	if err != nil {
		t.Fatal(err)
	}
	sig[len(sig)-1] ^= 1
	response["signature"] = base64.RawURLEncoding.EncodeToString(sig)
	forged, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	return string(forged)
}

func TestAssertionCannotBeReplayed(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "browser")
	credential := b.assert("sign-in")
	if w := b.verify("sign-in", credential); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := b.verify("sign-in", credential); w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed assertion answered %d", w.Code)
	}
}

func TestChallengeIsBoundToTheBrowserAndCeremony(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "browser")
	credential := b.assert("sign-in")
	other := a.browser("other")
	if w := other.verify("sign-in", credential); w.Code != http.StatusUnauthorized {
		t.Fatalf("challenge redeemed from another browser: %d", w.Code)
	}
	b.post("/login", "member", "9")
	stepCredential := b.assert("sign-in")
	if w := b.verify("step", stepCredential); w.Code != http.StatusUnauthorized {
		t.Fatalf("a passwordless challenge passed the second step: %d", w.Code)
	}
}

func TestStepRefusesAnotherMembersPasskey(t *testing.T) {
	a := newApp(t)
	victim := a.browser("victim")
	victim.post("/login", "member", "1") // no passkey: signs in normally
	mallory, _ := a.enrolled(2, "mallory")
	_, _ = a.enrolled(1, "victim-setup")
	// Mallory knows member 1's password and starts the step for member 1,
	// then answers with her own passkey.
	mallory.post("/login", "member", "1")
	w := mallory.post(passkey.OptionsPath, "mode", "step")
	var options map[string]any
	_ = json.Unmarshal(decode(t, w).PublicKey, &options)
	options["allowCredentials"] = []any{}
	raw, _ := json.Marshal(options)
	credential, err := mallory.auth.Get(raw)
	if err != nil {
		t.Fatal(err)
	}
	if w := mallory.verify("step", string(credential)); w.Code != http.StatusUnauthorized || mallory.member() != 0 {
		t.Fatalf("another member's passkey passed the step: %d", w.Code)
	}
}

func TestSignatureCounters(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "browser")
	for range 3 {
		if w := b.verify("sign-in", b.assert("sign-in")); w.Code != http.StatusOK {
			t.Fatalf("counter that stays at zero refused: %d", w.Code)
		}
	}
	a2 := newApp(t)
	setup := a2.browser("setup")
	setup.signIn(9)
	setup.auth.CounterStep = 1
	setup.addPasskey("Key")
	b2 := a2.browser("b2")
	b2.auth = setup.auth
	copied := setup.auth.Clone()
	for range 3 {
		if w := b2.verify("sign-in", b2.assert("sign-in")); w.Code != http.StatusOK {
			t.Fatalf("growing counter refused: %d", w.Code)
		}
	}
	thief := a2.browser("thief")
	thief.auth = copied
	if w := thief.verify("sign-in", thief.assert("sign-in")); w.Code != http.StatusUnauthorized || thief.member() != 0 {
		t.Fatalf("a copied key with an old counter signed in: %d", w.Code)
	}
	if len(a2.suspicious) != 1 || a2.suspicious[0] != 9 {
		t.Fatalf("suspicious hook calls: %v", a2.suspicious)
	}
	b2.auth.SetCounter(0)
	b2.auth.CounterStep = 0
	if w := b2.verify("sign-in", b2.assert("sign-in")); w.Code != http.StatusUnauthorized {
		t.Fatal("a counter that fell back to zero was accepted")
	}
}

func TestTamperedResponsesAreRefused(t *testing.T) {
	for name, tamper := range map[string]func(clientData, authData []byte) ([]byte, []byte){
		"other origin": func(c, d []byte) ([]byte, []byte) {
			return bytes.Replace(c, []byte(origin), []byte("https://evil.example"), 1), d
		},
		"other type": func(c, d []byte) ([]byte, []byte) {
			return bytes.Replace(c, []byte("webauthn.get"), []byte("webauthn.create"), 1), d
		},
		"other RP": func(c, d []byte) ([]byte, []byte) {
			hash := sha256.Sum256([]byte("evil.example"))
			return c, append(hash[:], d[32:]...)
		},
		"no presence": func(c, d []byte) ([]byte, []byte) { d[32] &^= 1; return c, d },
	} {
		t.Run(name, func(t *testing.T) {
			a := newApp(t)
			b, _ := a.enrolled(9, "browser")
			b.auth.Edit = tamper
			if w := b.verify("sign-in", b.assert("sign-in")); w.Code != http.StatusUnauthorized || b.member() != 0 {
				t.Fatalf("tampered assertion answered %d", w.Code)
			}
		})
	}
}

func TestRegistrationIsStrict(t *testing.T) {
	a := newApp(t)
	b := a.browser("browser")
	b.signIn(4)
	if w := b.post(passkey.AccountOptionsPath, "password", "wrong"); w.Code != http.StatusForbidden {
		t.Fatalf("wrong password answered %d", w.Code)
	}
	options := decode(t, b.post(passkey.AccountOptionsPath, "password", password))
	b.auth.Origin = "https://evil.example"
	credential, err := b.auth.Create(options.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if w := b.post(passkey.AccountRegisterPath, "credential", string(credential)); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("registration from another origin answered %d", w.Code)
	}
	b.auth = passkeytest.NewAuthenticator(origin)
	b.addPasskey("")
	creds, _ := a.store.Credentials(context.Background(), 4)
	if len(creds) != 1 || creds[0].Name != "Passkey" {
		t.Fatalf("saved %+v", creds)
	}
	// The same authenticator is excluded from registering twice.
	options = decode(t, b.post(passkey.AccountOptionsPath, "password", password))
	if _, err := b.auth.Create(options.PublicKey); err == nil {
		t.Fatal("excludeCredentials did not list the saved passkey")
	}
	// A challenge is used once even for registration.
	other := passkeytest.NewAuthenticator(origin)
	credential, _ = other.Create(options.PublicKey)
	if w := b.post(passkey.AccountRegisterPath, "credential", string(credential)); w.Code != http.StatusOK {
		t.Fatalf("second passkey: %d %s", w.Code, w.Body)
	}
	if w := b.post(passkey.AccountRegisterPath, "credential", string(credential)); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("replayed registration answered %d", w.Code)
	}
}

func TestOptionsContract(t *testing.T) {
	a := newApp(t)
	a.names[4] = "ana"
	a.names[5] = "ana"
	b := a.browser("browser")
	b.signIn(4)
	w := b.post(passkey.AccountOptionsPath, "password", password)
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers %v", w.Header())
	}
	var o struct {
		Challenge string `json:"challenge"`
		RP        struct{ ID, Name string }
		User      struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		}
		Params []struct {
			Type string `json:"type"`
			Alg  int    `json:"alg"`
		} `json:"pubKeyCredParams"`
		Timeout     int    `json:"timeout"`
		Attestation string `json:"attestation"`
		Selection   struct {
			ResidentKey      string `json:"residentKey"`
			UserVerification string `json:"userVerification"`
		} `json:"authenticatorSelection"`
		Exclude []any `json:"excludeCredentials"`
	}
	if err := json.Unmarshal(decode(t, w).PublicKey, &o); err != nil {
		t.Fatal(err)
	}
	handle, err := base64.RawURLEncoding.DecodeString(o.User.ID)
	if err != nil || len(handle) != 32 || bytes.Contains(handle, []byte("ana")) {
		t.Fatalf("user handle %q", o.User.ID)
	}
	if o.RP.ID != "photos.example.org" || o.RP.Name != "Imvault" || o.User.Name != "ana" || o.Attestation != "none" ||
		o.Timeout != 300000 || len(o.Params) != 3 || o.Params[0].Alg != -8 || o.Params[1].Alg != -7 || o.Params[2].Alg != -257 ||
		o.Selection.ResidentKey != "preferred" || o.Selection.UserVerification != "preferred" || o.Exclude == nil {
		t.Fatalf("options %+v", o)
	}
	challenge, err := base64.RawURLEncoding.DecodeString(o.Challenge)
	if err != nil || len(challenge) != 32 {
		t.Fatal("challenge", o.Challenge)
	}
	// Another member with the same name gets an unrelated handle.
	c := a.browser("c")
	c.signIn(5)
	var o2 struct {
		User struct {
			ID string `json:"id"`
		}
	}
	_ = json.Unmarshal(decode(t, c.post(passkey.AccountOptionsPath, "password", password)).PublicKey, &o2)
	if o2.User.ID == o.User.ID {
		t.Fatal("two members share a user handle")
	}
}

func TestLaterPasskeysShareTheHandle(t *testing.T) {
	a := newApp(t)
	b := a.browser("b")
	b.signIn(4)
	first := b.addPasskey("One")
	b.auth = passkeytest.NewAuthenticator(origin)
	second := b.addPasskey("Two")
	if len(first.Codes) != 10 || len(second.Codes) != 0 {
		t.Fatal("recovery codes must come only with the first passkey")
	}
	creds, _ := a.store.Credentials(context.Background(), 4)
	if len(creds) != 2 || !bytes.Equal(creds[0].UserHandle, creds[1].UserHandle) {
		t.Fatal("one member's passkeys do not share a handle")
	}
}

func TestRemovingTheLastPasskey(t *testing.T) {
	a := newApp(t)
	b := a.browser("b")
	b.signIn(4)
	b.addPasskey("One")
	creds, _ := a.store.Credentials(context.Background(), 4)
	id := base64.RawURLEncoding.EncodeToString(creds[0].ID)
	a.noPassword[4] = true
	if w := b.post(passkey.AccountPath, "action", "remove", "id", id, "password", password); w.Code != http.StatusConflict {
		t.Fatalf("removed the only way to sign in: %d", w.Code)
	}
	if w := b.post(passkey.AccountPath, "action", "remove", "id", id, "password", "wrong"); w.Code != http.StatusForbidden {
		t.Fatalf("removal without the password answered %d", w.Code)
	}
	a.noPassword[4] = false
	if w := b.post(passkey.AccountPath, "action", "remove", "id", id, "password", password); w.Code != http.StatusSeeOther {
		t.Fatalf("removal with a password to fall back on answered %d %s", w.Code, w.Body)
	}
	if w := b.post(passkey.AccountPath, "action", "remove", "id", id, "password", password); w.Code != http.StatusNotFound {
		t.Fatalf("removing a missing passkey answered %d", w.Code)
	}
	// With no passkey left the member signs in with their password alone.
	fresh := a.browser("fresh")
	fresh.post("/login", "member", "4")
	if fresh.member() != 4 {
		t.Fatal("member locked out after removing their passkey")
	}
}

func TestReplacingRecoveryCodes(t *testing.T) {
	a := newApp(t)
	b := a.browser("b")
	b.signIn(4)
	old := b.addPasskey("One").Codes
	w := b.post(passkey.AccountPath, "action", "codes", "password", password)
	if w.Code != http.StatusOK || strings.Count(w.Body.String(), "<li><code>") != 10 {
		t.Fatalf("replace codes: %d %s", w.Code, w.Body)
	}
	if ok, _ := a.store.UseRecoveryCode(context.Background(), 4, old[0]); ok {
		t.Fatal("an old code survived replacement")
	}
	if n, _ := a.store.RecoveryCodesLeft(context.Background(), 4); n != 10 {
		t.Fatalf("codes left %d", n)
	}
	if w := b.post(passkey.AccountPath, "action", "explode", "password", password); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown action answered %d", w.Code)
	}
}

func TestAccountPage(t *testing.T) {
	a := newApp(t)
	b := a.browser("b")
	if w := b.do("GET", passkey.AccountPath, nil); w.Code != http.StatusSeeOther {
		t.Fatal("signed-out account page")
	}
	b.signIn(4)
	page := b.do("GET", passkey.AccountPath, nil).Body.String()
	if !strings.Contains(page, "You have no passkeys.") || !strings.Contains(page, "data-passkey-register hidden") {
		t.Fatal(page)
	}
	b.addPasskey(`<script>alert(1)</script>`)
	page = b.do("GET", passkey.AccountPath, nil).Body.String()
	if strings.Contains(page, "<script>alert") || !strings.Contains(page, "&lt;script&gt;") || !strings.Contains(page, "Recovery codes left: 10.") {
		t.Fatal(page)
	}
}

func TestFormsNeedTheCSRFToken(t *testing.T) {
	a := newApp(t)
	b := a.browser("token")
	b.signIn(4)
	for _, route := range routes {
		if route.method != "POST" {
			continue
		}
		forged := a.browser("token")
		forged.cookies["session"] = b.cookies["session"]
		forged.csrf = "forged"
		if w := forged.post(route.path, "mode", "sign-in", "password", password); w.Code != http.StatusForbidden {
			t.Errorf("%s with a wrong token answered %d", route.path, w.Code)
		}
		w := b.do("POST", route.path+"?csrf=token&csrf=token", nil)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s with a repeated token answered %d", route.path, w.Code)
		}
	}
	empty := a.browser("")
	if w := empty.post(passkey.OptionsPath, "mode", "sign-in"); w.Code != http.StatusForbidden {
		t.Fatalf("a browser without a token got a challenge: %d", w.Code)
	}
}

func TestRateLimitHook(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "b")
	a.refuse = true
	if w := b.post(passkey.OptionsPath, "mode", "sign-in"); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("refused address answered %d", w.Code)
	}
	if w := b.verify("sign-in", "{}"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("refused address answered %d", w.Code)
	}
}

func TestBuiltInAttemptLimitPerMember(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "b")
	for i := range 12 {
		if w := b.verify("sign-in", corrupt(t, b.assert("sign-in"))); w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d answered %d", i, w.Code)
		}
	}
	if w := b.verify("sign-in", b.assert("sign-in")); w.Code != http.StatusTooManyRequests {
		t.Fatalf("thirteenth attempt answered %d", w.Code)
	}
}

func TestOnlyTheTurnedOnModesWork(t *testing.T) {
	a := newApp(t, func(c *passkey.Config) { c.Passwordless = false })
	b, _ := a.enrolled(9, "b")
	if w := b.post(passkey.OptionsPath, "mode", "sign-in"); w.Code != http.StatusNotFound {
		t.Fatalf("passwordless answered %d while off", w.Code)
	}
	if a.h.SignInButton("t") != "" {
		t.Fatal("sign-in button rendered while passwordless is off")
	}
	s := newApp(t, func(c *passkey.Config) { c.SecondStep, c.Recovery = false, nil })
	sb, added := s.enrolled(9, "b")
	if len(added.Codes) != 0 {
		t.Fatal("recovery codes issued without the second step")
	}
	sb.post("/login", "member", "9")
	if sb.member() != 9 {
		t.Fatal("password sign-in asked for a passkey while the second step is off")
	}
	button := string(s.h.SignInButton(`"><script>`))
	if !strings.Contains(button, "hidden") || strings.Contains(button, `"><script>`) || !strings.Contains(button, passkey.ScriptPath) {
		t.Fatal(button)
	}
}

func TestExpiredChallengeIsRefused(t *testing.T) {
	a := newApp(t)
	now := fixedNow
	passkey.SetClock(a.h, func() time.Time { return now })
	b, _ := a.enrolled(9, "b")
	credential := b.assert("sign-in")
	now = now.Add(5 * time.Minute)
	if w := b.verify("sign-in", credential); w.Code != http.StatusUnauthorized {
		t.Fatalf("expired challenge answered %d", w.Code)
	}
}

type failingStore struct {
	*passkeytest.Memory
}

func (failingStore) Add(context.Context, int64, passkey.Credential) error {
	return passkey.ErrDuplicate
}

func TestDuplicateCredentialIsReported(t *testing.T) {
	a := newApp(t, func(c *passkey.Config) { c.Store = failingStore{passkeytest.NewMemory()} })
	b := a.browser("b")
	b.signIn(4)
	options := decode(t, b.post(passkey.AccountOptionsPath, "password", password))
	credential, _ := b.auth.Create(options.PublicKey)
	if w := b.post(passkey.AccountRegisterPath, "credential", string(credential)); w.Code != http.StatusConflict {
		t.Fatalf("duplicate answered %d", w.Code)
	}
}

func TestMalformedCredentialJSON(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "b")
	b.signIn(9)
	for _, raw := range []string{"", "null", "[]", `{"id":1}`, strings.Repeat("{", 1000), `{"type":"public-key","id":"AA","rawId":"AA"}`} {
		if w := b.verify("sign-in", raw); w.Code != http.StatusUnauthorized {
			t.Errorf("%q answered %d", raw, w.Code)
		}
		if w := b.post(passkey.AccountRegisterPath, "credential", raw); w.Code != http.StatusUnprocessableEntity {
			t.Errorf("register %q answered %d", raw, w.Code)
		}
	}
	if w := b.post(passkey.VerifyPath, "mode", "other", "credential", "{}"); w.Code != http.StatusForbidden {
		t.Fatalf("unknown mode answered %d", w.Code)
	}
}

func TestStoreContract(t *testing.T) {
	passkeytest.CheckStore(t, func(*testing.T) passkey.Store { return passkeytest.NewMemory() })
	passkeytest.CheckRecovery(t, func(*testing.T) passkey.RecoveryCodes { return passkeytest.NewMemory() })
}

// FuzzVerify posts arbitrary credential JSON: the answer is always a
// refusal, never a crash or an unexpected failure.
func FuzzVerify(f *testing.F) {
	f.Add(`{"id":"AA","rawId":"AA","type":"public-key","response":{"clientDataJSON":"e30","authenticatorData":"AA","signature":"AA"}}`, "sign-in")
	f.Add("{}", "step")
	f.Fuzz(func(t *testing.T, credential, mode string) {
		a := newApp(t)
		b := a.browser("b")
		w := b.verify(mode, credential)
		if w.Code == http.StatusOK || w.Code >= 500 {
			t.Fatalf("answered %d", w.Code)
		}
	})
}

func TestOnlyNoneAttestationIsAccepted(t *testing.T) {
	a := newApp(t)
	b := a.browser("b")
	b.signIn(4)
	options := decode(t, b.post(passkey.AccountOptionsPath, "password", password))
	credential, err := b.auth.Create(options.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Response struct {
			AttestationObject string `json:"attestationObject"`
		} `json:"response"`
	}
	if err := json.Unmarshal(credential, &parsed); err != nil {
		t.Fatal(err)
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parsed.Response.AttestationObject)
	value, _, err := passkey.DecodeCBOR(raw)
	if err != nil {
		t.Fatal(err)
	}
	authData := value.(map[any]any)["authData"].([]byte)
	if err := passkey.CheckAttestation(origin, raw); err != nil {
		t.Fatalf("none attestation refused: %v", err)
	}
	for name, object := range map[string]map[any]any{
		"packed":            {"fmt": "packed", "attStmt": map[any]any{"alg": -7, "sig": []byte{1}}, "authData": authData},
		"packed, no claims": {"fmt": "packed", "attStmt": map[any]any{}, "authData": authData},
		"none with a claim": {"fmt": "none", "attStmt": map[any]any{"x": 1}, "authData": authData},
		"extra member":      {"fmt": "none", "attStmt": map[any]any{}, "authData": authData, "x": 1},
		"missing authData":  {"fmt": "none", "attStmt": map[any]any{}},
		"authData as text":  {"fmt": "none", "attStmt": map[any]any{}, "authData": "x"},
	} {
		if err := passkey.CheckAttestation(origin, passkeytest.Encode(object)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRegistrationCredentialIDMustMatch(t *testing.T) {
	a := newApp(t)
	b := a.browser("b")
	b.signIn(4)
	options := decode(t, b.post(passkey.AccountOptionsPath, "password", password))
	credential, err := b.auth.Create(options.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	_ = json.Unmarshal(credential, &parsed)
	parsed["id"], parsed["rawId"] = "AAAA", "AAAA"
	edited, _ := json.Marshal(parsed)
	if w := b.post(passkey.AccountRegisterPath, "credential", string(edited)); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("mismatched credential ID answered %d", w.Code)
	}
}

func TestPasswordlessNeedsTheUserHandle(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "b")
	var parsed map[string]any
	_ = json.Unmarshal([]byte(b.assert("sign-in")), &parsed)
	parsed["response"].(map[string]any)["userHandle"] = ""
	edited, _ := json.Marshal(parsed)
	if w := b.verify("sign-in", string(edited)); w.Code != http.StatusUnauthorized || b.member() != 0 {
		t.Fatalf("assertion without a user handle answered %d", w.Code)
	}
	_ = json.Unmarshal([]byte(b.assert("sign-in")), &parsed)
	parsed["response"].(map[string]any)["userHandle"] = base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	edited, _ = json.Marshal(parsed)
	if w := b.verify("sign-in", string(edited)); w.Code != http.StatusUnauthorized {
		t.Fatalf("assertion with another user handle answered %d", w.Code)
	}
}

type racingStore struct {
	*passkeytest.Memory
}

func (racingStore) RecordUse(context.Context, []byte, uint32, uint32, time.Time) (bool, error) {
	return false, nil
}

func TestLosingTheCounterRaceRefusesSignIn(t *testing.T) {
	a := newApp(t)
	b, _ := a.enrolled(9, "b")
	a2 := newApp(t, func(c *passkey.Config) { c.Store = racingStore{a.store} })
	b2 := a2.browser("b2")
	b2.auth = b.auth
	if w := b2.verify("sign-in", b2.assert("sign-in")); w.Code != http.StatusUnauthorized || b2.member() != 0 {
		t.Fatalf("a sign-in that lost the counter update answered %d", w.Code)
	}
}
