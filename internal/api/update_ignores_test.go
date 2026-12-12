package api_test

import "testing"

// An ignored update is left out of "all updates" and of the count of a site, and cannot be
// chosen with the others; taking the rule back offers it again.
func TestIgnoredUpdates(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	id := h.addSite(f, "Seite", 1, "stable")
	rel := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(rel[0].VersionID)+"/release", map[string]any{}, nil)
	f.mu.Lock()
	f.plugins["tool"], f.active["tool"] = "0.5.0", true
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	before := h.site(id).UpdateCount

	type pending struct {
		Updates []struct {
			Key         string `json:"key"`
			Kind        string `json:"kind"`
			Slug        string `json:"slug"`
			Blocked     string `json:"blocked"`
			Preselected bool   `json:"preselected"`
		} `json:"updates"`
	}
	plugin := func() (string, string, bool) {
		var list pending
		h.must("POST", "/api/updates/pending", map[string]any{"site_ids": []string{id}}, &list)
		for _, u := range list.Updates {
			if u.Kind == "plugin" && u.Slug == "tool" {
				return u.Key, u.Blocked, u.Preselected
			}
		}
		t.Fatalf("the update of the plugin is not listed: %+v", list.Updates)
		return "", "", false
	}
	if _, blocked, pre := plugin(); blocked != "" || !pre {
		t.Fatalf("before: blocked %q preselected %v", blocked, pre)
	}

	// Only this version, only this site.
	h.must("POST", "/api/update-ignores", map[string]any{"site_id": id, "kind": "plugin", "slug": "tool", "version": "1.0.0", "note": "wartet auf Freigabe"}, nil)
	if _, blocked, pre := plugin(); blocked != "Ignoriert" || pre {
		t.Fatalf("ignored: blocked %q preselected %v", blocked, pre)
	}
	if got := h.site(id).UpdateCount; got != before-1 {
		t.Fatalf("the ignored update still counts: %d, before %d", got, before)
	}
	var detail struct {
		Plugins []struct {
			Slug          string `json:"slug"`
			UpdateVersion string `json:"update_version"`
			UpdateIgnored bool   `json:"update_ignored"`
		} `json:"plugins"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	seen := false
	for _, p := range detail.Plugins {
		if p.Slug == "tool" {
			seen = p.UpdateIgnored && p.UpdateVersion == "1.0.0"
		}
	}
	if !seen {
		t.Fatalf("the site does not show the update as ignored: %+v", detail.Plugins)
	}

	// "All updates" leaves the plugin alone.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}}, &job)
	h.waitJob(job.ID)
	f.mu.Lock()
	still := f.plugins["tool"]
	f.mu.Unlock()
	if still != "0.5.0" {
		t.Fatalf("the ignored update was installed: %s", still)
	}

	// Another version would be offered again: the rule names 1.0.0 only.
	var rules []struct {
		ID        int64  `json:"id"`
		SiteName  string `json:"site_name"`
		Version   string `json:"version"`
		Note      string `json:"note"`
		Removable bool   `json:"removable"`
	}
	h.must("GET", "/api/update-ignores", nil, &rules)
	if len(rules) != 1 || rules[0].SiteName != "Seite" || rules[0].Version != "1.0.0" || rules[0].Note != "wartet auf Freigabe" || !rules[0].Removable {
		t.Fatalf("rules: %+v", rules)
	}
	if status, _ := h.call("POST", "/api/update-ignores", map[string]any{"site_id": id, "kind": "core", "slug": "x"}, nil); status != 400 {
		t.Fatalf("a rule for WordPress itself: %d", status)
	}
	if status, _ := h.call("POST", "/api/update-ignores", map[string]any{"site_id": "nope", "kind": "plugin", "slug": "tool"}, nil); status != 404 {
		t.Fatalf("a rule for an unknown site: %d", status)
	}

	h.must("DELETE", "/api/update-ignores/"+itoa(rules[0].ID), nil, nil)
	if _, blocked, pre := plugin(); blocked != "" || !pre {
		t.Fatalf("restored: blocked %q preselected %v", blocked, pre)
	}
	// The run above installed everything else, so the restored update is the one left.
	if got := h.site(id).UpdateCount; got != 1 {
		t.Fatalf("count after restoring: %d", got)
	}

	// For all sites and every version.
	h.must("POST", "/api/update-ignores", map[string]any{"kind": "plugin", "slug": "tool"}, nil)
	if _, blocked, _ := plugin(); blocked != "Ignoriert" {
		t.Fatalf("rule for all sites: %q", blocked)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.update", "site_ids": []string{id}, "file": "tool/tool.php"}, &job)
	h.waitJob(job.ID)
	f.mu.Lock()
	still = f.plugins["tool"]
	f.mu.Unlock()
	if still != "1.0.0" {
		t.Fatalf("updating the one plugin on purpose still works: %s", still)
	}
}
