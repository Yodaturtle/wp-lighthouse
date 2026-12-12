package api_test

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/auth/oidctest"
	"lighthouse/internal/store"
)

// centralSignIn runs a sign-in through the identity provider in a browser of its own and
// returns that browser and where it ended up. tokenFor builds the claims of the ID token;
// the nonce of the request is added.
func (h *harness) centralSignIn(codes map[string]map[string]any, claims map[string]any, query string) (*harness, string) {
	h.t.Helper()
	jar, _ := cookiejar.New(nil)
	browser := &harness{t: h.t, app: h.app, srv: h.srv, client: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return browser, browser.finishSignIn(codes, claims, query)
}

// finishSignIn starts a sign-in in the browser of the harness and comes back with a code.
func (h *harness) finishSignIn(codes map[string]map[string]any, claims map[string]any, query string) string {
	h.t.Helper()
	noFollow := &http.Client{Jar: h.client.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(h.srv.URL + "/auth/oidc/login" + query)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	target, _ := url.Parse(resp.Header.Get("Location"))
	q := target.Query()
	if resp.StatusCode != 302 || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" {
		return resp.Header.Get("Location")
	}
	token := map[string]any{"aud": q.Get("client_id"), "nonce": q.Get("nonce"), "iat": time.Now().Unix(), "exp": time.Now().Add(5 * time.Minute).Unix(), "auth_time": time.Now().Unix()}
	for k, v := range claims {
		token[k] = v
	}
	code := "code-" + q.Get("state")
	codes[code] = token
	resp, err = noFollow.Get(h.srv.URL + "/auth/oidc/callback?state=" + url.QueryEscape(q.Get("state")) + "&code=" + url.QueryEscape(code))
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Header.Get("Location")
}

func (h *harness) sessionInfo() (status int, username string, sysadmin bool) {
	var out struct {
		User   struct{ Username string } `json:"user"`
		Grants struct{ Sysadmin bool }   `json:"grants"`
	}
	status, _ = h.call("GET", "/api/session", nil, &out)
	return status, out.User.Username, out.Grants.Sysadmin
}

func (h *harness) accounts() map[string]map[string]any {
	h.t.Helper()
	var list []map[string]any
	h.must("GET", "/api/users", nil, &list)
	out := map[string]map[string]any{}
	for _, u := range list {
		out[u["username"].(string)] = u
	}
	return out
}

// The rules for accounts of the identity provider with the generic profile: no access without
// a mapping, accounts are created only when that is switched on, a local account is taken
// over by its address only when the provider vouches for it, and the rights are computed
// anew at every sign-in.
func TestCentralSignInFollowsTheAccountRules(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	p.Secret = "s"
	h.must("PUT", "/api/settings/oidc", map[string]any{"profile": "generic", "issuer": p.URL, "client_id": "lighthouse", "client_secret": "s", "auto_create": false}, nil)
	var res signInAnswer
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if !res.OIDC.Enabled {
		t.Fatalf("switching on: %+v %+v", res, res.Check)
	}
	h.must("POST", "/api/mappings", map[string]any{"claim_value": "admins", "right": "sysadmin"}, nil)
	h.must("POST", "/api/mappings", map[string]any{"claim_value": "readers", "right": "read"}, nil)

	// Nobody gets in without a mapping, and no account is left behind.
	_, where := h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna", "groups": []string{"other"}}, "")
	if !strings.Contains(where, "error=no_access") {
		t.Fatalf("sign-in without a mapping: %s", where)
	}
	// With a mapping but without creating accounts there is still no access.
	_, where = h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna", "groups": []string{"admins"}}, "")
	if !strings.Contains(where, "error=no_access") || len(h.accounts()) != 1 {
		t.Fatalf("sign-in while accounts are not created: %s %v", where, h.accounts())
	}

	// Creating accounts: the first sign-in with a mapping creates and links the account.
	h.must("PUT", "/api/settings/oidc", map[string]any{"auto_create": true}, nil)
	anna, where := h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna", "name": "Anna A.", "email": "anna@example.org", "groups": []string{"admins"}}, "")
	if status, name, admin := anna.sessionInfo(); where != "/#/" || status != 200 || name != "anna" || !admin {
		t.Fatalf("first sign-in: %s %d %s %v", where, status, name, admin)
	}
	// A name that is taken gets a number; the address stays.
	_, where = h.centralSignIn(p.Codes, map[string]any{"sub": "s-2", "preferred_username": "admin", "email": "second@example.org", "email_verified": true, "groups": []string{"readers"}}, "")
	acc := h.accounts()
	if where != "/#/" || acc["admin2"] == nil || acc["admin2"]["email"] != "second@example.org" || acc["admin2"]["kind"] != "oidc" || acc["admin"]["kind"] != "local" {
		t.Fatalf("name collision: %s %v", where, acc)
	}

	// Rights are computed anew: the same account with other groups gets other rights, and
	// name and address follow the provider.
	anna, where = h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna.neu", "name": "Anna B.", "email": "anna.b@example.org", "email_verified": true, "groups": []string{"readers"}}, "")
	if status, name, admin := anna.sessionInfo(); where != "/#/" || status != 200 || name != "anna.neu" || admin {
		t.Fatalf("second sign-in: %s %d %s %v", where, status, name, admin)
	}
	if acc = h.accounts(); acc["anna"] != nil || acc["anna.neu"]["email"] != "anna.b@example.org" || acc["anna.neu"]["link"] != "linked" {
		t.Fatalf("account after the second sign-in: %v", acc)
	}

	// An address the provider does not vouch for is not taken over: on a site the person would
	// become the WordPress account with that address. The settings can decide otherwise.
	foreign := map[string]any{"sub": "s-1", "preferred_username": "anna.neu", "name": "Anna B.", "email": "owner@example.org", "groups": []string{"readers"}}
	h.centralSignIn(p.Codes, foreign, "")
	if acc = h.accounts(); acc["anna.neu"]["email"] != "" {
		t.Fatalf("unverified address taken over: %v", acc["anna.neu"])
	}
	h.must("PUT", "/api/settings/oidc", map[string]any{"auto_create": true, "trust_email": true}, nil)
	h.centralSignIn(p.Codes, foreign, "")
	if acc = h.accounts(); acc["anna.neu"]["email"] != "owner@example.org" {
		t.Fatalf("address not taken over although the settings trust it: %v", acc["anna.neu"])
	}
	h.must("PUT", "/api/settings/oidc", map[string]any{"auto_create": true}, nil)
	h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna.neu", "name": "Anna B.", "email": "anna.b@example.org", "email_verified": true, "groups": []string{"readers"}}, "")
	// Without a mapping the account loses its access at once, is marked and its sessions end.
	_, where = h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna.neu", "groups": []string{"other"}}, "")
	if status, _, _ := anna.sessionInfo(); !strings.Contains(where, "error=no_access") || status != 401 {
		t.Fatalf("sign-in after losing the mapping: %s %d", where, status)
	}
	if acc = h.accounts(); acc["anna.neu"]["link"] != "no_access" || acc["anna.neu"]["orphan_reason"] != "no_mapping" {
		t.Fatalf("account without access is not marked: %v", acc["anna.neu"])
	}
	var orphans struct {
		Orphans []struct {
			ID       int64
			Username string
			Reason   string
		}
	}
	h.must("GET", "/api/settings/oidc/orphans", nil, &orphans)
	if len(orphans.Orphans) != 1 || orphans.Orphans[0].Username != "anna.neu" || orphans.Orphans[0].Reason != "no_mapping" {
		t.Fatalf("list of accounts without access: %+v", orphans)
	}
	// It comes back with a mapping; the mark goes.
	if _, where = h.centralSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna.neu", "groups": []string{"readers"}}, ""); where != "/#/" || h.accounts()["anna.neu"]["link"] != "linked" {
		t.Fatalf("account that has a mapping again: %s", where)
	}

	// Linking by address: only with the switch, only a verified address, never the account
	// with full rights, and the local password is gone afterwards.
	h.must("POST", "/api/users", map[string]any{"username": "carl", "display_name": "Carl", "password": "carls-long-password-1", "restricted": true}, nil)
	carlID := int64(h.accounts()["carl"]["id"].(float64))
	h.must("PATCH", "/api/users/"+itoa(carlID), map[string]any{"email": "Carl@Example.org"}, nil)
	h.must("PUT", "/api/users/"+itoa(carlID)+"/rights", map[string]any{"all": 1}, nil)
	h.must("PATCH", "/api/users/"+itoa(int64(h.accounts()["admin"]["id"].(float64))), map[string]any{"email": "boss@example.org"}, nil)
	carlToken := map[string]any{"sub": "s-3", "preferred_username": "carl.c", "email": "carl@example.org", "email_verified": true, "groups": []string{"readers"}}
	if _, where = h.centralSignIn(p.Codes, carlToken, ""); where != "/#/" || h.accounts()["carl.c"] == nil || h.accounts()["carl"]["kind"] != "local" {
		t.Fatalf("without the switch a new account is created next to the local one: %s %v", where, h.accounts())
	}
	h.must("DELETE", "/api/users/"+itoa(int64(h.accounts()["carl.c"]["id"].(float64))), nil, nil)
	h.must("PUT", "/api/settings/oidc", map[string]any{"link_by_email": true}, nil)
	unverified := map[string]any{"sub": "s-3", "preferred_username": "carl.c", "email": "carl@example.org", "groups": []string{"readers"}}
	if _, where = h.centralSignIn(p.Codes, unverified, ""); where != "/#/" || h.accounts()["carl"]["kind"] != "local" {
		t.Fatalf("an address the provider does not vouch for links nothing: %s", where)
	}
	h.must("DELETE", "/api/users/"+itoa(int64(h.accounts()["carl.c"]["id"].(float64))), nil, nil)
	if _, where = h.centralSignIn(p.Codes, carlToken, ""); where != "/#/" {
		t.Fatalf("sign-in that links by address: %s", where)
	}
	acc = h.accounts()
	if acc["carl"] != nil || acc["carl.c"] == nil || int64(acc["carl.c"]["id"].(float64)) != carlID || acc["carl.c"]["kind"] != "oidc" {
		t.Fatalf("the local account was not taken over: %v", acc)
	}
	if status, _ := h.signedOut().call("POST", "/api/login", map[string]string{"username": "carl", "password": "carls-long-password-1"}, nil); status != 401 {
		t.Fatalf("the local password still signs in after linking: %d", status)
	}
	if status, _ := h.signedOut().call("POST", "/api/login", map[string]string{"username": "carl.c", "password": "carls-long-password-1"}, nil); status != 401 {
		t.Fatalf("the local password still signs in under the new name: %d", status)
	}
	// The account with full rights is the way in without the provider and is never linked.
	boss := map[string]any{"sub": "s-9", "preferred_username": "boss", "email": "boss@example.org", "email_verified": true, "groups": []string{"admins"}}
	if _, where = h.centralSignIn(p.Codes, boss, ""); where != "/#/" || h.accounts()["admin"]["kind"] != "local" || h.accounts()["boss"] == nil {
		t.Fatalf("the emergency account was linked: %s %v", where, h.accounts())
	}
	if status, _, _ := h.sessionInfo(); status != 200 {
		t.Fatalf("the emergency account lost its session: %d", status)
	}

	// A link never moves to another subject: the same address under a new subject is a new account.
	other := map[string]any{"sub": "s-4", "preferred_username": "carl.c", "email": "carl@example.org", "email_verified": true, "groups": []string{"readers"}}
	if _, where = h.centralSignIn(p.Codes, other, ""); where != "/#/" || h.accounts()["carl.c2"] == nil {
		t.Fatalf("second subject with the same name: %s %v", where, h.accounts())
	}

	// A locked account stays out.
	h.must("PATCH", "/api/users/"+itoa(carlID), map[string]any{"disabled": true}, nil)
	if _, where = h.centralSignIn(p.Codes, carlToken, ""); !strings.Contains(where, "error=disabled") {
		t.Fatalf("locked account: %s", where)
	}

	// Deleting accounts without access: only those that are marked go.
	h.centralSignIn(p.Codes, map[string]any{"sub": "s-2", "preferred_username": "admin", "groups": []string{"other"}}, "")
	h.must("GET", "/api/settings/oidc/orphans", nil, &orphans)
	var deleted struct{ Deleted int }
	h.must("POST", "/api/settings/oidc/orphans/delete", map[string]any{"ids": []int64{orphans.Orphans[0].ID, carlID}}, &deleted)
	if acc = h.accounts(); deleted.Deleted != 1 || acc["admin2"] != nil || acc["carl.c"] == nil {
		t.Fatalf("deleting accounts without access: %d %v", deleted.Deleted, acc)
	}
}

// The test sign-in shows what a sign-in would lead to and signs nobody in. Where the provider
// cannot confirm the client, it is the condition for switching on.
func TestSignInTestAndActivation(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	h.must("PUT", "/api/settings/oidc", map[string]any{"profile": "generic", "issuer": p.URL, "client_id": "lighthouse", "client_secret": "s"}, nil)
	var res signInAnswer
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if res.OIDC.Enabled || res.Error != "signin_settings.activation_needs_test" || res.Check.step("signin_check.client") != "skipped" {
		t.Fatalf("a client the provider cannot confirm must be tested first: %+v %+v", res, res.Check)
	}
	h.must("POST", "/api/mappings", map[string]any{"claim_value": "admins", "right": "sysadmin"}, nil)
	if status, _ := h.call("GET", "/api/settings/oidc/test", nil, nil); status != 404 {
		t.Fatalf("test result before any test: %d", status)
	}
	// Somebody who is not signed in as administrator cannot start a test.
	if _, where := h.centralSignIn(p.Codes, map[string]any{"sub": "x"}, "?purpose=test"); !strings.Contains(where, "error=session") {
		t.Fatalf("test without a session: %s", where)
	}
	where := h.finishSignIn(p.Codes, map[string]any{"sub": "s-1", "preferred_username": "anna", "name": "Anna", "email": "anna@example.org", "groups": []string{"admins", "x"}}, "?purpose=test")
	var out struct {
		Test struct {
			OK     bool
			Name   string
			Raw    map[string]any
			Result struct {
				Action  string
				Account string
				Claims  []auth.Claim
				Matched []store.RoleMapping
				Grants  auth.Grants
			}
		}
	}
	h.must("GET", "/api/settings/oidc/test", nil, &out)
	tr := out.Test
	if where != "/#/signin-test" || !tr.OK || tr.Name != "Anna" || tr.Raw["preferred_username"] != "anna" || tr.Result.Action != "create" || tr.Result.Account != "anna" ||
		len(tr.Result.Claims) != 2 || len(tr.Result.Matched) != 1 || !tr.Result.Grants.Sysadmin {
		t.Fatalf("test result: %s %+v", where, tr)
	}
	if _, isToken := tr.Raw["id_token"]; isToken || strings.Contains(strings.ToLower(strings.Join(keysOf(tr.Raw), ",")), "token") {
		t.Fatalf("the test result carries a token: %v", keysOf(tr.Raw))
	}
	// Nobody was signed in and no account was created; the administrator is still the same.
	if status, name, _ := h.sessionInfo(); status != 200 || name != "admin" || len(h.accounts()) != 1 {
		t.Fatalf("the test changed something: %d %s %v", status, name, h.accounts())
	}
	// Another session does not see the result.
	if status, _ := h.asOIDCUser("other-admin", auth.AdminGrants()).call("GET", "/api/settings/oidc/test", nil, nil); status != 404 {
		t.Fatalf("test result in another session: %d", status)
	}
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if !res.OIDC.Enabled {
		t.Fatalf("switching on after the test: %+v", res)
	}
	// The test belongs to the connection it ran with.
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": false}, nil)
	h.must("PUT", "/api/settings/oidc", map[string]any{"client_id": "another-client", "client_secret": "s"}, nil)
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if res.OIDC.Enabled || res.Error != "signin_settings.activation_needs_test" {
		t.Fatalf("a test of another client counted: %+v", res)
	}
}

func keysOf(m map[string]any) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Local sign-in stays reachable next to the provider, and the pages the provider is told
// about exist.
func TestLocalSignInAndProviderPages(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	p.Secret = "s"
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": p.URL, "client_id": "lighthouse", "client_secret": "s", "auto_redirect": true}, nil)
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, nil)
	h.app.Store.SetSetting("local_login", "0") // a switch of earlier versions
	if status, code := h.signedOut().call("POST", "/api/login", map[string]string{"username": "admin", "password": "a-long-test-password"}, nil); status != 200 {
		t.Fatalf("local sign-in next to the provider: %d %s", status, code)
	}
	var settings struct {
		OIDC struct {
			URLs map[string]string `json:"urls"`
		} `json:"oidc"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	u := settings.OIDC.URLs
	if u["redirect"] != h.srv.URL+"/auth/oidc/callback" || u["post_logout"] != h.srv.URL+"/logged-out" || u["local_login"] != h.srv.URL+"/login?local=1" ||
		u["backchannel"] != h.srv.URL+"/auth/oidc/backchannel-logout" || u["frontchannel"] != h.srv.URL+"/auth/oidc/frontchannel-logout" {
		t.Fatalf("addresses for the provider: %v", u)
	}
	for _, path := range []string{"/login?local=1", "/logged-out", "/?local=1"} {
		resp, err := http.Get(h.srv.URL + path)
		if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("%s is not served: %v %v", path, resp, err)
		}
		resp.Body.Close()
	}

	// Front-channel logout: found by the session id of the provider, without a cookie, only
	// for the configured issuer, and harmless when repeated.
	anna, _ := h.app.Store.UpsertOIDCUser("anna", "anna", "", "")
	t1 := h.injectSession(anna.ID, auth.Grants{}, time.Now().Unix(), map[string]string{"sid": "sess-1"})
	t2 := h.injectSession(anna.ID, auth.Grants{}, time.Now().Unix(), map[string]string{"sid": "sess-2"})
	front := func(query string) *http.Response {
		resp, err := http.Get(h.srv.URL + "/auth/oidc/frontchannel-logout" + query)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if resp := front("?sid=sess-1&iss=" + url.QueryEscape("https://evil.example")); resp.StatusCode != 200 || !h.sessionWorks(t1) {
		t.Fatalf("logout for another issuer: %d", resp.StatusCode)
	}
	if front("?iss=" + url.QueryEscape(p.URL)); !h.sessionWorks(t1) || !h.sessionWorks(t2) {
		t.Fatal("logout without a session id ended sessions")
	}
	resp := front("?sid=sess-1&iss=" + url.QueryEscape(p.URL))
	if resp.StatusCode != 200 || h.sessionWorks(t1) || !h.sessionWorks(t2) {
		t.Fatalf("front-channel logout: %d", resp.StatusCode)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors "+p.URL) || resp.Header.Get("X-Frame-Options") != "" {
		t.Fatalf("the provider cannot frame the logout: %q %q", csp, resp.Header.Get("X-Frame-Options"))
	}
	if resp := front("?sid=sess-1&iss=" + url.QueryEscape(p.URL)); resp.StatusCode != 200 {
		t.Fatalf("repeated logout: %d", resp.StatusCode)
	}
	// Every other page still refuses to be framed.
	page, _ := http.Get(h.srv.URL + "/")
	page.Body.Close()
	if page.Header.Get("X-Frame-Options") != "DENY" || !strings.Contains(page.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("the application can be framed")
	}

	// A logout token counts once.
	now := time.Now()
	logout := p.Sign(map[string]any{"iss": p.URL, "aud": "lighthouse", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "jti": "j-1", "sub": "anna",
		"events": map[string]any{auth.BackchannelLogoutEvent: map[string]any{}}})
	send := func() int {
		resp, err := http.PostForm(h.srv.URL+"/auth/oidc/backchannel-logout", url.Values{"logout_token": {logout}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if first, second := send(), send(); first != 200 || second != 400 || h.sessionWorks(t2) {
		t.Fatalf("logout token used twice: %d %d", first, second)
	}
}
