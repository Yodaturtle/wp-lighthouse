package api_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"lighthouse/internal/keys"
)

func TestBulkSiteChanges(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	a := h.addSite(newFakeSite(t), "A", 1, "stable")
	b := h.addSite(newFakeSite(t), "B", 1, "stable")
	var group struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/groups", map[string]any{"name": "Partner"}, &group)
	for _, bad := range []map[string]any{{"site_ids": []string{a}}, {"site_ids": []string{a}, "channel": "beta"}, {"site_ids": []string{a}, "group_id": 99}} {
		if status, _ := h.call("POST", "/api/sites/bulk", bad, nil); status != 400 {
			t.Fatalf("invalid bulk change accepted: %v", bad)
		}
	}
	var res struct {
		Changed int `json:"changed"`
	}
	h.must("POST", "/api/sites/bulk", map[string]any{"site_ids": []string{a, b, "unknown"}, "group_id": group.ID, "channel": "test"}, &res)
	if res.Changed != 2 {
		t.Fatalf("changed = %d", res.Changed)
	}
	var sites []listedSite
	h.must("GET", "/api/sites", nil, &sites)
	for _, s := range sites {
		if s.GroupID != group.ID || s.Channel != "test" {
			t.Fatalf("site not changed: %+v", s.Site)
		}
	}
	h.must("POST", "/api/sites/bulk", map[string]any{"site_ids": []string{a, b}, "channel": "test"}, &res)
	if res.Changed != 0 {
		t.Fatal("unchanged sites counted")
	}
}

func TestReinstallSameVersion(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	id := h.addSite(f, "A", 1, "test")
	r := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": r[0].VersionID}, &job)
	if done := h.waitJob(job.ID); done.OK != 1 {
		t.Fatalf("first installation failed: %+v", done.Items)
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": r[0].VersionID}, nil); status != 400 {
		t.Fatalf("same version without reinstall: %d", status)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": r[0].VersionID, "reinstall": true}, &job)
	done := h.waitJob(job.ID)
	if done.OK != 1 || done.Items[0].Label != "tool 1.0.0 (erneut)" {
		t.Fatalf("reinstallation failed: %+v", done.Items)
	}
}

func TestSystemStatus(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	var st map[string]any
	h.must("GET", "/api/system", nil, &st)
	for _, k := range []string{"cpus", "mem_total", "app_rss", "disk_total", "database_size", "packages_size"} {
		if v, _ := st[k].(float64); v <= 0 {
			t.Fatalf("%s missing: %v", k, st)
		}
	}
	if st["plugins"].(float64) < 1 || st["version"] != "test" {
		t.Fatalf("counts wrong: %v", st)
	}
}

func TestProtectionCodeAndUninstall(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	old := newFakeSite(t)
	old.connector = "0.1.0"
	oldID := h.addSite(old, "Alt", 1, "stable")
	if status, code := h.call("POST", "/api/sites/"+oldID+"/uninstall", map[string]any{}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("old connector: %d %s", status, code)
	}
	f := newFakeSite(t)
	f.connector = "0.6.0"
	id := h.addSite(f, "Neu", 1, "stable")
	var unlock struct {
		Code      string `json:"code"`
		ExpiresAt int64  `json:"expires_at"`
	}
	h.must("POST", "/api/sites/"+id+"/unlock-code", map[string]any{}, &unlock)
	parts := strings.Split(unlock.Code, ".")
	if len(parts) != 3 || parts[0] != "LHUNLOCK1" {
		t.Fatalf("code format: %q", unlock.Code)
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !keys.Verify(f.pkg.InstanceKey, body, parts[2]) || !strings.Contains(string(body), `"purpose":"unlock"`) || !strings.Contains(string(body), id) {
		t.Fatalf("code not signed for the site: %s", body)
	}
	h.must("POST", "/api/sites/"+id+"/protect", map[string]any{"enabled": true}, nil)
	var res struct {
		Steps []string `json:"steps"`
	}
	h.must("POST", "/api/sites/"+id+"/uninstall", map[string]any{}, &res)
	if len(res.Steps) != 3 {
		t.Fatalf("steps: %v", res.Steps)
	}
	if status, _ := h.call("GET", "/api/sites/"+id, nil, nil); status != 404 {
		t.Fatal("site still listed after the removal")
	}
}
