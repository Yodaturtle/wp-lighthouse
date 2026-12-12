package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// The archive keeps plugins that are no longer in use: with versions and documents, but
// handed to no site. Only a plugin that is installed nowhere can go there, and it comes
// back as it was.
func TestPluginArchive(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.plugins, f.active = map[string]string{"inuse": "1.0.0"}, map[string]bool{"inuse": true}
	siteID := h.addSite(f, "Alpha", 1, "stable")
	ids, versions := map[string]int64{}, map[string]int64{}
	for _, r := range h.upload(map[string][]byte{"old.zip": pluginZip("oldtool", "1.0.0", ""), "inuse.zip": pluginZip("inuse", "1.1.0", "")}, false) {
		ids[r.Slug], versions[r.Slug] = r.PluginID, r.VersionID
	}
	h.must("POST", "/api/repo/versions/"+itoa(versions["oldtool"])+"/release", map[string]any{}, nil)
	h.must("POST", "/api/repo/versions/"+itoa(versions["inuse"])+"/release", map[string]any{}, nil)
	archive := func(slug string) (int, string) {
		return h.call("POST", "/api/repo/plugins/"+itoa(ids[slug])+"/archive", map[string]any{}, nil)
	}
	dashboard := func() int {
		var d struct {
			RepoPlugins int `json:"repo_plugins"`
		}
		h.must("GET", "/api/dashboard", nil, &d)
		return d.RepoPlugins
	}
	inUse := dashboard()

	// What is installed somewhere stays in use; the connector belongs to Lighthouse.
	if status, code := archive("inuse"); status != 409 || code != "INSTALLED" {
		t.Fatalf("archived a plugin that is installed: %d %s", status, code)
	}
	if conn := h.repoPlugins().find("lighthouse-connector"); conn != nil {
		if status, _ := h.call("POST", "/api/repo/plugins/"+itoa(conn.ID)+"/archive", map[string]any{}, nil); status != 400 {
			t.Fatalf("archived the connector: %d", status)
		}
	}
	// Whoever may not maintain the repository may not archive either.
	reader := h.asOIDCUser("reader", auth.Grants{All: auth.LevelManage})
	if status, _ := reader.call("POST", "/api/repo/plugins/"+itoa(ids["oldtool"])+"/archive", map[string]any{}, nil); status != 403 {
		t.Fatalf("archived without the right for the repository: %d", status)
	}

	if status, body := archive("oldtool"); status != 200 {
		t.Fatalf("archive: %d %s", status, body)
	}
	p := h.repoPlugins().find("oldtool")
	if p == nil || p.ArchivedAt == 0 || p.ArchivedBy != "admin" || p.VersionCount != 1 || p.LatestStable != "1.0.0" {
		t.Fatalf("archived plugin in the list: %+v", p)
	}
	if dashboard() != inUse-1 {
		t.Fatalf("the archive counts as repository in use: %d -> %d", inUse, dashboard())
	}
	if len(h.auditActions("repo.archive_plugin")) != 1 {
		t.Fatal("archiving is not in the log")
	}
	// Nothing hands it to a site: no distribution, no release, no new version.
	if status, body := h.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{siteID}, "version_id": versions["oldtool"], "activate": true}, nil); status == 200 || status == 201 {
		t.Fatalf("an archived plugin was planned for a site: %d %s", status, body)
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{siteID}, "slug": "oldtool", "activate": true}, nil); status == 200 || status == 201 {
		t.Fatalf("an archived plugin was planned by its name: %d", status)
	}
	res := h.upload(map[string][]byte{"old2.zip": pluginZip("oldtool", "1.1.0", "")}, false)
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Message, "upload.archived") && !strings.Contains(res[0].Message, "Archiv") {
		t.Fatalf("an archived plugin took a new version: %+v", res)
	}
	// The package itself stays available to whoever maintains the repository.
	if status, body := h.get("/api/repo/versions/" + itoa(versions["oldtool"]) + "/download"); status != 200 || len(body) == 0 {
		t.Fatalf("package of an archived plugin: %d", status)
	}
	// A site that got the plugin by hand is offered no update from the archive.
	f.mu.Lock()
	f.plugins["oldtool"] = "0.9.0"
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+siteID+"/refresh", map[string]any{}, nil)
	updateOf := func(slug string) string {
		var detail struct {
			Plugins []struct {
				Slug          string `json:"slug"`
				UpdateVersion string `json:"update_version"`
			} `json:"plugins"`
		}
		h.must("GET", "/api/sites/"+siteID, nil, &detail)
		for _, p := range detail.Plugins {
			if p.Slug == slug {
				return p.UpdateVersion
			}
		}
		return "?"
	}
	if updateOf("oldtool") != "" || updateOf("inuse") != "1.1.0" {
		t.Fatalf("updates with an archived plugin: oldtool %q, inuse %q", updateOf("oldtool"), updateOf("inuse"))
	}

	// Back from the archive everything is as before.
	h.must("POST", "/api/repo/plugins/"+itoa(ids["oldtool"])+"/restore", map[string]any{}, nil)
	if p := h.repoPlugins().find("oldtool"); p == nil || p.ArchivedAt != 0 || p.ArchivedBy != "" {
		t.Fatalf("restored plugin: %+v", p)
	}
	if updateOf("oldtool") != "1.0.0" || dashboard() != inUse {
		t.Fatalf("after restoring: update %q, %d plugins in use", updateOf("oldtool"), dashboard())
	}
	if res := h.upload(map[string][]byte{"old2.zip": pluginZip("oldtool", "1.1.0", "")}, false); len(res) != 1 || !res[0].OK {
		t.Fatalf("upload after restoring: %+v", res)
	}
}

// A coupled instance that uses this repository sees nothing of the archive.
func TestArchiveIsNotOfferedToCoupledInstances(t *testing.T) {
	home := newHarness(t)
	home.setupAndLogin()
	ids := map[string]int64{}
	for _, r := range home.upload(map[string][]byte{"a.zip": pluginZip("kept", "1.0.0", ""), "b.zip": pluginZip("shelved", "1.0.0", "")}, false) {
		ids[r.Slug] = r.PluginID
		home.must("POST", "/api/repo/versions/"+itoa(r.VersionID)+"/release", map[string]any{}, nil)
	}
	var access struct {
		Token string `json:"token"`
	}
	home.must("POST", "/api/coupling/tokens", map[string]any{"name": "Nutzer", "sites": false, "repo": true}, &access)
	offered := func() string {
		_, body := home.bearer("GET", "/api/remote/v1/repository", access.Token, "")
		return body
	}
	if body := offered(); !strings.Contains(body, `"shelved"`) || !strings.Contains(body, `"kept"`) {
		t.Fatalf("repository offered before archiving: %s", body)
	}
	home.must("POST", "/api/repo/plugins/"+itoa(ids["shelved"])+"/archive", map[string]any{}, nil)
	if body := offered(); strings.Contains(body, `"shelved"`) || !strings.Contains(body, `"kept"`) {
		t.Fatalf("repository offered with an archived plugin: %s", body)
	}
}
