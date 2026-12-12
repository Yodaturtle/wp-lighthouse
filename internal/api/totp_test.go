package api_test

import (
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
)

func TestSecondFactorOfLocalAccount(t *testing.T) {
	// Codes depend on the 30-second period; stay clear of its edge so the test cannot straddle it.
	if rest := 30 - time.Now().Unix()%30; rest < 8 {
		time.Sleep(time.Duration(rest) * time.Second)
	}
	h := newHarness(t)
	h.setupAndLogin()
	code := func(secret string, offset time.Duration) string {
		c, err := auth.TOTPCode(secret, time.Now().Add(offset))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	sessionTOTP := func() bool {
		var sess struct {
			User struct {
				TOTP bool `json:"totp_enabled"`
			} `json:"user"`
		}
		h.must("GET", "/api/session", nil, &sess)
		return sess.User.TOTP
	}

	// Setting up needs the password; the factor only counts after a code confirmed it.
	if status, _ := h.call("POST", "/api/account/totp/start", map[string]any{"password": "wrong"}, nil); status != 401 {
		t.Fatalf("setup with a wrong password: %d", status)
	}
	if status, _ := h.call("POST", "/api/account/totp/enable", map[string]any{"code": "123456"}, nil); status != 400 {
		t.Fatalf("enable without setup: %d", status)
	}
	var start struct{ Secret, URI string }
	h.must("POST", "/api/account/totp/start", map[string]any{"password": "a-long-test-password"}, &start)
	if len(start.Secret) != 32 || !strings.HasPrefix(start.URI, "otpauth://totp/Test:admin?") {
		t.Fatalf("setup answer: %+v", start)
	}
	if status, code := h.call("POST", "/api/account/totp/enable", map[string]any{"code": "000000"}, nil); status != 401 || code != "TOTP_INVALID" || sessionTOTP() {
		t.Fatalf("wrong confirmation code: %d %s", status, code)
	}
	h.must("POST", "/api/account/totp/enable", map[string]any{"code": code(start.Secret, -30*time.Second)}, nil)
	if !sessionTOTP() {
		t.Fatal("second factor not active after the confirmation")
	}
	if status, _ := h.call("POST", "/api/account/totp/start", map[string]any{"password": "a-long-test-password"}, nil); status != 409 {
		t.Fatalf("setup while active: %d", status)
	}
	for _, path := range []string{"/api/users", "/api/session", "/api/settings", "/api/audit"} {
		if _, body := h.get(path); strings.Contains(body, start.Secret) || strings.Contains(body, "totp_secret") {
			t.Fatalf("%s leaks the secret", path)
		}
	}

	// Sign-in: the password alone is not enough any more, and it is checked first.
	jar, _ := cookiejar.New(nil)
	fresh := &harness{t: t, app: h.app, srv: h.srv, client: &http.Client{Jar: jar}}
	creds := func(password, c string) map[string]any {
		return map[string]any{"username": "admin", "password": password, "code": c}
	}
	if status, e := fresh.call("POST", "/api/login", creds("wrong-password", code(start.Secret, 0)), nil); status != 401 || e != "LOGIN_FAILED" {
		t.Fatalf("wrong password with a valid code: %d %s", status, e)
	}
	if status, e := fresh.call("POST", "/api/login", creds("a-long-test-password", ""), nil); status != 401 || e != "TOTP_REQUIRED" {
		t.Fatalf("sign-in without a code: %d %s", status, e)
	}
	if status, _ := fresh.call("GET", "/api/session", nil, nil); status != 401 {
		t.Fatal("a session exists before the code was given")
	}
	if status, e := fresh.call("POST", "/api/login", creds("a-long-test-password", "000000"), nil); status != 401 || e != "TOTP_INVALID" {
		t.Fatalf("sign-in with a wrong code: %d %s", status, e)
	}
	// The code that confirmed the setup was used; it does not work a second time.
	if status, e := fresh.call("POST", "/api/login", creds("a-long-test-password", code(start.Secret, -30*time.Second)), nil); status != 401 || e != "TOTP_INVALID" {
		t.Fatalf("replayed code accepted: %d %s", status, e)
	}
	current := code(start.Secret, 0)
	fresh.must("POST", "/api/login", creds("a-long-test-password", current), nil)
	other, _ := cookiejar.New(nil)
	second := &harness{t: t, app: h.app, srv: h.srv, client: &http.Client{Jar: other}}
	if status, e := second.call("POST", "/api/login", creds("a-long-test-password", current), nil); status != 401 || e != "TOTP_INVALID" {
		t.Fatalf("the same code opened a second session: %d %s", status, e)
	}

	// A fresh confirmation for sensitive actions asks for the code as well.
	if status, e := fresh.call("POST", "/api/stepup", map[string]any{"password": "a-long-test-password"}, nil); status != 401 || e != "TOTP_INVALID" {
		t.Fatalf("confirmation without a code: %d %s", status, e)
	}
	fresh.must("POST", "/api/stepup", map[string]any{"password": "a-long-test-password", "code": code(start.Secret, 30*time.Second)}, nil)

	// Switching off needs password and code. (Rewind the used step: all three codes of the window are spent.)
	user, _ := h.app.Store.LocalUserByName("admin")
	h.app.Store.EnableTOTP(user.ID, 0)
	if status, _ := fresh.call("POST", "/api/account/totp/disable", map[string]any{"password": "a-long-test-password", "code": "000000"}, nil); status != 401 {
		t.Fatalf("switched off with a wrong code: %d", status)
	}
	if status, _ := fresh.call("POST", "/api/account/totp/disable", map[string]any{"password": "wrong", "code": code(start.Secret, 0)}, nil); status != 401 {
		t.Fatalf("switched off with a wrong password: %d", status)
	}
	fresh.must("POST", "/api/account/totp/disable", map[string]any{"password": "a-long-test-password", "code": code(start.Secret, 0)}, nil)
	if sessionTOTP() {
		t.Fatal("second factor still active")
	}
	second.must("POST", "/api/login", creds("a-long-test-password", ""), nil)

	// The way back in after a lost authenticator: the reset at start removes the factor.
	h.must("POST", "/api/account/totp/start", map[string]any{"password": "a-long-test-password"}, &start)
	h.must("POST", "/api/account/totp/enable", map[string]any{"code": code(start.Secret, 0)}, nil)
	if n := h.app.Store.ClearAllTOTP(); n != 1 || sessionTOTP() {
		t.Fatalf("reset removed %d factors", n)
	}

	// Guessing codes is limited like guessing passwords.
	h.must("POST", "/api/account/totp/start", map[string]any{"password": "a-long-test-password"}, &start)
	limited := false
	for i := 0; i < 12 && !limited; i++ {
		status, e := h.call("POST", "/api/account/totp/enable", map[string]any{"code": "000000"}, nil)
		limited = status == 429 && e == "RATE_LIMITED"
	}
	if !limited {
		t.Fatal("unlimited attempts for the confirmation code")
	}

	// Accounts of the central sign-in get their second factor there.
	op := h.asOIDCUser("central", auth.AdminGrants())
	if status, _ := op.call("POST", "/api/account/totp/start", map[string]any{"password": "x"}, nil); status != 400 {
		t.Fatalf("second factor for a central account: %d", status)
	}
}
