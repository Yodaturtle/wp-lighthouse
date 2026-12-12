package api_test

import (
	"os"
	"strings"
	"testing"

	"lighthouse/internal/store"
)

type repoList []store.Plugin

func (l repoList) find(slug string) *store.Plugin {
	for i := range l {
		if l[i].Slug == slug {
			return &l[i]
		}
	}
	return nil
}

type repoDetail struct {
	Plugin   store.Plugin          `json:"plugin"`
	Versions []store.PluginVersion `json:"versions"`
}

func (h *harness) repoPlugins() repoList {
	h.t.Helper()
	var list repoList
	h.must("GET", "/api/repo/plugins", nil, &list)
	return list
}

// A plugin has one home. An instance that may read the repository of another one uses its
// plugins for the own sites, without a second upload and without showing its own sites.
func TestRepositoryOfACoupledInstance(t *testing.T) {
	home := newHarness(t) // where the plugins are uploaded and released
	home.setupAndLogin()
	homeSite := newFakeSite(t)
	home.addSite(homeSite, "Seite der Quelle", 1, "stable")
	res := home.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", ""), "beta.zip": pluginZip("beta", "0.5.0", ""), "shared.zip": pluginZip("shared", "1.0.0", "")}, false)
	ids := map[string]int64{}
	for _, r := range res {
		ids[r.Slug] = r.VersionID
	}
	home.must("POST", "/api/repo/versions/"+itoa(ids["tool"])+"/release", map[string]any{}, nil)

	user := newHarness(t) // uses them
	user.setupAndLogin()
	user.upload(map[string][]byte{"shared.zip": pluginZip("shared", "2.0.0", ""), "own.zip": pluginZip("own", "3.0.0", "")}, false)
	f := newFakeSite(t)
	f.plugins["tool"], f.active["tool"], f.themeUpdate = "0.9.0", true, ""
	siteID := user.addSite(f, "Eigene Seite", 1, "stable")

	// The access is created where the repository lives, and it says what it gives away.
	var tok struct {
		Token string `json:"token"`
	}
	if status, _ := home.call("POST", "/api/coupling/tokens", map[string]any{"name": "Nichts", "sites": false}, nil); status != 400 {
		t.Fatalf("access that grants nothing accepted: %d", status)
	}
	home.must("POST", "/api/coupling/tokens", map[string]any{"name": "Nur Repository", "sites": false, "repo": true, "level": 3, "login": true}, &tok)
	var plain struct {
		Token string `json:"token"`
	}
	home.must("POST", "/api/coupling/tokens", map[string]any{"name": "Nur Seiten", "level": 2}, &plain)

	// With the repository access: no site, not even with the rights it asked for; the repository only.
	status, body := home.bearer("GET", "/api/remote/v1/sites", tok.Token, "")
	if status != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("sites visible with a repository access: %d %s", status, body)
	}
	if status, body = home.bearer("GET", "/api/remote/v1/info", tok.Token, ""); !strings.Contains(body, `"sites":false`) || !strings.Contains(body, `"repo":true`) {
		t.Fatalf("info: %d %s", status, body)
	}
	if status, body = home.bearer("GET", "/api/remote/v1/repository", tok.Token, ""); status != 200 || !strings.Contains(body, `"slug":"tool"`) || !strings.Contains(body, `"slug":"beta"`) || strings.Contains(body, `"signature":`) || strings.Contains(body, `"filename":`) {
		t.Fatalf("offered repository: %d %s", status, body)
	}
	// With the access for sites: no repository, no package.
	if status, _ = home.bearer("GET", "/api/remote/v1/repository", plain.Token, ""); status != 403 {
		t.Fatalf("repository without the permission: %d", status)
	}
	if status, _ = home.bearer("GET", "/api/remote/v1/repository/versions/"+itoa(ids["tool"])+"/download", plain.Token, ""); status != 403 {
		t.Fatalf("package without the permission: %d", status)
	}
	if status, body = home.bearer("GET", "/api/remote/v1/info", plain.Token, ""); !strings.Contains(body, `"sites":true`) || !strings.Contains(body, `"repo":false`) {
		t.Fatalf("info of a plain access: %d %s", status, body)
	}

	// The using instance takes the repository, not the sites.
	if status, _ := user.call("POST", "/api/coupling/remotes", map[string]any{"name": "Quelle", "url": home.srv.URL, "token": tok.Token, "group_id": 1, "use_sites": false, "use_repo": false}, nil); status != 400 {
		t.Fatalf("coupling that uses nothing accepted: %d", status)
	}
	var remote struct {
		ID  int64   `json:"id"`
		IDs []int64 `json:"ids"`
	}
	user.must("POST", "/api/coupling/remotes", map[string]any{"name": "Quelle", "url": home.srv.URL, "token": tok.Token, "group_id": 1, "use_sites": true, "use_repo": true}, &remote)
	// Sites and repository are separate couplings; the second one is the repository.
	if len(remote.IDs) != 2 {
		t.Fatalf("couplings created: %v", remote.IDs)
	}
	remote.ID = remote.IDs[1]
	var sites []listedSite
	user.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 1 || sites[0].ID != siteID {
		t.Fatalf("sites of the source shown although the access does not grant them: %+v", sites)
	}
	list := user.repoPlugins()
	tool, beta, shared, own := list.find("tool"), list.find("beta"), list.find("shared"), list.find("own")
	if tool == nil || tool.RemoteID != remote.ID || tool.RemoteName != "Quelle" || tool.LatestStable != "1.0.0" ||
		beta == nil || beta.LatestStable != "" || beta.LatestVersion != "0.5.0" ||
		shared == nil || shared.RemoteID != 0 || shared.LatestVersion != "2.0.0" || own == nil || own.RemoteID != 0 {
		t.Fatalf("repository of the using instance: tool=%+v beta=%+v shared=%+v", tool, beta, shared)
	}
	if n := len(list); n != 5 { // tool, beta, shared, own and the connector, which every instance carries itself
		t.Fatalf("%d plugins listed", n)
	}
	var coupling struct {
		Remotes []store.RemoteInstance `json:"remotes"`
	}
	user.must("GET", "/api/coupling", nil, &coupling)
	if len(coupling.Remotes) != 2 {
		t.Fatalf("couplings listed: %d", len(coupling.Remotes))
	}
	for _, r := range coupling.Remotes {
		if r.ID == remote.ID && (r.UseSites || r.GrantSites || !r.GrantRepo || !r.UseRepo || r.PluginCount != 2 || r.RepoNote != "shared (im eigenen Repository)" || r.SiteCount != 0) {
			t.Fatalf("coupling of the repository as shown: %+v", r)
		}
		if r.ID != remote.ID && (!r.UseSites || r.UseRepo || r.GrantSites || r.PluginCount != 0 || r.SiteCount != 0) {
			t.Fatalf("coupling of the sites as shown: %+v", r)
		}
	}

	// The own site gets the update from the other repository; the package is fetched once.
	var detail struct {
		Site struct {
			UpdateCount int `json:"update_count"`
		} `json:"site"`
	}
	// The site had the plugin before the other repository was coupled; the update is offered at once.
	user.must("GET", "/api/sites/"+siteID, nil, &detail)
	if detail.Site.UpdateCount != 1 {
		t.Fatalf("update from the other repository not offered: %d", detail.Site.UpdateCount)
	}
	var job struct {
		ID int64 `json:"id"`
	}
	user.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{siteID}}, &job)
	if done := user.waitJob(job.ID); done.OK != 1 || f.plugins["tool"] != "1.0.0" {
		t.Fatalf("update: %+v, installed %q", done.Items, f.plugins["tool"])
	}
	second := newFakeSite(t)
	second.plugins["tool"], second.active["tool"], second.themeUpdate = "0.9.0", true, ""
	secondID := user.addSite(second, "Zweite eigene Seite", 1, "stable")
	user.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{secondID}}, &job)
	if done := user.waitJob(job.ID); done.OK != 1 || second.plugins["tool"] != "1.0.0" {
		t.Fatalf("second update: %+v", done.Items)
	}
	_, audit := home.get("/api/audit")
	if n := strings.Count(audit, "an eine gekoppelte Instanz ausgeliefert"); n != 1 {
		t.Fatalf("package fetched %d times", n)
	}

	// The plugin is maintained at its home: nothing can be changed about it here.
	var d repoDetail
	user.must("GET", "/api/repo/plugins/"+itoa(tool.ID), nil, &d)
	if len(d.Versions) != 1 || d.Versions[0].RemoteID != remote.ID || d.Versions[0].Stage != "stable" || d.Versions[0].UploadedBy != "Quelle" {
		t.Fatalf("version as shown: %+v", d.Versions)
	}
	user.must("GET", "/api/repo/plugins/"+itoa(beta.ID), nil, &d)
	betaVersion := d.Versions[0].ID
	for _, try := range [][2]string{{"POST", "/api/repo/versions/" + itoa(betaVersion) + "/release"}, {"DELETE", "/api/repo/versions/" + itoa(betaVersion)}, {"DELETE", "/api/repo/plugins/" + itoa(beta.ID)}} {
		if status, code := user.call(try[0], try[1], map[string]any{}, nil); status != 409 || code != "FOREIGN" {
			t.Fatalf("%s %s on a plugin of another instance: %d %s", try[0], try[1], status, code)
		}
	}
	if up := user.upload(map[string][]byte{"tool.zip": pluginZip("tool", "9.0.0", "")}, false); up[0].OK || !strings.Contains(up[0].Message, "wird dort gepflegt") {
		t.Fatalf("upload of a plugin that lives elsewhere: %+v", up[0])
	}

	// Nothing is passed on: a third instance reading the repository here sees what was uploaded here.
	var onward struct {
		Token string `json:"token"`
	}
	user.must("POST", "/api/coupling/tokens", map[string]any{"name": "Dritte", "sites": false, "repo": true}, &onward)
	if status, body = user.bearer("GET", "/api/remote/v1/repository", onward.Token, ""); status != 200 || strings.Contains(body, `"slug":"tool"`) || strings.Contains(body, `"slug":"beta"`) || !strings.Contains(body, `"slug":"own"`) {
		t.Fatalf("repository passed on: %d %s", status, body)
	}
	user.must("GET", "/api/repo/plugins/"+itoa(tool.ID), nil, &d)
	if status, _ = user.bearer("GET", "/api/remote/v1/repository/versions/"+itoa(d.Versions[0].ID)+"/download", onward.Token, ""); status != 404 {
		t.Fatalf("package of another instance passed on: %d", status)
	}

	// Release and new versions at the home arrive with the next synchronisation.
	home.must("POST", "/api/repo/versions/"+itoa(ids["beta"])+"/release", map[string]any{}, nil)
	home.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.1.0", "")}, false)
	user.must("POST", "/api/coupling/remotes/"+itoa(remote.ID)+"/sync", map[string]any{}, nil)
	list = user.repoPlugins()
	if b, tl := list.find("beta"), list.find("tool"); b.LatestStable != "0.5.0" || tl.LatestVersion != "1.1.0" || tl.LatestStable != "1.0.0" {
		t.Fatalf("after changes at the home: beta=%+v tool=%+v", b, tl)
	}

	// A package that does not match its description is refused and not kept.
	homeBeta, _ := home.app.Store.Version(ids["beta"])
	if err := os.WriteFile(home.app.PackagePath(homeBeta), pluginZip("beta", "0.5.0", "manipuliert"), 0o640); err != nil {
		t.Fatal(err)
	}
	second.mu.Lock()
	second.plugins["beta"], second.active["beta"] = "0.1.0", true
	second.mu.Unlock()
	user.must("POST", "/api/sites/"+secondID+"/refresh", map[string]any{}, nil)
	user.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{secondID}}, &job)
	done := user.waitJob(job.ID)
	userBeta, _ := user.app.Store.Version(betaVersion)
	if _, err := os.Stat(user.app.PackagePath(userBeta)); done.Failed != 1 || second.plugins["beta"] != "0.1.0" || err == nil {
		t.Fatalf("tampered package: %+v installed=%q kept=%v", done.Items, second.plugins["beta"], err == nil)
	}

	// Switched off, the plugins of the other instance are gone; the own ones stay.
	if status, _ := user.call("PATCH", "/api/coupling/remotes/"+itoa(remote.ID), map[string]any{"use_sites": true}, nil); status != 400 {
		t.Fatalf("repository coupling took over the sites: %d", status)
	}
	user.must("PATCH", "/api/coupling/remotes/"+itoa(remote.ID), map[string]any{"use_repo": false}, nil)
	list = user.repoPlugins()
	if list.find("tool") != nil || list.find("beta") != nil || list.find("shared") == nil || list.find("own") == nil {
		t.Fatalf("after switching the repository off: %d plugins", len(list))
	}
	user.must("GET", "/api/sites/"+siteID, nil, &detail)
	if detail.Site.UpdateCount != 0 {
		t.Fatalf("updates still offered: %d", detail.Site.UpdateCount)
	}
	// Removing the coupling of the repository leaves the one of the sites alone.
	user.must("DELETE", "/api/coupling/remotes/"+itoa(remote.ID), nil, nil)
	var left struct {
		Remotes []struct {
			ID       int64 `json:"id"`
			UseSites bool  `json:"use_sites"`
		} `json:"remotes"`
	}
	user.must("GET", "/api/coupling", nil, &left)
	if len(left.Remotes) != 1 || left.Remotes[0].ID != remote.IDs[0] || !left.Remotes[0].UseSites {
		t.Fatalf("couplings left: %+v", left.Remotes)
	}
}
