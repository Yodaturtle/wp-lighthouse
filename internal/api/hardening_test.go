package api_test

import (
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/auth/oidctest"
)

// A sign-in at the provider belongs to the browser that started it: the answer of the
// provider is refused in a browser that does not hold the cookie of that sign-in.
func TestCentralSignInIsBoundToTheBrowser(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	p.Secret = "s"
	h.must("PUT", "/api/settings/oidc", map[string]any{"profile": "generic", "issuer": p.URL, "client_id": "lighthouse", "client_secret": "s", "auto_create": true}, nil)
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, nil)
	h.must("POST", "/api/mappings", map[string]any{"claim_value": "readers", "right": "read"}, nil)

	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	jar, _ := cookiejar.New(nil)
	starter := &http.Client{Jar: jar, CheckRedirect: noRedirect}
	resp, err := starter.Get(h.srv.URL + "/auth/oidc/login")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	target, _ := url.Parse(resp.Header.Get("Location"))
	q := target.Query()
	if q.Get("state") == "" {
		t.Fatalf("no sign-in started: %s", resp.Header.Get("Location"))
	}
	bound := false
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(c.Name, "lh_oidc_") && c.Value == q.Get("state") && c.HttpOnly && c.SameSite == http.SameSiteLaxMode {
			bound = true
		}
	}
	if !bound {
		t.Fatalf("the sign-in sets no cookie for its browser: %v", resp.Cookies())
	}
	code := "code-" + q.Get("state")
	p.Codes[code] = map[string]any{"aud": q.Get("client_id"), "nonce": q.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(),
		"auth_time": time.Now().Unix(), "sub": "s-7", "preferred_username": "gast", "groups": []string{"readers"}}
	answer := h.srv.URL + "/auth/oidc/callback?state=" + url.QueryEscape(q.Get("state")) + "&code=" + url.QueryEscape(code)

	// Another browser that is handed the answer does not get in, and the answer is used up.
	otherJar, _ := cookiejar.New(nil)
	other := &http.Client{Jar: otherJar, CheckRedirect: noRedirect}
	resp, err = other.Get(answer)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if where := resp.Header.Get("Location"); !strings.Contains(where, "error=state") {
		t.Fatalf("answer accepted in another browser: %s", where)
	}
	if len(h.accounts()) != 1 {
		t.Fatalf("an account was created through another browser: %v", h.accounts())
	}
	resp, err = starter.Get(answer)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if where := resp.Header.Get("Location"); !strings.Contains(where, "error=state") {
		t.Fatalf("answer accepted a second time: %s", where)
	}
}

// Taking a mapping away ends the sessions of the central accounts, whose rights were worked
// out at sign-in; the session of the administrator who does it stays.
func TestRemovingAMappingEndsCentralSessions(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.must("POST", "/api/mappings", map[string]any{"claim_value": "readers", "right": "read"}, nil)
	var list struct {
		Mappings []struct {
			ID int64 `json:"id"`
		} `json:"mappings"`
	}
	h.must("GET", "/api/mappings", nil, &list)
	if len(list.Mappings) != 1 {
		t.Fatalf("mappings: %+v", list)
	}
	reader := h.asOIDCUser("leser", auth.Grants{All: auth.LevelRead})
	if status, _, _ := reader.sessionInfo(); status != 200 {
		t.Fatalf("central account not signed in: %d", status)
	}
	h.must("DELETE", "/api/mappings/"+itoa(list.Mappings[0].ID), nil, nil)
	if status, _, _ := reader.sessionInfo(); status != 401 {
		t.Fatalf("session of the central account survives the removed mapping: %d", status)
	}
	if status, _, _ := h.sessionInfo(); status != 200 {
		t.Fatalf("the administrator lost the own session: %d", status)
	}
}

// The number of a site group is never given out again: rights name groups by number, and a
// new group must not inherit the rights that pointed at a deleted one.
func TestGroupNumbersAreNotReused(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	create := func(name string) int64 {
		var out struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/groups", map[string]any{"name": name}, &out)
		return out.ID
	}
	first := create("Alt")
	h.must("DELETE", "/api/groups/"+itoa(first), nil, nil)
	second := create("Neu")
	if second <= first {
		t.Fatalf("group number given out again: %d after %d", second, first)
	}
	h.must("DELETE", "/api/groups/"+itoa(second), nil, nil)
	if third := create("Noch eine"); third <= second {
		t.Fatalf("group number given out again: %d after %d", third, second)
	}
}

// Changing the ways an account signs in needs a fresh sign-in even where the confirmation of
// sensitive actions is switched off.
func TestSignInFactorsAlwaysNeedAFreshSignIn(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var general struct {
		AppName string `json:"app_name"`
		BaseURL string `json:"base_url"`
	}
	h.must("GET", "/api/settings", nil, &general)
	h.must("PUT", "/api/settings/general", map[string]any{"app_name": general.AppName, "base_url": general.BaseURL, "stepup_required": false}, nil)
	admin, err := h.app.Store.LocalUserByName("admin")
	if err != nil {
		t.Fatal(err)
	}
	old := h.injectSession(admin.ID, auth.AdminGrants(), time.Now().Add(-2*app.StepUpWindow).Unix(), nil)
	h.useSession(old)
	if status, code := h.call("POST", "/api/account/passkeys/start", map[string]any{}, nil); status != 403 || code != "STEPUP_REQUIRED" {
		t.Fatalf("passkey without a fresh sign-in: %d %s", status, code)
	}
	if status, code := h.call("POST", "/api/users/"+itoa(admin.ID)+"/password", map[string]any{"password": "ein-ganz-neues-passwort"}, nil); status != 403 || code != "STEPUP_REQUIRED" {
		t.Fatalf("password of an account without a fresh sign-in: %d %s", status, code)
	}
	// Other sensitive actions follow the setting.
	if status, code := h.call("POST", "/api/mappings", map[string]any{"claim_value": "x", "right": "read"}, nil); status != 200 {
		t.Fatalf("setting ignored: %d %s", status, code)
	}
}

func TestCommandLevel(t *testing.T) {
	for command, want := range map[string]int{"plugin.update": auth.LevelUpdate, "translations.update": auth.LevelUpdate, "core.update": auth.LevelManage,
		"plugin.install": auth.LevelManage, "plugin.delete": auth.LevelManage, "": auth.LevelManage} {
		if got := app.CommandLevel(command, ""); got != want {
			t.Errorf("%q: level %d, want %d", command, got, want)
		}
	}
	if got := app.CommandLevel("remote.job", `{"action":"update.all"}`); got != auth.LevelUpdate {
		t.Errorf("forwarded update: level %d", got)
	}
	if got := app.CommandLevel("remote.job", `{"action":"plugin.delete"}`); got != auth.LevelManage {
		t.Errorf("forwarded removal: level %d", got)
	}
}

// Sites often share the outgoing address of their hoster. Requests from that address that are
// not from a site use up the limit for refused requests only; a site that proves who it is
// still gets through.
func TestRefusedRequestsDoNotShutOutSitesOfTheSameAddress(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	h.addSite(f, "Gemeinsame Adresse", 1, "stable")
	limited := false
	for i := 0; i < 200 && !limited; i++ {
		limited = f.heartbeat(fmt.Sprintf("bad-%d", i), true) == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("refused requests are not limited at all")
	}
	if status := f.heartbeat("good-1", false); status != http.StatusOK {
		t.Fatalf("a signed message of a site is shut out by refused ones from its address: %d", status)
	}
}
