package api_test

import (
	"net/http"
	"strings"
	"testing"
)

func TestInstallSeveralPluginsOnSeveralSites(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	a, b := newFakeSite(t), newFakeSite(t)
	aID := h.addSite(a, "Alpha", 1, "test")
	bID := h.addSite(b, "Beta", 1, "test")
	h.upload(map[string][]byte{"one.zip": pluginZip("one", "1.0.0", ""), "two.zip": pluginZip("two", "1.0.0", "")}, false)
	b.mu.Lock()
	b.plugins["two"] = "1.0.0"
	b.mu.Unlock()
	var refresh struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{aID, bID}}, &refresh)
	h.waitJob(refresh.ID)

	var created struct {
		ID      int64    `json:"id"`
		Skipped []string `json:"skipped"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugins.install", "site_ids": []string{aID, bID}, "activate": true,
		"plugins": []map[string]any{{"source": "repo", "slug": "one"}, {"source": "repo", "slug": "two"}}}, &created)
	job := h.waitJob(created.ID)
	var commands []string
	reports := 0
	for _, it := range job.Items {
		if it.Command == "plugin.install" {
			commands = append(commands, it.SiteName+":"+it.Label)
		}
		if it.Command == "final.report" {
			reports++
		}
	}
	// Three installations: the site that runs "two" already is left out for it, with the reason.
	if len(commands) != 3 || reports != 2 || job.Failed != 0 || len(created.Skipped) != 1 || !strings.HasPrefix(created.Skipped[0], "two – Beta") {
		t.Fatalf("job: %v reports=%d skipped=%v items=%+v", commands, reports, created.Skipped, job.Items)
	}
	if a.plugins["one"] != "1.0.0" || a.plugins["two"] != "1.0.0" || b.plugins["one"] != "1.0.0" {
		t.Fatalf("installed: %v %v", a.plugins, b.plugins)
	}
	if !strings.Contains(job.Title, "2 Plugins installieren") || !strings.Contains(job.Title, "2 Seiten") {
		t.Fatalf("title: %s", job.Title)
	}

	// Nothing left to do: the reason of the first plugin comes back.
	if status, code := h.call("POST", "/api/jobs", map[string]any{"action": "plugins.install", "site_ids": []string{aID},
		"plugins": []map[string]any{{"source": "repo", "slug": "one"}}}, nil); status != http.StatusBadRequest || code != "INVALID" {
		t.Fatalf("nothing to do: %d %s", status, code)
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "plugins.install", "site_ids": []string{aID}, "plugins": []map[string]any{}}, nil); status != http.StatusBadRequest {
		t.Fatalf("no plugin: %d", status)
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "plugins.install", "site_ids": []string{aID}, "plugins": []map[string]any{{"source": "ftp", "slug": "x"}}}, nil); status != http.StatusBadRequest {
		t.Fatalf("unknown source: %d", status)
	}
}
