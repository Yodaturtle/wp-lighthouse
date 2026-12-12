package api_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// bearer performs a request against the endpoints for coupled instances.
func (h *harness) bearer(method, path, token, body string) (int, string) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

type listedSite struct {
	store.Site
	Level    int  `json:"level"`
	CanLogin bool `json:"can_login"`
}

func TestInstanceCoupling(t *testing.T) {
	// The owning instance has two site groups; only the first is shared.
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.coreUpdate, f.translation = "6.9", 2
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")
	var group struct {
		ID int64 `json:"id"`
	}
	owner.must("POST", "/api/groups", map[string]any{"name": "Intern"}, &group)
	hidden := newFakeSite(t)
	hiddenID := owner.addSite(hidden, "Interne Seite", group.ID, "stable")

	var created struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	for _, bad := range []map[string]any{{"name": "", "level": 2}, {"name": "X", "level": 4}, {"name": "X", "level": 2, "group_ids": []int64{99}}, {"name": "X", "level": 2, "expires_at": 5}} {
		if status, _ := owner.call("POST", "/api/coupling/tokens", bad, nil); status != 400 {
			t.Fatalf("accepted invalid coupling access %v", bad)
		}
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 2, "login": true, "group_ids": []int64{1}}, &created)
	if !strings.HasPrefix(created.Token, "lhc_") || len(created.Token) < 40 {
		t.Fatalf("unexpected token: %q", created.Token)
	}
	if _, body := owner.get("/api/coupling"); strings.Contains(body, created.Token) || strings.Contains(body, "token_hash") || !strings.Contains(body, `"name":"Privat"`) {
		t.Fatalf("token list wrong or leaking: %s", body)
	}

	// Access with the token: no session, no cookie, only the shared group, never administrative endpoints.
	for name, token := range map[string]string{"none": "", "wrong": "lhc_" + strings.Repeat("a", 43), "other format": "something"} {
		if status, _ := owner.bearer("GET", "/api/remote/v1/sites", token, ""); status != 401 {
			t.Fatalf("token %q accepted: %d", name, status)
		}
	}
	status, body := owner.bearer("GET", "/api/remote/v1/sites", created.Token, "")
	if status != 200 || !strings.Contains(body, "Partnerseite") || strings.Contains(body, "Interne Seite") || strings.Contains(body, "site_key") || strings.Contains(body, "endpoint") {
		t.Fatalf("remote site list wrong: %d %s", status, body)
	}
	if status, _ = owner.bearer("GET", "/api/remote/v1/sites/"+hiddenID, created.Token, ""); status != 404 {
		t.Fatalf("site outside the scope visible: %d", status)
	}
	for _, path := range []string{"/api/settings", "/api/sites", "/api/coupling", "/api/audit", "/api/session"} {
		if status, _ = owner.bearer("GET", path, created.Token, ""); status != 401 {
			t.Fatalf("token opens %s: %d", path, status)
		}
	}
	if status, _ = owner.bearer("POST", "/api/remote/v1/jobs", created.Token, `{"action":"core.update","site_ids":["`+ownID+`"]}`); status != 403 {
		t.Fatalf("token with the update level may update WordPress: %d", status)
	}
	if status, _ = owner.bearer("POST", "/api/remote/v1/jobs", created.Token, `{"action":"refresh","site_ids":["`+hiddenID+`"]}`); status != 403 && status != 400 {
		t.Fatalf("token may act outside its scope: %d", status)
	}

	// The including instance.
	priv := newHarness(t)
	priv.setupAndLogin()
	var remote struct {
		ID int64 `json:"id"`
	}
	if status, _ := priv.call("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": "lhc_" + strings.Repeat("b", 43), "group_id": 1}, nil); status != 502 {
		t.Fatalf("coupling with a wrong token: %d", status)
	}
	if status, _ := owner.call("POST", "/api/coupling/remotes", map[string]any{"name": "Selbst", "url": owner.srv.URL, "token": created.Token, "group_id": 1}, nil); status != 400 {
		t.Fatalf("an instance coupled with itself: %d", status)
	}
	priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": created.Token, "group_id": 1}, &remote)
	if status, _ := priv.call("POST", "/api/coupling/remotes", map[string]any{"name": "Nochmal", "url": owner.srv.URL, "token": created.Token, "group_id": 1}, nil); status != 400 {
		t.Fatalf("the same instance coupled twice: %d", status)
	}

	sites := func(h *harness) []listedSite {
		var out []listedSite
		h.must("GET", "/api/sites", nil, &out)
		return out
	}
	list := sites(priv)
	if len(list) != 1 || list[0].Name != "Partnerseite" || list[0].RemoteName != "Partner" || list[0].RemoteID != remote.ID || list[0].Level != 2 || !list[0].CanLogin ||
		list[0].Status != "paired" || list[0].CoreUpdate != "6.9" || list[0].UpdateCount != 2 || list[0].GroupName != "Standard" || list[0].ID == ownID {
		t.Fatalf("copy of the remote site wrong: %+v", list)
	}
	copyID := list[0].ID
	var detail struct {
		Plugins []store.SitePlugin `json:"plugins"`
		Themes  []store.SiteTheme  `json:"themes"`
		Report  map[string]any     `json:"report"`
	}
	priv.must("GET", "/api/sites/"+copyID, nil, &detail)
	if len(detail.Plugins) != 1 || detail.Plugins[0].Slug != "hello" || len(detail.Themes) != 1 || detail.Themes[0].UpdateVersion != "1.1" || detail.Report["php_version"] != "8.3" {
		t.Fatalf("inventory of the copy wrong: %+v", detail)
	}

	// Actions are forwarded; the owning instance plans and executes them and logs who asked.
	var job struct {
		ID int64 `json:"id"`
	}
	priv.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{copyID}}, &job)
	done := priv.waitJob(job.ID)
	if done.OK != 1 || done.Failed != 0 || f.themeUpdate != "" || f.translation != 0 || f.wpVersion != "6.8" || f.lastActor != "admin über Privat" {
		t.Fatalf("forwarded job wrong: %+v theme=%q translations=%d actor=%q", done.Items, f.themeUpdate, f.translation, f.lastActor)
	}
	if !strings.Contains(done.Items[0].Message, "2 Teile erledigt") {
		t.Fatalf("result message: %q", done.Items[0].Message)
	}
	if _, audit := owner.get("/api/audit?q=" + "admin%20%C3%BCber%20Privat"); !strings.Contains(audit, "job.create") {
		t.Fatalf("owning instance did not log the remote actor: %s", audit)
	}
	if list = sites(priv); list[0].UpdateCount != 1 || list[0].Translations != 0 {
		t.Fatalf("copy not refreshed after the job: %+v", list[0])
	}
	// The scope of the coupling access limits what even a local administrator can do.
	if status, _ := priv.call("POST", "/api/jobs", map[string]any{"action": "core.update", "site_ids": []string{copyID}}, nil); status != 400 {
		t.Fatalf("core update beyond the scope of the access: %d", status)
	}
	// Packages of the including instance stay with its own sites.
	res := priv.upload(map[string][]byte{"hello.zip": pluginZip("hello", "1.1", "")}, false)
	if status, _ := priv.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{copyID}, "version_id": res[0].VersionID}, nil); status != 400 {
		t.Fatalf("local package distributed to a remote site: %d", status)
	}
	if list = sites(priv); list[0].UpdateCount != 1 {
		t.Fatalf("the local repository changed the update state of a remote site: %+v", list[0])
	}

	// Backend login through the owning instance.
	var login struct{ URL, Token string }
	priv.must("POST", "/api/sites/"+copyID+"/login", map[string]any{}, &login)
	if !strings.HasPrefix(login.URL, f.srv.URL) || login.Token != "one-time-token" || f.loginTokens != 1 {
		t.Fatalf("remote login wrong: %+v", login)
	}
	// Refresh pulls a fresh inventory.
	f.mu.Lock()
	f.plugins["extra"] = "1.0"
	f.mu.Unlock()
	priv.must("POST", "/api/sites/"+copyID+"/refresh", map[string]any{}, nil)
	if list = sites(priv); list[0].PluginCount != 2 {
		t.Fatalf("refresh did not update the copy: %+v", list[0])
	}

	// The copy is managed where it lives.
	for _, r := range [][2]string{{"PATCH", "/api/sites/" + copyID}, {"DELETE", "/api/sites/" + copyID}, {"POST", "/api/sites/" + copyID + "/pairing"}, {"POST", "/api/sites/" + copyID + "/confirm"}} {
		if status, code := priv.call(r[0], r[1], map[string]any{}, nil); status != 409 || code != "REMOTE_SITE" {
			t.Fatalf("%s %s on a remote site: %d %s", r[0], r[1], status, code)
		}
	}
	// Local rights still apply on top.
	g1 := int64(1)
	reader := priv.asOIDCUser("reader", auth.ComputeGrants(auth.Names("r"), []store.RoleMapping{{ClaimValue: "r", Right: "read", GroupID: &g1}}))
	if l := sites(reader); len(l) != 1 || l[0].Level != 1 || l[0].CanLogin {
		t.Fatalf("local reader sees the remote site with wrong rights: %+v", l)
	}
	if status, _ := reader.call("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{copyID}}, nil); status != 403 && status != 400 {
		t.Fatalf("local reader may update a remote site: %d", status)
	}
	if status, _ := reader.call("GET", "/api/coupling", nil, nil); status != 403 {
		t.Fatalf("coupling settings for a non-admin: %d", status)
	}
	// The emergency stop of the including instance also holds forwarded actions.
	priv.must("PUT", "/api/settings/paused", map[string]any{"paused": true}, nil)
	if status, code := priv.call("POST", "/api/sites/"+copyID+"/refresh", map[string]any{}, nil); status != 409 || code != "PAUSED" {
		t.Fatalf("refresh while paused: %d %s", status, code)
	}
	priv.must("PUT", "/api/settings/paused", map[string]any{"paused": false}, nil)

	// Copies are never passed on to a third instance.
	var privToken struct {
		Token string `json:"token"`
	}
	priv.must("POST", "/api/coupling/tokens", map[string]any{"name": "Dritte", "level": 3, "login": true}, &privToken)
	if status, body = priv.bearer("GET", "/api/remote/v1/sites", privToken.Token, ""); status != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("copies passed on: %d %s", status, body)
	}
	if status, _ = priv.bearer("GET", "/api/remote/v1/sites/"+copyID, privToken.Token, ""); status != 404 {
		t.Fatalf("copy readable through a token: %d", status)
	}
	if status, _ = priv.bearer("POST", "/api/remote/v1/jobs", privToken.Token, `{"action":"refresh","site_ids":["`+copyID+`"]}`); status != 400 {
		t.Fatalf("copy usable through a token: %d", status)
	}
	if status, _ = priv.bearer("GET", "/api/remote/v1/jobs/1", privToken.Token, ""); status != 404 {
		t.Fatalf("job on a copy readable through a token: %d", status)
	}

	// A site removed from the scope disappears; a revoked access leaves the copies but nothing works any more.
	owner.must("PATCH", "/api/sites/"+ownID, map[string]any{"group_id": group.ID}, nil)
	priv.must("POST", "/api/coupling/remotes/"+itoa(remote.ID)+"/sync", map[string]any{}, nil)
	if list = sites(priv); len(list) != 0 {
		t.Fatalf("site outside the scope still listed: %+v", list)
	}
	owner.must("PATCH", "/api/sites/"+ownID, map[string]any{"group_id": 1}, nil)
	priv.must("POST", "/api/coupling/remotes/"+itoa(remote.ID)+"/sync", map[string]any{}, nil)
	if list = sites(priv); len(list) != 1 {
		t.Fatalf("site did not come back: %+v", list)
	}
	copyID = list[0].ID
	owner.must("DELETE", "/api/coupling/tokens/"+itoa(created.ID), nil, nil)
	if status, code := priv.call("POST", "/api/coupling/remotes/"+itoa(remote.ID)+"/sync", map[string]any{}, nil); status != 502 || code != "REMOTE_AUTH" {
		t.Fatalf("sync with a revoked access: %d %s", status, code)
	}
	var coupling struct {
		Remotes []store.RemoteInstance `json:"remotes"`
	}
	priv.must("GET", "/api/coupling", nil, &coupling)
	if len(coupling.Remotes) != 1 || !strings.Contains(coupling.Remotes[0].LastError, "lehnt den Kopplungszugang ab") || coupling.Remotes[0].SiteCount != 1 {
		t.Fatalf("state of the coupling after the revocation: %+v", coupling.Remotes)
	}
	priv.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{copyID}}, &job)
	if done = priv.waitJob(job.ID); done.Failed != 1 {
		t.Fatalf("action with a revoked access: %+v", done)
	}
	// Ending the coupling removes the copies.
	priv.must("DELETE", "/api/coupling/remotes/"+itoa(remote.ID), nil, nil)
	if list = sites(priv); len(list) != 0 {
		t.Fatalf("copies remain after the coupling ended: %+v", list)
	}

	// An access with an expiry date stops working by itself.
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Kurz", "level": 1, "expires_at": time.Now().Unix() + 1}, &created)
	if status, _ = owner.bearer("GET", "/api/remote/v1/info", created.Token, ""); status != 200 {
		t.Fatalf("fresh access rejected: %d", status)
	}
	time.Sleep(2100 * time.Millisecond)
	if status, _ = owner.bearer("GET", "/api/remote/v1/info", created.Token, ""); status != 401 {
		t.Fatalf("expired access accepted: %d", status)
	}
}
