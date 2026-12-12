package api_test

import (
	"encoding/base64"
	"strings"
	"testing"
)

// An action can take a file and hand one out. Lighthouse passes data formats on, under a
// harmless name, and refuses everything else in both directions.
func TestSettingsActionFiles(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.caps = []string{"inventory", "settings"}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	path := "/api/sites/" + id + "/settings/sync-demo/action"
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	// To the site.
	h.must("POST", path, map[string]any{"field": "import", "file": map[string]any{"name": `C:\\Users\\x\\Meine Daten (1).JSON`, "data": b64(`{"a":1}`)}}, nil)
	f.mu.Lock()
	last := f.managed[len(f.managed)-1]
	f.mu.Unlock()
	sent, _ := last.Args["file"].(map[string]any)
	if sent["name"] != "Meine-Daten-1-.JSON" || sent["data"] != b64(`{"a":1}`) {
		t.Fatalf("file sent to the site: %+v", last.Args["file"])
	}
	before := len(f.managed)
	for name, file := range map[string]map[string]any{
		"a program":      {"name": "tool.php", "data": b64("<?php")},
		"no extension":   {"name": "json", "data": b64("{}")},
		"hidden":         {"name": ".json", "data": b64("{}")},
		"broken content": {"name": "a.json", "data": "###"},
		"too large":      {"name": "a.json", "data": b64(strings.Repeat("x", 2<<20+1))},
	} {
		if status, body := h.call("POST", path, map[string]any{"field": "import", "file": file}, nil); status != 400 {
			t.Fatalf("%s: %d %s", name, status, body)
		}
	}
	if len(f.managed) != before {
		t.Fatal("a refused file reached the site")
	}

	// From the site.
	var res struct {
		Message string `json:"message"`
		File    struct {
			Name string `json:"name"`
			Size int    `json:"size"`
			Data string `json:"data"`
		} `json:"file"`
	}
	f.actionFile = map[string]any{"name": "../../etc/Sicherung vom 1.2..json", "size": 999, "data": b64(`{"b":2}`)}
	h.must("POST", path, map[string]any{"field": "export"}, &res)
	if res.File.Name != "Sicherung-vom-1.2..json" || res.File.Size != 7 || res.File.Data != b64(`{"b":2}`) || res.Message == "" {
		t.Fatalf("file from the site: %+v", res)
	}
	for name, file := range map[string]map[string]any{
		"a page":         {"name": "export.html", "data": b64("<script>")},
		"a double name":  {"name": "export.json.exe", "data": b64("MZ")},
		"broken content": {"name": "export.json", "data": "###"},
		"too large":      {"name": "export.json", "data": b64(strings.Repeat("x", 2<<20+1))},
		"not a file":     {"name": 5},
	} {
		f.actionFile = file
		if status, body := h.call("POST", path, map[string]any{"field": "export"}, nil); status != 422 && status != 502 {
			t.Fatalf("%s from the site: %d %s", name, status, body)
		}
	}
	_, audit := h.get("/api/audit")
	if !strings.Contains(audit, "sync-demo · import · ↑") || !strings.Contains(audit, "sync-demo · export · ↓ Sicherung-vom-1.2..json") || strings.Contains(audit, b64(`{"b":2}`)) {
		t.Fatalf("log: %s", audit)
	}

	// A site that only polls is asked as before files could travel, and takes none.
	p := newFakeSite(t)
	p.caps = []string{"inventory", "settings"}
	var created struct {
		Site struct {
			ID string `json:"id"`
		} `json:"site"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Pull", "url": p.srv.URL, "group_id": 1, "channel": "stable", "mode": "pull", "capabilities": []string{"settings"}}, &created)
	if status, _ := h.call("POST", "/api/sites/"+created.Site.ID+"/settings/sync-demo/action", map[string]any{"field": "import", "file": map[string]any{"name": "a.json", "data": b64("{}")}}, nil); status == 200 {
		t.Fatal("a file for a site that only polls was accepted")
	}
}
