package api_test

import (
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth/oidctest"
)

const (
	tenantID = "11111111-2222-4333-8444-555555555555"
	groupOps = "aaaaaaaa-0000-4000-8000-000000000001"
	groupRO  = "aaaaaaaa-0000-4000-8000-000000000002"
	roleID   = "bbbbbbbb-0000-4000-8000-000000000001"
	userAnna = "cccccccc-0000-4000-8000-00000000000a"
	userBen  = "cccccccc-0000-4000-8000-00000000000b"
	userCara = "cccccccc-0000-4000-8000-00000000000c"
)

type mappingRow struct {
	ID         int64  `json:"id"`
	ClaimValue string `json:"claim_value"`
	KCType     string `json:"kc_type"`
	KCID       string `json:"kc_id"`
	KCMissing  bool   `json:"kc_missing"`
	Source     string `json:"source"`
	Right      string `json:"right"`
}

func (h *harness) mappingRows() []mappingRow {
	h.t.Helper()
	var out struct {
		Mappings []mappingRow `json:"mappings"`
	}
	h.must("GET", "/api/mappings", nil, &out)
	return out.Mappings
}

type syncAnswer struct {
	Sync struct {
		Groups, Roles, Orphaned, Returned, Deleted, Ended int
		Missing                                           []string
	} `json:"sync"`
}

// The Entra profile against a simulated tenant: the lasting key of an account is tenant and
// object id, groups are matched by id, the directory is read through Microsoft Graph for the
// catalog, for accounts created ahead, for accounts that are gone and for the rights of
// whoever is signed in.
func TestEntraProfile(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	tenant := oidctest.NewTenant(tenantID)
	defer tenant.Close()
	h.app.Entra.Authority, h.app.Entra.Graph = tenant.Authority(), tenant.Graph()
	tenant.Groups = map[string]string{groupOps: "Operations", groupRO: "Readers"}
	tenant.AppRoles = map[string]string{roleID: "Lighthouse.Repository"}
	tenant.Users = []oidctest.GraphUser{
		{ID: userAnna, Name: "Anna A.", Mail: "anna@example.org", UPN: "anna@example.org", Groups: []string{groupOps}},
		{ID: userBen, Name: "Ben B.", UPN: "ben@example.org", Groups: []string{groupOps}},
		{ID: userCara, Name: "Cara C.", Mail: "cara@example.org", UPN: "cara@example.org", Groups: []string{groupRO}},
	}
	tenant.Assigned = map[string][]string{roleID: {groupRO}}

	save := func(values map[string]any) {
		t.Helper()
		h.must("PUT", "/api/settings/oidc", values, nil)
	}
	if status, _ := h.call("PUT", "/api/settings/oidc", map[string]any{"profile": "entra", "tenant": "contoso.example"}, nil); status != 400 {
		t.Fatalf("a tenant name instead of the directory id: %d", status)
	}
	save(map[string]any{"profile": "entra", "tenant": tenantID, "client_id": "app-1", "client_secret": "wrong", "directory": true})
	var res signInAnswer
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if res.OIDC.Enabled || res.OIDC.Issuer != tenant.Issuer() || res.Check.step("signin_check.client") != "failed:signin_check.err_client_rejected" {
		t.Fatalf("wrong secret: %+v %+v", res, res.Check)
	}
	save(map[string]any{"client_secret": tenant.Secret})
	res = signInAnswer{}
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, &res)
	if !res.OIDC.Enabled || res.Check.step("signin_check.directory") != "ok" {
		t.Fatalf("switching on: %+v %+v", res, res.Check)
	}

	// The catalog: groups of both pages and the app roles.
	var dir struct {
		Entries []struct{ Type, ID, Name string }
	}
	h.must("GET", "/api/directory?refresh=1", nil, &dir)
	var listed []string
	for _, e := range dir.Entries {
		listed = append(listed, e.Type+":"+e.Name)
	}
	if strings.Join(listed, ",") != "app-role:Lighthouse.Repository,group:Operations,group:Readers" {
		t.Fatalf("catalog: %v", listed)
	}
	h.must("POST", "/api/mappings", map[string]any{"kc_type": "group", "kc_id": groupOps, "source": "directory", "right": "sysadmin"}, nil)
	h.must("POST", "/api/mappings", map[string]any{"kc_type": "app-role", "kc_id": roleID, "source": "directory", "right": "repository"}, nil)
	// Typed in by id with a label of one's own: bound to the directory at the next reading.
	h.must("POST", "/api/mappings", map[string]any{"kc_type": "group", "kc_id": groupRO, "claim_value": "My label", "right": "read"}, nil)
	h.must("GET", "/api/directory?refresh=1", nil, &dir)
	for _, m := range h.mappingRows() {
		if m.KCID == groupRO && (m.ClaimValue != "Readers" || m.Source != "directory") {
			t.Fatalf("a typed id is not bound to its group: %+v", m)
		}
	}

	token := func(oid string, extra map[string]any) map[string]any {
		m := map[string]any{"sub": "pairwise-" + oid, "tid": tenantID, "oid": strings.ToUpper(oid), "preferred_username": oid[len(oid)-1:] + "@example.org", "name": "N " + oid[len(oid)-1:], "sid": "sid-" + oid}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	// Groups come by id; the name in the mapping is only what the directory calls them.
	anna, where := h.centralSignIn(tenant.Codes, token(userAnna, map[string]any{"groups": []string{strings.ToUpper(groupOps)}}), "")
	if status, _, admin := anna.sessionInfo(); where != "/#/" || status != 200 || !admin {
		t.Fatalf("sign-in by group id: %s %d %v", where, status, admin)
	}
	link, err := h.app.Store.LinkedAccountBySubject(tenantID + "/" + userAnna)
	if err != nil || link.User.Email != "a@example.org" {
		t.Fatalf("the account is not keyed by tenant and object id: %+v %v", link.User, err)
	}
	// A token of another tenant is not accepted, whatever it claims.
	if _, where = h.centralSignIn(tenant.Codes, token(userAnna, map[string]any{"tid": "99999999-2222-4333-8444-555555555555", "groups": []string{groupOps}}), ""); !strings.Contains(where, "error=exchange") {
		t.Fatalf("token of another tenant: %s", where)
	}
	// App roles come by value.
	cara, where := h.centralSignIn(tenant.Codes, token(userCara, map[string]any{"roles": []string{"Lighthouse.Repository"}}), "")
	var sess struct {
		Grants struct{ Repository, Sysadmin bool } `json:"grants"`
	}
	cara.must("GET", "/api/session", nil, &sess)
	if where != "/#/" || !sess.Grants.Repository || sess.Grants.Sysadmin {
		t.Fatalf("sign-in by app role: %s %+v", where, sess)
	}

	// A link made under the plain subject, before the profile was chosen, is found once and
	// moved to the lasting key.
	old, _ := h.app.Store.UpsertOIDCUser("pairwise-"+userBen, "ben-old", "", "")
	if _, where = h.centralSignIn(tenant.Codes, token(userBen, map[string]any{"groups": []string{groupOps}}), ""); where != "/#/" {
		t.Fatalf("sign-in with an older link: %s", where)
	}
	if link, err = h.app.Store.LinkedAccountBySubject(tenantID + "/" + userBen); err != nil || link.User.ID != old.ID {
		t.Fatalf("the older link was not moved: %+v %v", link, err)
	}

	// Too many groups for the token: they are read from the directory.
	calls := tenant.Calls
	over := token(userAnna, map[string]any{"_claim_names": map[string]any{"groups": "src1"}, "_claim_sources": map[string]any{"src1": map[string]any{"endpoint": "https://graph.example/x"}}})
	if anna, where = h.centralSignIn(tenant.Codes, over, ""); where != "/#/" || tenant.Calls == calls {
		t.Fatalf("groups left out of the token: %s", where)
	}
	if _, _, admin := anna.sessionInfo(); !admin {
		t.Fatal("groups from the directory give no rights")
	}

	// Accounts ahead of the first sign-in: a preview first, then the accounts with their key.
	h.must("DELETE", "/api/users/"+itoa(link.User.ID), nil, nil)
	var preview struct {
		Rows []struct{ Username, Name, Email, Status string }
	}
	h.must("POST", "/api/settings/oidc/provision", map[string]any{}, &preview)
	status := map[string]string{}
	for _, r := range preview.Rows {
		status[r.Username] = r.Status
	}
	if len(preview.Rows) != 3 || status["anna@example.org"] != "exists" || status["ben@example.org"] != "new" || status["cara@example.org"] != "exists" {
		t.Fatalf("preview: %+v", preview.Rows)
	}
	if h.accounts()["ben@example.org"] != nil {
		t.Fatal("the preview created an account")
	}
	// Only what gives a right can be chosen.
	if code, _ := h.call("POST", "/api/settings/oidc/provision", map[string]any{"entries": []map[string]string{{"type": "group", "id": "unknown"}}}, nil); code != 400 {
		t.Fatalf("members of an entry without mapping: %d", code)
	}
	var made struct{ Created, Linked int }
	h.must("POST", "/api/settings/oidc/provision", map[string]any{"entries": []map[string]string{{"type": "group", "id": groupOps}}, "apply": true}, &made)
	ben := h.accounts()["ben@example.org"]
	if made.Created != 1 || ben == nil || ben["display_name"] != "Ben B." || ben["link"] != "linked" || ben["last_login_at"].(float64) != 0 {
		t.Fatalf("accounts created ahead: %+v %v", made, ben)
	}
	if _, where = h.centralSignIn(tenant.Codes, token(userBen, map[string]any{"groups": []string{groupOps}}), ""); where != "/#/" || len(h.accounts()) != 4 {
		t.Fatalf("the first sign-in does not use the account created ahead: %s %v", where, h.accounts())
	}

	// Synchronising: who is gone from the directory loses access, who is back gets it again.
	var sync syncAnswer
	tenant.Users = tenant.Users[:2]
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if sync.Sync.Groups != 2 || sync.Sync.Roles != 1 || sync.Sync.Orphaned != 1 {
		t.Fatalf("synchronising after an account was deleted: %+v", sync.Sync)
	}
	if status, _, _ := cara.sessionInfo(); status != 401 {
		t.Fatalf("session of an account that is gone: %d", status)
	}
	var caraRow map[string]any
	for _, a := range h.accounts() {
		if a["orphan_reason"] == "directory" {
			caraRow = a
		}
	}
	if caraRow == nil || caraRow["link"] != "no_access" {
		t.Fatalf("the deleted account is not marked: %v", h.accounts())
	}
	tenant.Users = append(tenant.Users, oidctest.GraphUser{ID: userCara, Name: "Cara C.", UPN: "cara@example.org", Groups: []string{groupRO}})
	sync = syncAnswer{}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if sync.Sync.Returned != 1 {
		t.Fatalf("account that is back: %+v", sync.Sync)
	}

	// Whoever is signed in is measured against the directory: other rights end the sessions,
	// no rights mean no access.
	anna, _ = h.centralSignIn(tenant.Codes, token(userAnna, map[string]any{"groups": []string{groupOps}}), "")
	sync = syncAnswer{}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if status, _, _ := anna.sessionInfo(); sync.Sync.Ended != 0 || status != 200 {
		t.Fatalf("unchanged rights ended a session: %+v %d", sync.Sync, status)
	}
	tenant.Users[0].Groups = []string{groupRO}
	sync = syncAnswer{}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if status, _, _ := anna.sessionInfo(); sync.Sync.Ended != 1 || status != 401 {
		t.Fatalf("changed rights: %+v %d", sync.Sync, status)
	}
	anna, _ = h.centralSignIn(tenant.Codes, token(userAnna, map[string]any{"groups": []string{groupRO}}), "")
	tenant.Users[0].Groups = nil
	sync = syncAnswer{}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if status, _, _ := anna.sessionInfo(); sync.Sync.Orphaned != 1 || status != 401 {
		t.Fatalf("no group left: %+v %d", sync.Sync, status)
	}

	// Accounts without access go after the period, when that is switched on.
	save(map[string]any{"orphan_delete": true, "orphan_days": 30})
	before := len(h.accounts())
	sync = syncAnswer{}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if sync.Sync.Deleted != 0 || len(h.accounts()) != before {
		t.Fatalf("deleted before the period ended: %+v", sync.Sync)
	}
	h.app.SetClock(func() time.Time { return time.Now().Add(31 * 24 * time.Hour) })
	sync = syncAnswer{}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, &sync)
	if sync.Sync.Deleted != 1 || len(h.accounts()) != before-1 {
		t.Fatalf("not deleted after the period: %+v", sync.Sync)
	}
	h.app.SetClock(time.Now)

	// Renamed and deleted groups: the mapping follows the id, a deleted one grants nothing.
	tenant.Groups = map[string]string{groupOps: "Ops (new name)"}
	h.must("POST", "/api/settings/oidc/sync", map[string]any{}, nil)
	for _, m := range h.mappingRows() {
		switch m.KCID {
		case groupOps:
			if m.ClaimValue != "Ops (new name)" || m.KCMissing {
				t.Fatalf("renamed group: %+v", m)
			}
		case groupRO:
			if !m.KCMissing {
				t.Fatalf("deleted group: %+v", m)
			}
		}
	}
	if _, where = h.centralSignIn(tenant.Codes, token(userCara, map[string]any{"groups": []string{groupRO}}), ""); !strings.Contains(where, "error=no_access") {
		t.Fatalf("sign-in through a deleted group: %s", where)
	}

	// Missing permissions are named instead of failing: without the right to read accounts
	// the catalog still works, creating ahead does not.
	tenant.Denied["users"] = true
	var check struct {
		Check signInCheck `json:"check"`
	}
	h.must("POST", "/api/settings/oidc/check", map[string]any{}, &check)
	if !check.Check.OK || check.Check.step("signin_check.directory") != "ok" || check.Check.step("signin_check.part_users") != "skipped" {
		t.Fatalf("check without the right to read accounts: %+v", check.Check)
	}
	if code, _ := h.call("POST", "/api/settings/oidc/provision", map[string]any{}, nil); code != 400 {
		t.Fatalf("creating ahead without the right to read accounts: %d", code)
	}
	// Without the directory a token that leaves the groups out signs nobody in.
	save(map[string]any{"directory": false})
	if _, where = h.centralSignIn(tenant.Codes, over, ""); !strings.Contains(where, "error=no_access") {
		t.Fatalf("groups left out and no directory: %s", where)
	}
}
