package api_test

import (
	"net/http"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// Where a second factor is required, a local account without one may only set it up; an account
// marked as exempt keeps signing in with its password alone, and central accounts are not concerned.
func TestSecondFactorRequired(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	const pw = "another-long-test-password"
	create := func(name string) int64 {
		var out struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/users", map[string]any{"username": name, "password": pw}, &out)
		return out.ID
	}
	create("bob")
	glassID := create("glass")
	h.must("PATCH", "/api/users/"+itoa(glassID), map[string]any{"factor_exempt": true}, nil)
	bob, glass := h.as("bob", pw), h.as("glass", pw)
	central := h.asOIDCUser("carla", auth.Grants{Sysadmin: true})

	type sessionFacts struct {
		Required bool `json:"second_factor_required"`
		Setup    bool `json:"second_factor_setup"`
	}
	facts := func(c *harness) sessionFacts {
		var s sessionFacts
		c.must("GET", "/api/session", nil, &s)
		return s
	}
	setUp := func(c *harness, password string) string {
		var start struct{ Secret string }
		c.must("POST", "/api/account/totp/start", map[string]any{"password": password}, &start)
		c.must("POST", "/api/account/totp/enable", map[string]any{"code": totpNow(t, start.Secret, -30*time.Second)}, nil)
		return start.Secret
	}

	// Not required: everybody works as before.
	if status, _ := bob.call("GET", "/api/sites", nil, nil); status != http.StatusOK || facts(bob).Required || facts(bob).Setup {
		t.Fatalf("before the requirement: %d %+v", status, facts(bob))
	}

	// The administrator sets up the own factor and switches the requirement on.
	setUp(h, "a-long-test-password")
	h.must("PUT", "/api/settings/general", map[string]any{"second_factor_required": true}, nil)
	if f := facts(h); !f.Required || f.Setup {
		t.Fatalf("administrator with a factor: %+v", f)
	}

	// An account without a factor: its session only opens the set-up, also a new sign-in.
	closed := [][2]string{{"GET", "/api/sites"}, {"GET", "/api/users"}, {"GET", "/api/settings"}, {"GET", "/api/events"}, {"GET", "/api/backups"},
		{"POST", "/api/jobs"}, {"PUT", "/api/settings/general"}, {"PATCH", "/api/users/" + itoa(glassID)}, {"GET", "/api/account/hidden"}, {"POST", "/api/account/password"}}
	for _, c := range []*harness{bob, h.as("bob", pw)} {
		if f := facts(c); !f.Required || !f.Setup {
			t.Fatalf("account without a factor: %+v", f)
		}
		for _, r := range closed {
			if status, code := c.call(r[0], r[1], map[string]any{"second_factor_required": false, "factor_exempt": true}, nil); status != http.StatusForbidden || code != "SECOND_FACTOR_REQUIRED" {
				t.Fatalf("%s %s without a factor: %d %s", r[0], r[1], status, code)
			}
		}
	}
	if status, _ := bob.call("GET", "/api/account/security", nil, nil); status != http.StatusOK {
		t.Fatalf("the set-up is not open: %d", status)
	}

	// The exempt account and the central one are not held up.
	for name, c := range map[string]*harness{"exempt": glass, "central": central} {
		if status, _ := c.call("GET", "/api/sites", nil, nil); status != http.StatusOK || facts(c).Setup {
			t.Fatalf("%s account: %d %+v", name, status, facts(c))
		}
	}

	// With the factor set up the account works, and it cannot take its last factor away.
	secret := setUp(bob, pw)
	if status, _ := bob.call("GET", "/api/sites", nil, nil); status != http.StatusOK || facts(bob).Setup {
		t.Fatalf("after the set-up: %d %+v", status, facts(bob))
	}
	off := map[string]any{"password": pw, "code": totpNow(t, secret, 0)}
	if status, code := bob.call("POST", "/api/account/totp/disable", off, nil); status != http.StatusConflict || code != "LAST_FACTOR" {
		t.Fatalf("removing the last factor: %d %s", status, code)
	}

	// Without the exemption the emergency account has to set up a factor too.
	h.must("PATCH", "/api/users/"+itoa(glassID), map[string]any{"factor_exempt": false}, nil)
	if status, code := glass.call("GET", "/api/sites", nil, nil); status != http.StatusForbidden || code != "SECOND_FACTOR_REQUIRED" {
		t.Fatalf("exemption removed: %d %s", status, code)
	}
	// The exemption is for local accounts, and only a system administrator sets it.
	var users []store.User
	h.must("GET", "/api/users", nil, &users)
	for _, u := range users {
		if u.Kind != "local" {
			if status, _ := h.call("PATCH", "/api/users/"+itoa(u.ID), map[string]any{"factor_exempt": true}, nil); status != http.StatusBadRequest {
				t.Fatalf("exemption for a central account: %d", status)
			}
		}
	}

	// Switched off again, the factor is the account's own choice.
	h.must("PUT", "/api/settings/general", map[string]any{"second_factor_required": false}, nil)
	if status, _ := glass.call("GET", "/api/sites", nil, nil); status != http.StatusOK {
		t.Fatalf("requirement off: %d", status)
	}
	bob.must("POST", "/api/account/totp/disable", map[string]any{"password": pw, "code": totpNow(t, secret, 30*time.Second)}, nil)

	var audit struct{ Entries []store.AuditEntry }
	h.must("GET", "/api/audit?q=factor", nil, &audit)
	seen := map[string]int{}
	for _, e := range audit.Entries {
		seen[e.Action]++
	}
	if seen["settings.second_factor"] != 2 || seen["user.factor_exempt"] != 2 {
		t.Fatalf("audit: %v", seen)
	}
}
