package api_test

import (
	"testing"
)

// Activating, deactivating and deleting a plugin on several sites names it by its slug; each
// site resolves its own plugin file. The connector is refused.
func TestPluginActionsBySlugAcrossSites(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	a, b := newFakeSite(t), newFakeSite(t)
	idA := h.addSite(a, "Alpha", 1, "stable")
	idB := h.addSite(b, "Beta", 1, "stable")
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.deactivate", "site_ids": []string{idA, idB}, "slug": "hello"}, &job)
	if done := h.waitJob(job.ID); done.OK != 2 || done.Failed != 0 || a.active["hello"] || b.active["hello"] {
		t.Fatalf("deactivate by slug on two sites: %+v", done)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.delete", "site_ids": []string{idA, idB}, "slug": "hello"}, &job)
	if done := h.waitJob(job.ID); done.OK != 2 || done.Failed != 0 {
		t.Fatalf("delete by slug on two sites: %+v", done)
	}
	if _, ok := a.plugins["hello"]; ok {
		t.Fatal("plugin still installed on Alpha")
	}
	if _, ok := b.plugins["hello"]; ok {
		t.Fatal("plugin still installed on Beta")
	}
	// Nothing left to delete: the request is refused as a whole.
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "plugin.delete", "site_ids": []string{idA}, "slug": "hello"}, nil); status < 400 {
		t.Fatalf("deleting a plugin that is not installed: %d", status)
	}

	a.mu.Lock()
	a.plugins["lighthouse-connector"] = "0.24.0"
	a.active["lighthouse-connector"] = true
	a.mu.Unlock()
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{idA}}, &job)
	h.waitJob(job.ID)
	for _, action := range []string{"plugin.deactivate", "plugin.delete"} {
		status, _ := h.call("POST", "/api/jobs", map[string]any{"action": action, "site_ids": []string{idA}, "slug": "lighthouse-connector"}, nil)
		status2, _ := h.call("POST", "/api/jobs", map[string]any{"action": action, "site_ids": []string{idA}, "file": "lighthouse-connector/lighthouse-connector.php"}, nil)
		if status < 400 || status2 < 400 {
			t.Fatalf("%s of the connector must be refused: %d %d", action, status, status2)
		}
	}
	if _, ok := a.plugins["lighthouse-connector"]; !ok || !a.active["lighthouse-connector"] {
		t.Fatal("the connector was changed")
	}
}
