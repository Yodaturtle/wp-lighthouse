package api_test

import (
	"path/filepath"
	"testing"

	"lighthouse/internal/auth"
	"lighthouse/internal/auth/oidctest"
	"lighthouse/internal/config"
)

type signInCheck struct {
	OK    bool `json:"ok"`
	Steps []struct {
		Key     string `json:"key"`
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
		Skipped bool   `json:"skipped"`
	} `json:"steps"`
}

type signInAnswer struct {
	OIDC struct {
		Status    string       `json:"status"`
		Enabled   bool         `json:"enabled"`
		Issuer    string       `json:"issuer"`
		HasSecret bool         `json:"has_secret"`
		SecretEnv bool         `json:"secret_env"`
		LastCheck *signInCheck `json:"last_check"`
	} `json:"oidc"`
	Check *signInCheck `json:"check"`
	Error string       `json:"error"`
}

// step returns "ok", "failed:<error>", "skipped" or "" for a step of a check.
func (c *signInCheck) step(key string) string {
	if c == nil {
		return ""
	}
	for _, s := range c.Steps {
		if s.Key != key {
			continue
		}
		switch {
		case s.Skipped:
			return "skipped"
		case s.OK:
			return "ok"
		}
		return "failed:" + s.Error
	}
	return ""
}

func (h *harness) signInSettings() signInAnswer {
	h.t.Helper()
	var out signInAnswer
	h.must("GET", "/api/settings", nil, &out)
	return out
}

func TestSignInIsSavedAndSwitchedOnSeparately(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	if got := h.signInSettings().OIDC.Status; got != "unset" {
		t.Fatalf("status before anything is entered: %s", got)
	}

	// Incomplete and wrong settings can be saved; nothing is contacted or switched on.
	var res signInAnswer
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": "not an address", "client_id": "", "enabled": true}, &res)
	if res.OIDC.Status != "saved" || res.OIDC.Enabled || res.Check != nil {
		t.Fatalf("after saving incomplete settings: %+v", res)
	}
	if status, _ := h.call("PUT", "/api/settings/oidc", map[string]any{"issuer": "https://id.example.com\nX: y"}, nil); status != 400 {
		t.Fatalf("a value with a line break: %d", status)
	}
	if status, _ := h.call("PUT", "/api/settings/oidc", map[string]any{"secret_expires": "soon"}, nil); status != 400 {
		t.Fatalf("an expiry date that is none: %d", status)
	}

	// Switching on runs the check; a failed check changes nothing.
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if res.OIDC.Enabled || res.Error != "signin_settings.activation_refused" || res.Check.step("signin_check.public_address") != "ok" ||
		res.Check.step("signin_check.settings") != "failed:errors.oidc_required" || res.Check.step("signin_check.discovery") != "" {
		t.Fatalf("switching on incomplete settings: %+v %+v", res, res.Check)
	}
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": "http://127.0.0.1:9/realms/none", "client_id": "Lighthouse", "client_secret": "s3cret"}, nil)
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if res.OIDC.Enabled || res.Check.step("signin_check.discovery") != "failed:errors.oidc_issuer_unreachable" || res.OIDC.Status != "saved" {
		t.Fatalf("switching on with an unreachable provider: %+v %+v", res, res.Check)
	}
	var state map[string]any
	h.must("GET", "/api/state", nil, &state)
	if state["oidc_enabled"] != false {
		t.Fatalf("the sign-in page offers the central sign-in: %v", state)
	}

	// A provider that does not tell whether the secret is right: the step is left open.
	p := oidctest.New()
	defer p.Close()
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": p.URL, "client_id": "Lighthouse", "client_secret": "s3cret"}, nil)
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/check", nil, &res)
	if !res.Check.OK || res.Check.step("signin_check.discovery") != "ok" || res.Check.step("signin_check.client") != "skipped" || res.OIDC.Enabled {
		t.Fatalf("check against the provider: %+v %+v", res, res.Check)
	}
	// One that does: a wrong secret is refused, the right one goes through.
	p.Secret = "the-right-one"
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if res.OIDC.Enabled || res.Check.step("signin_check.client") != "failed:signin_check.err_client_rejected" {
		t.Fatalf("switching on with a wrong secret: %+v %+v", res, res.Check)
	}
	h.must("PUT", "/api/settings/oidc", map[string]any{"client_secret": "the-right-one"}, nil)
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if !res.OIDC.Enabled || res.OIDC.Status != "active" || res.Error != "" || res.Check.step("signin_check.client") != "ok" {
		t.Fatalf("switching on: %+v %+v", res, res.Check)
	}
	h.must("GET", "/api/state", nil, &state)
	if state["oidc_enabled"] != true {
		t.Fatalf("the sign-in page does not offer the central sign-in: %v", state)
	}

	// Saving something that does not touch the connection checks nothing.
	res = signInAnswer{}
	h.must("PUT", "/api/settings/oidc", map[string]any{"display_name": "Company login"}, &res)
	if res.Check != nil || !res.OIDC.Enabled {
		t.Fatalf("saving a label of the active sign-in: %+v", res)
	}
	// Changed connection data of the active sign-in are checked at once. The sign-in stays on;
	// the interface asks what to do.
	res = signInAnswer{}
	h.must("PUT", "/api/settings/oidc", map[string]any{"client_secret": "wrong-again"}, &res)
	if res.Check == nil || res.Check.OK || !res.OIDC.Enabled || res.OIDC.Status != "active_error" {
		t.Fatalf("saving a wrong secret for the active sign-in: %+v %+v", res, res.Check)
	}
	// A stored secret does not follow to another provider.
	other := oidctest.New()
	defer other.Close()
	res = signInAnswer{}
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": other.URL}, &res)
	if res.OIDC.HasSecret || res.Check.step("signin_check.settings") != "failed:errors.oidc_required" {
		t.Fatalf("the secret went along to another provider: %+v %+v", res, res.Check)
	}

	// Switching off needs no check. It ends the sessions of central accounts, the one of the
	// administrator who did it included; local accounts are not touched.
	central := h.asOIDCUser("central", auth.AdminGrants())
	res = signInAnswer{}
	central.must("POST", "/api/settings/oidc/active", map[string]any{"active": false}, &res)
	if res.OIDC.Enabled || res.OIDC.Status != "saved" {
		t.Fatalf("switching off: %+v", res)
	}
	if status, _ := central.call("GET", "/api/session", nil, nil); status != 401 {
		t.Fatalf("central session after switching off: %d", status)
	}
	if status, _ := h.call("GET", "/api/session", nil, nil); status != 200 {
		t.Fatalf("local session after switching off: %d", status)
	}
	entries, _, _ := h.app.Store.AuditEntries("settings.oidc", 50, 0)
	var on, off bool
	for _, e := range entries {
		on = on || e.Detail == "@auditlog.signin_on"
		off = off || e.Detail == "@auditlog.signin_off"
	}
	if !on || !off {
		t.Fatalf("switching on and off is missing in the log: %+v", entries)
	}
}

func TestSecretsOfTheEnvironmentTakePrecedence(t *testing.T) {
	dir := t.TempDir()
	h := harnessWith(t, &config.Config{DataDir: dir, KeyDir: filepath.Join(dir, "keys"), AllowInsecure: true, Secrets: map[string]string{
		config.SecretOIDCClient: "from-the-environment", config.SecretSMTPPassword: "smtp-from-the-environment",
	}})
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	p.Secret = "from-the-environment"

	// The interface cannot replace the secret; the one of the environment is used.
	var res signInAnswer
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": p.URL, "client_id": "Lighthouse", "client_secret": "typed-in"}, &res)
	if !res.OIDC.SecretEnv || !res.OIDC.HasSecret {
		t.Fatalf("secret of the environment not shown: %+v", res)
	}
	if stored, _ := h.app.Keys.Decrypt(h.app.Store.Setting("oidc_client_secret", "")); stored != "" {
		t.Fatalf("a secret was stored although the environment gives it: %q", stored)
	}
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if !res.OIDC.Enabled || res.Check.step("signin_check.client") != "ok" {
		t.Fatalf("the secret of the environment was not used: %+v %+v", res, res.Check)
	}

	// The same for the mail delivery: shown as given, used, never written to the database.
	var mail struct {
		Mail struct {
			HasPassword bool `json:"has_password"`
			PasswordEnv bool `json:"password_env"`
			SecretEnv   bool `json:"secret_env"`
		} `json:"mail"`
	}
	h.must("PUT", "/api/settings/mail", map[string]any{"method": "smtp", "from": "lighthouse@example.com", "host": "mail.example.com", "port": 587, "security": "starttls",
		"user": "mailer", "password": "typed-in", "log_days": 90}, &mail)
	if !mail.Mail.HasPassword || !mail.Mail.PasswordEnv || mail.Mail.SecretEnv {
		t.Fatalf("mail secrets of the environment: %+v", mail.Mail)
	}
	if stored, _ := h.app.Keys.Decrypt(h.app.Store.Setting("smtp_password", "")); stored != "" {
		t.Fatalf("a mail password was stored although the environment gives it: %q", stored)
	}
	if got := h.app.MailConfig().Password; got != "smtp-from-the-environment" {
		t.Fatalf("mail password in force: %q", got)
	}
}
