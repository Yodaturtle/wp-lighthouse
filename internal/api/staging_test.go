package api_test

import (
	"strings"
	"testing"
)

func TestStagingCopies(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.17.0"
	f.caps = []string{"inventory", "updates", "staging"}
	id := h.addSite(f, "Alpha", 1, "stable")
	start := func(body map[string]any) (int, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		status, code := h.call("POST", "/api/jobs", body, &job)
		if status != 200 {
			return status, code
		}
		done := h.waitJob(job.ID)
		if len(done.Items) == 0 {
			return status, "no items"
		}
		return status, done.Items[0].Status + ": " + done.Items[0].Message
	}
	staging := func() map[string]any {
		var out struct {
			Report map[string]any `json:"report"`
		}
		h.must("GET", "/api/sites/"+id, nil, &out)
		s, _ := out.Report["staging"].(map[string]any)
		cur, _ := s["current"].(map[string]any)
		return cur
	}

	// Lighthouse checks the place first; the connector checks the folder and the address.
	for _, bad := range []map[string]any{{"mode": "subdir", "name": "../x"}, {"mode": "subdir", "name": "wp-admin"}, {"mode": "path", "dir": "relativ", "url": "https://s.test"}, {"mode": "path", "dir": "/srv/a/../b", "url": "https://s.test"}, {"mode": "path", "dir": "/srv/s", "url": "ftp://s.test"}, {"mode": "elsewhere"}} {
		if status, _ := start(map[string]any{"action": "staging.create", "site_ids": []string{id}, "staging": bad}); status != 400 {
			t.Errorf("%v accepted: %d", bad, status)
		}
	}
	// The copy is built in steps until it is ready; the site then reports it.
	status, result := start(map[string]any{"action": "staging.create", "site_ids": []string{id}, "staging": map[string]any{"mode": "subdir", "name": "Staging"}})
	if status != 200 || result != "ok: Staging-Kopie bereit" || f.stagingSteps != 3 || f.stagingArgs["name"] != "staging" || f.stagingArgs["mode"] != "subdir" {
		t.Fatalf("create: %d %s, %d steps, %v", status, result, f.stagingSteps, f.stagingArgs)
	}
	if cur := staging(); cur == nil || cur["status"] != "ready" {
		t.Fatalf("report after the copy: %v", cur)
	}
	// Rebuilding removes the old copy first.
	f.stagingSteps = 0
	status, result = start(map[string]any{"action": "staging.create", "site_ids": []string{id}, "staging": map[string]any{"mode": "subdir", "name": "staging", "rebuild": true}})
	if status != 200 || result != "ok: Staging-Kopie bereit" || f.stagingSteps != 4 {
		t.Fatalf("rebuild: %d %s, %d steps", status, result, f.stagingSteps)
	}
	// A failure of the site ends the job with its message.
	f.stagingFailAt = 2
	status, result = start(map[string]any{"action": "staging.create", "site_ids": []string{id}, "staging": map[string]any{"mode": "path", "dir": "/srv/stage", "url": "https://stage.test/"}})
	if status != 200 || result != "failed: Es gibt bereits eine Staging-Kopie." {
		t.Fatalf("second copy: %d %s", status, result)
	}
	status, result = start(map[string]any{"action": "staging.delete", "site_ids": []string{id}})
	if status != 200 || result != "ok: Staging-Kopie gelöscht." || staging() != nil {
		t.Fatalf("delete: %d %s %v", status, result, staging())
	}
	status, result = start(map[string]any{"action": "staging.create", "site_ids": []string{id}, "staging": map[string]any{"mode": "path", "dir": "/srv/stage/", "url": "https://stage.test/"}})
	if status != 200 || result != "failed: Die Datei x ließ sich nicht kopieren." || f.stagingArgs["dir"] != "/srv/stage" || f.stagingArgs["url"] != "https://stage.test" {
		t.Fatalf("failing copy: %d %s %v", status, result, f.stagingArgs)
	}

	// Without the capability, with an old connector or in pull mode nothing is planned.
	f.caps = []string{"inventory", "updates"}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "staging.delete", "site_ids": []string{id}}, nil); status != 400 {
		t.Fatalf("without the capability: %d", status)
	}
	f.caps, f.connector = []string{"inventory", "staging"}, "0.16.0"
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "staging.delete", "site_ids": []string{id}}, nil); status != 400 {
		t.Fatalf("old connector: %d", status)
	}
}

// A copy goes back to its site only after a backup of the site; the connector does the rest in steps.
func TestStagingPublish(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "1.7.0"
	f.caps = []string{"inventory", "updates", "staging"}
	f.inc = &fakeIncremental{
		tables: []fakeTable{{"#head", "-- head\n\n", ""}, {"wp_options", "-- wp_options\nDROP TABLE IF EXISTS `wp_options`;\nCREATE TABLE `wp_options` (a int);\n\n", "c1"}, {"#tail", "SET FOREIGN_KEY_CHECKS=1;\n", ""}},
		files:  []fakeFile{{"index.php", "<?php // index\n", 100, 0o644}},
	}
	id := h.addSite(f, "Alpha", 1, "stable")
	run := func(body map[string]any) (int, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		status, code := h.call("POST", "/api/jobs", body, &job)
		if status != 200 {
			return status, code
		}
		done := h.waitJob(job.ID)
		return status, done.Items[0].Status + ": " + done.Items[0].Message
	}
	publish := map[string]any{"action": "staging.publish", "site_ids": []string{id}, "staging": map[string]any{"scope": "all"}}
	if status, _ := run(publish); status != 400 {
		t.Fatalf("published without a copy: %d", status)
	}
	if status, _ := run(map[string]any{"action": "staging.create", "site_ids": []string{id}, "staging": map[string]any{"mode": "subdir", "name": "staging"}}); status != 200 {
		t.Fatalf("copy: %d", status)
	}
	if status, _ := run(map[string]any{"action": "staging.publish", "site_ids": []string{id}, "staging": map[string]any{"scope": "everything"}}); status != 400 {
		t.Fatalf("unknown scope accepted: %d", status)
	}
	if status, _ := run(publish); status != 400 {
		t.Fatalf("published without the right to back up: %d", status)
	}
	f.mu.Lock()
	f.caps = append(f.caps, "backup")
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	status, result := run(publish)
	var backups []struct {
		Status string `json:"status"`
	}
	h.must("GET", "/api/sites/"+id+"/backups", nil, &backups)
	if status != 200 || result != "ok: Die Kopie wurde auf die Seite übertragen." || f.stagingArgs["scope"] != "all" || len(backups) != 1 || backups[0].Status != "ok" {
		t.Fatalf("publish: %d %s %v %+v", status, result, f.stagingArgs, backups)
	}
	// A failed backup stops the transfer before anything reaches the site.
	f.mu.Lock()
	f.inc = nil
	f.backupParts = [][]byte{[]byte("kein zip")}
	f.backupKinds = []string{"db"}
	f.stagingArgs = nil
	f.mu.Unlock()
	status, result = run(map[string]any{"action": "staging.publish", "site_ids": []string{id}, "staging": map[string]any{"scope": "files"}})
	if status != 200 || !strings.HasPrefix(result, "failed: Sicherung vor dem Übertragen fehlgeschlagen") || f.stagingArgs != nil {
		t.Fatalf("publish after a failed backup: %d %s %v", status, result, f.stagingArgs)
	}
}
