package api_test

import (
	"strings"
	"testing"
)

func TestQueuedCommandsAndLostConnections(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.async, f.connector = true, "0.6.0"
	id := h.addSite(f, "Warteschlange", 1, "test")
	v1 := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)[0].VersionID
	v2 := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "2.0.0", "")}, false)[0].VersionID
	distribute := func(v int64) map[string]any {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": v, "activate": true}, &job)
		done := h.waitJob(job.ID)
		return map[string]any{"ok": done.OK, "failed": done.Failed, "message": done.Items[0].Message}
	}

	// The site confirms at once and reports the result separately.
	if res := distribute(v1); res["ok"] != 1 || f.plugins["tool"] != "1.0.0" {
		t.Fatalf("queued installation: %v %v", res, f.plugins)
	}
	// The connection breaks after the command arrived: the result still arrives and counts.
	f.mu.Lock()
	f.dropAfterQueue = true
	f.mu.Unlock()
	if res := distribute(v2); res["ok"] != 1 || f.plugins["tool"] != "2.0.0" {
		t.Fatalf("result after a lost connection: %v %v", res, f.plugins)
	}

	// An older connector without a queue gets no second chance: the item fails right away.
	f.mu.Lock()
	f.connector = "0.5.0"
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	f.mu.Lock()
	f.plugins["tool"] = "1.0.0"
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if res := distribute(v2); res["failed"] != 1 || !strings.Contains(res["message"].(string), "nicht erreichbar") {
		t.Fatalf("old connector with a lost connection: %v", res)
	}
}
