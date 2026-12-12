package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// Rights and settings saved together for a site: the rights go without the switch for the
// hidden technical user, which is a setting of the site, and settings that were changed on the
// site in the meantime stop the part before the rights are touched.
func TestRightsAndSettingsTogether(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.ownFields = []any{map[string]any{"key": "hide_tech_user", "type": "bool", "value": true}, map[string]any{"key": "settings_locked", "type": "bool", "value": false}}
	f.connector = "0.45.0"
	f.caps = []string{"inventory", "updates", "settings"}
	id := h.addSite(f, "Alpha", 1, "stable")
	if h.site(id).HideTechUser {
		t.Fatal("the test expects a site this instance believes to show its technical user")
	}
	caps := append([]string{}, h.site(id).Caps...)
	run := func(hash string) (string, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "settings.apply", "site_ids": []string{id},
			"settings": map[string]any{"slug": "lighthouse-connector", "values": map[string]any{"settings_locked": true}, "hashes": map[string]string{id: hash}, "caps": map[string][]string{id: caps}}}, &job)
		if status != http.StatusOK && status != http.StatusCreated {
			t.Fatalf("job not accepted: %d", status)
		}
		done := h.waitJob(job.ID)
		return done.Items[0].Status, done.Items[0].Message
	}
	sent := func(command string) []map[string]any {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := []map[string]any{}
		for _, c := range f.managed {
			if c.Cmd == command {
				out = append(out, c.Args)
			}
		}
		return out
	}

	// The settings of the site are not what the form was opened with: nothing is changed.
	if status, message := run("stale"); status != "failed" || !strings.Contains(message, "Nichts wurde geändert") {
		t.Fatalf("stale settings: %s %s", status, message)
	}
	if len(sent("caps.set")) != 0 || len(sent("settings.set")) != 0 {
		t.Fatalf("something was changed although the settings were stale: %v %v", sent("caps.set"), sent("settings.set"))
	}

	if status, message := run("h1"); status != "ok" {
		t.Fatalf("rights and settings: %s %s", status, message)
	}
	rights := sent("caps.set")
	if len(rights) != 1 {
		t.Fatalf("caps.set: %v", rights)
	}
	if _, there := rights[0]["hide_tech_user"]; there {
		t.Fatalf("the rights carried the switch for the hidden technical user: %v", rights[0])
	}
	if len(sent("settings.set")) != 1 {
		t.Fatalf("settings.set: %v", sent("settings.set"))
	}

	// Opening the settings tells this instance what the site really has.
	h.must("GET", "/api/sites/"+id+"/settings", nil, nil)
	if !h.site(id).HideTechUser {
		t.Fatal("the instance did not learn that the site hides its technical user")
	}
	// The rights dialog of one site still sets the switch when it names it, and only then.
	h.must("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": caps}, nil)
	h.must("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": caps, "hide_tech_user": false}, nil)
	rights = sent("caps.set")
	if _, there := rights[1]["hide_tech_user"]; there || rights[2]["hide_tech_user"] != false || h.site(id).HideTechUser {
		t.Fatalf("the switch through the rights of one site: %v %v", rights[1], rights[2])
	}
}
