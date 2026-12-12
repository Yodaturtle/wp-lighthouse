package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// An account with a passkey signs in with the passkey alone or with password and passkey,
// never with the password alone.
func TestPasswordNeedsThePasskey(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	origin := strings.Replace(h.srv.URL, "127.0.0.1", "localhost", 1)
	h.app.Store.SetSetting("base_url", origin)
	const password = "a-long-test-password"

	signIn := func(code string) (*harness, int, string, map[string]any) {
		t.Helper()
		v := h.signedOut()
		var out map[string]any
		status, errCode := v.call("POST", "/api/login", map[string]string{"username": "admin", "password": password, "code": code}, &out)
		return v, status, errCode, out
	}
	signedIn := func(v *harness) bool {
		status, _ := v.call("GET", "/api/session", nil, nil)
		return status == 200
	}

	// Without a passkey the password is enough.
	if v, status, _, _ := signIn(""); status != 200 || !signedIn(v) {
		t.Fatalf("password sign-in without passkey: %d", status)
	}

	key := newSoftKey(t, origin)
	var reg ceremony
	h.must("POST", "/api/account/passkeys/start", map[string]any{}, &reg)
	h.must("POST", "/api/account/passkeys/finish", map[string]any{"id": reg.ID, "name": "Gerät", "credential": key.create(reg)}, nil)

	// The right password now only leads to the passkey.
	v, status, _, out := signIn("")
	if status != 200 || out["passkey_required"] != true || out["code_allowed"] != false || signedIn(v) {
		t.Fatalf("password alone with a passkey: %d %v signed in=%v", status, out, signedIn(v))
	}
	var second ceremony
	v.must("POST", "/api/login", map[string]string{"username": "admin", "password": password}, &second)
	if len(second.Options.PublicKey.AllowCredentials) != 1 || second.Options.PublicKey.UserVerification != "required" {
		t.Fatalf("options of the second step: %+v", second.Options.PublicKey)
	}
	// A wrong password does not reach the passkey.
	w := h.signedOut()
	if status, code := w.call("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong-password"}, nil); status != 401 || code != "LOGIN_FAILED" {
		t.Fatalf("wrong password: %d %s", status, code)
	}
	// A code cannot replace the passkey of an account without authenticator app.
	if _, status, code, _ := signIn("123456"); status != 401 || code != "TOTP_INVALID" {
		t.Fatalf("code in place of the passkey: %d %s", status, code)
	}
	// The ceremony of the second step does not serve the sign-in without password, and the reverse.
	if status, _ := v.call("POST", "/api/login/passkey/finish", map[string]any{"id": second.ID, "credential": key.sign(second)}, nil); status < 400 || signedIn(v) {
		t.Fatalf("second step used as passkey sign-in: %d", status)
	}
	var plain ceremony
	v.must("POST", "/api/login/passkey/start", map[string]any{}, &plain)
	if status, _ := v.call("POST", "/api/login/passkey/second", map[string]any{"id": plain.ID, "credential": key.sign(plain)}, nil); status < 400 || signedIn(v) {
		t.Fatalf("passkey sign-in used as second step: %d", status)
	}
	// Another device's signature is refused.
	other := newSoftKey(t, origin)
	v.must("POST", "/api/login", map[string]string{"username": "admin", "password": password}, &second)
	if status, _ := v.call("POST", "/api/login/passkey/second", map[string]any{"id": second.ID, "credential": other.sign(second)}, nil); status < 400 || signedIn(v) {
		t.Fatalf("unknown passkey accepted: %d", status)
	}
	// Password and passkey together sign in.
	v.must("POST", "/api/login", map[string]string{"username": "admin", "password": password}, &second)
	v.must("POST", "/api/login/passkey/second", map[string]any{"id": second.ID, "credential": key.sign(second)}, nil)
	if !signedIn(v) {
		t.Fatal("not signed in with password and passkey")
	}
	// A ceremony is used once.
	if status, code := h.signedOut().call("POST", "/api/login/passkey/second", map[string]any{"id": second.ID, "credential": key.sign(second)}, nil); status != 409 || code != "PASSKEY_EXPIRED" {
		t.Fatalf("second step used twice: %d %s", status, code)
	}
	// The passkey alone still signs in.
	var login ceremony
	p := h.signedOut()
	p.must("POST", "/api/login/passkey/start", map[string]any{}, &login)
	p.must("POST", "/api/login/passkey/finish", map[string]any{"id": login.ID, "credential": key.sign(login)}, nil)
	if !signedIn(p) {
		t.Fatal("passkey sign-in without password")
	}

	// Confirming an action: the password alone does not do it either.
	h.app.Store.SetSetting("stepup_required", "1")
	h.staleSession("admin")
	if status, code := h.call("POST", "/api/stepup", map[string]string{"password": password}, nil); status != 401 || code != "PASSKEY_REQUIRED" {
		t.Fatalf("confirmation with the password alone: %d %s", status, code)
	}

	// With an authenticator app the code stands in for the passkey.
	secret, _, _ := auth.NewTOTPKey("Lighthouse", "admin")
	enc, _ := h.app.Keys.Encrypt(secret)
	admin, _ := h.app.Store.LocalUserByName("admin")
	h.app.Store.SetTOTPSecret(admin.ID, enc)
	h.app.Store.EnableTOTP(admin.ID, 1)
	if _, status, _, out := signIn(""); status != 200 || out["passkey_required"] != true || out["code_allowed"] != true {
		t.Fatalf("second step with authenticator app: %d %v", status, out)
	}
	if v, status, code, _ := signIn(totpNow(t, secret, 0)); status != 200 || !signedIn(v) {
		t.Fatalf("password and code: %d %s", status, code)
	}

	// Without its passkeys the account signs in with the password again.
	h.app.Store.ClearTOTP(admin.ID)
	h.app.Store.DeletePasskeys(admin.ID)
	if v, status, _, out := signIn(""); status != 200 || out["passkey_required"] == true || !signedIn(v) {
		t.Fatalf("password sign-in after the passkeys were removed: %d %v", status, out)
	}

	// The audit names the way in.
	entries, _, _ := h.app.Store.AuditEntries("", 50, 0)
	found := false
	for _, e := range entries {
		if e.Detail == "@auditlog.login_password_passkey" {
			found = true
		}
	}
	if !found {
		t.Fatal("sign-in with password and passkey not audited")
	}
}
