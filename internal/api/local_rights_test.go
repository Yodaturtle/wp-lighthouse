package api_test

import (
	"net/http"
	"net/http/cookiejar"
	"testing"
)

// as signs a local account in and returns a client for it.
func (h *harness) as(username, password string) *harness {
	h.t.Helper()
	jar, _ := cookiejar.New(nil)
	other := &harness{t: h.t, app: h.app, srv: h.srv, client: &http.Client{Jar: jar}}
	other.must("POST", "/api/login", map[string]string{"username": username, "password": password}, nil)
	return other
}

// A local account is a system administrator or has rights of its own, set by an administrator.
func TestLocalAccountsWithRestrictedRights(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var group struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/groups", map[string]any{"name": "Kunden"}, &group)
	own := newFakeSite(t)
	ownID := h.addSite(own, "Eigene", 1, "stable")
	client := newFakeSite(t)
	clientID := h.addSite(client, "Kunde", group.ID, "stable")

	var made struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/users", map[string]any{"username": "zweitkonto", "password": "noch-ein-langes-passwort", "restricted": true}, &made)
	uid := itoa(made.ID)

	// Without rights the account sees nothing.
	u := h.as("zweitkonto", "noch-ein-langes-passwort")
	var sess struct {
		HasAccess bool `json:"has_access"`
		Grants    struct {
			Sysadmin bool `json:"sysadmin"`
		} `json:"grants"`
	}
	u.must("GET", "/api/session", nil, &sess)
	if sess.HasAccess || sess.Grants.Sysadmin {
		t.Fatalf("a new restricted account: %+v", sess)
	}
	var sites []struct {
		ID string `json:"id"`
	}
	u.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 0 {
		t.Fatalf("sites visible without rights: %v", sites)
	}

	// Rights: maintain the customer group, with backend sign-in there; nothing else.
	gid := itoa(group.ID)
	for name, bad := range map[string]map[string]any{
		"level":   {"groups": map[string]int{gid: 7}},
		"group":   {"groups": map[string]int{"9999": 2}},
		"all":     {"all": -1},
		"logingr": {"login": map[string]bool{"9999": true}},
	} {
		if status, _ := h.call("PUT", "/api/users/"+uid+"/rights", bad, nil); status != 400 {
			t.Fatalf("rights with a bad %s accepted: %d", name, status)
		}
	}
	h.must("PUT", "/api/users/"+uid+"/rights", map[string]any{"groups": map[string]int{gid: 2}, "login": map[string]bool{gid: true, "1": true}}, nil)
	// The change ends the sessions of the account; the next sign-in carries the rights.
	if status, _ := u.call("GET", "/api/sites", nil, nil); status != 401 {
		t.Fatalf("old session after the rights changed: %d", status)
	}
	u = h.as("zweitkonto", "noch-ein-langes-passwort")
	u.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 1 || sites[0].ID != clientID {
		t.Fatalf("sites of the restricted account: %v (own site %s)", sites, ownID)
	}
	if status, _ := u.call("GET", "/api/sites/"+ownID, nil, nil); status == 200 {
		t.Fatal("a site outside the rights is readable")
	}
	if status, _ := u.call("POST", "/api/sites/"+clientID+"/refresh", map[string]any{}, nil); status != 200 {
		t.Fatalf("refresh within the rights: %d", status)
	}
	if status, _ := u.call("POST", "/api/sites/"+clientID+"/login", map[string]any{}, nil); status != 200 {
		t.Fatalf("backend sign-in within the rights: %d", status)
	}
	// Not an administrator: no settings, no users, no removing of sites, no repository.
	for _, call := range [][2]string{{"GET", "/api/users"}, {"GET", "/api/settings"}, {"DELETE", "/api/sites/" + clientID}, {"POST", "/api/users"}} {
		if status, _ := u.call(call[0], call[1], map[string]any{}, nil); status != 403 {
			t.Fatalf("%s %s as a restricted account: %d", call[0], call[1], status)
		}
	}
	if status, _ := u.call("PUT", "/api/users/"+uid+"/rights", map[string]any{"sysadmin": true}, nil); status != 403 {
		t.Fatalf("a restricted account made itself administrator: %d", status)
	}

	// The list of accounts shows what the account may do.
	var users []struct {
		ID       int64 `json:"id"`
		Sysadmin bool  `json:"sysadmin"`
		Rights   *struct {
			Groups map[string]int  `json:"groups"`
			Login  map[string]bool `json:"login"`
		} `json:"rights"`
	}
	h.must("GET", "/api/users", nil, &users)
	for _, x := range users {
		if x.ID == made.ID && (x.Sysadmin || x.Rights == nil || x.Rights.Groups[gid] != 2 || !x.Rights.Login[gid] || x.Rights.Login["1"]) {
			t.Fatalf("rights in the list: %+v %+v", x, x.Rights)
		}
		if x.ID != made.ID && (!x.Sysadmin || x.Rights != nil) {
			t.Fatalf("the administrator in the list: %+v", x)
		}
	}

	// One local account with full rights stays: the only one cannot be restricted, blocked or deleted.
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	h.must("GET", "/api/session", nil, &me)
	if status, _ := h.call("PUT", "/api/users/"+itoa(me.User.ID)+"/rights", map[string]any{"all": 1}, nil); status != 400 {
		t.Fatalf("own rights restricted: %d", status)
	}
	h.must("PUT", "/api/users/"+uid+"/rights", map[string]any{"sysadmin": true}, nil)
	second := h.as("zweitkonto", "noch-ein-langes-passwort")
	if status, _ := second.call("GET", "/api/users", nil, nil); status != 200 {
		t.Fatalf("after becoming administrator: %d", status)
	}
	h.must("PUT", "/api/users/"+uid+"/rights", map[string]any{"all": 1}, nil)
	if status, code := second.call("GET", "/api/users", nil, nil); status != 401 {
		t.Fatalf("session after losing the full rights: %d %s", status, code)
	}
	// Now "admin" is the only administrator again.
	third := h.as("zweitkonto", "noch-ein-langes-passwort")
	if status, _ := third.call("PATCH", "/api/users/"+itoa(me.User.ID), map[string]any{"disabled": true}, nil); status != 403 {
		t.Fatalf("a restricted account blocked the administrator: %d", status)
	}
	if n := len(h.auditActions("user.rights")); n != 3 {
		t.Fatalf("changes of rights in the log: %d", n)
	}
}
