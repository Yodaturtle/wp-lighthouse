package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// A site that another Lighthouse instance manages as well: plugins that instance delivered stay
// with it, the connector belongs to the primary instance.
func TestSiteOfSeveralInstances(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.role = "0.13.0", "secondary"
	id := h.addSite(f, "Geteilte Seite", 1, "stable")
	// The own repository holds a plugin of the same name, released and newer.
	rel := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "2.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(rel[0].VersionID)+"/release", map[string]any{}, nil)
	f.mu.Lock()
	f.plugins["tool"], f.active["tool"] = "1.0.0", true
	f.plugins["lighthouse-connector"], f.active["lighthouse-connector"] = "0.1.0", true
	f.foreign = map[string]string{"tool": "1.1.0"}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	type detail struct {
		Site struct {
			UpdateCount int `json:"update_count"`
		} `json:"site"`
		Plugins []struct {
			Slug          string `json:"slug"`
			Source        string `json:"source"`
			Version       string `json:"version"`
			UpdateVersion string `json:"update_version"`
		} `json:"plugins"`
		Report map[string]any `json:"report"`
	}
	plugin := func(slug string) (string, string, string) {
		var d detail
		h.must("GET", "/api/sites/"+id, nil, &d)
		for _, p := range d.Plugins {
			if p.Slug == slug {
				return p.Source, p.Version, p.UpdateVersion
			}
		}
		return "", "", ""
	}
	if source, _, update := plugin("tool"); source != "foreign" || update != "1.1.0" {
		t.Fatalf("plugin of another instance: source=%q update=%q", source, update)
	}
	if source, _, update := plugin("lighthouse-connector"); source != "foreign" || update != "" {
		t.Fatalf("connector on a site with another primary instance: source=%q update=%q", source, update)
	}
	var d detail
	h.must("GET", "/api/sites/"+id, nil, &d)
	if d.Report["role"] != "secondary" {
		t.Fatalf("role in the report: %v", d.Report["role"])
	}

	// The own package never goes to that site, whatever the repository holds.
	if status, body := h.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": rel[0].VersionID}, nil); status != 400 || body != "INVALID" {
		t.Fatalf("own package for a plugin of another instance: %d %s", status, body)
	}
	if status, body := h.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "slug": "lighthouse-connector"}, nil); status != 400 || body != "INVALID" {
		t.Fatalf("connector update from a further instance: %d %s", status, body)
	}
	// A release in the own repository changes nothing about it.
	rel2 := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "2.1.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(rel2[0].VersionID)+"/release", map[string]any{}, nil)
	if source, _, update := plugin("tool"); source != "foreign" || update != "1.1.0" {
		t.Fatalf("after a release of the own repository: source=%q update=%q", source, update)
	}

	// The update can be started from here; the site is only told which plugin, never sent a package.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}}, &job)
	done := h.waitJob(job.ID)
	commands := []string{}
	for _, it := range done.Items {
		commands = append(commands, it.Command)
	}
	if got := strings.Join(commands, ","); strings.Contains(got, "plugin.install") || !strings.Contains(got, "plugin.update") {
		t.Fatalf("commands of the update: %s", got)
	}
	f.mu.Lock()
	updated, version := strings.Join(f.updated, ","), f.plugins["tool"]
	f.mu.Unlock()
	if updated != "tool" || version != "1.1.0" {
		t.Fatalf("after the update: updated=%q tool=%s", updated, version)
	}
	if source, v, update := plugin("tool"); source != "foreign" || v != "1.1.0" || update != "" {
		t.Fatalf("inventory after the update: source=%q version=%q update=%q", source, v, update)
	}

	// A release code of this instance would be worth nothing on the site, so none is made.
	if status, _ := h.call("POST", "/api/sites/"+id+"/unlock-code", map[string]any{}, nil); status != 400 {
		t.Fatalf("release code from a further instance: %d", status)
	}
	// Approving and removing further instances is for the primary instance.
	if status, body := h.call("POST", "/api/sites/"+id+"/instances/2/approve", map[string]any{}, nil); status == 200 || body != "PRIMARY_ONLY" {
		t.Fatalf("approval from a further instance: %d %s", status, body)
	}
}

// The primary instance sees the further instances of a site and decides about them.
func TestPrimaryInstanceApprovesOthers(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.role = "0.13.0", "primary"
	f.instances = []map[string]any{{"id": 2, "name": "Agentur", "host": "lighthouse.example.net", "approved": false, "capabilities": []string{"inventory", "updates"}}}
	id := h.addSite(f, "Hauptseite", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	var d struct {
		Report struct {
			Role      string `json:"role"`
			Instances []struct {
				ID       int    `json:"id"`
				Name     string `json:"name"`
				Approved bool   `json:"approved"`
			} `json:"instances"`
		} `json:"report"`
	}
	h.must("GET", "/api/sites/"+id, nil, &d)
	if d.Report.Role != "primary" || len(d.Report.Instances) != 1 || d.Report.Instances[0].Name != "Agentur" || d.Report.Instances[0].Approved {
		t.Fatalf("further instances in the report: %+v", d.Report)
	}
	var res struct {
		Message string `json:"message"`
	}
	h.must("POST", "/api/sites/"+id+"/instances/2/approve", map[string]any{}, &res)
	h.must("GET", "/api/sites/"+id, nil, &d)
	if !d.Report.Instances[0].Approved {
		t.Fatalf("after the approval: %+v", d.Report.Instances)
	}
	// What the further instance may do is set here, and locked against changes from there.
	h.must("PUT", "/api/sites/"+id+"/instances/2", map[string]any{"capabilities": []string{"updates", "kein-recht"}, "locked": true}, nil)
	var set struct {
		Report struct {
			Instances []struct {
				Capabilities []string `json:"capabilities"`
				Locked       bool     `json:"locked"`
			} `json:"instances"`
		} `json:"report"`
	}
	h.must("GET", "/api/sites/"+id, nil, &set)
	if got := strings.Join(set.Report.Instances[0].Capabilities, ","); got != "inventory,updates" || !set.Report.Instances[0].Locked {
		t.Fatalf("capabilities of the further instance: %q locked=%v", got, set.Report.Instances[0].Locked)
	}
	if n := len(h.auditActions("site.instance.caps")); n != 1 {
		t.Fatalf("setting the capabilities of a further instance is not recorded: %d", n)
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/instances/9/approve", map[string]any{}, nil); status == 200 {
		t.Fatal("approval of a connection that does not exist")
	}
	h.must("DELETE", "/api/sites/"+id+"/instances/2", nil, nil)
	d.Report.Instances = nil
	h.must("GET", "/api/sites/"+id, nil, &d)
	if len(d.Report.Instances) != 0 {
		t.Fatalf("after the removal: %+v", d.Report.Instances)
	}
	// Somebody who may only maintain the sites does not decide about instances.
	reader := h.asOIDCUser("wartung", auth.Grants{All: auth.LevelUpdate})
	if status, _ := reader.call("POST", "/api/sites/"+id+"/instances/2/approve", map[string]any{}, nil); status != 403 {
		t.Fatalf("approval without the right: %d", status)
	}
	if status, _ := reader.call("PUT", "/api/sites/"+id+"/instances/2", map[string]any{"capabilities": []string{"plugins"}}, nil); status != 403 {
		t.Fatalf("capabilities of a further instance without the right: %d", status)
	}
	// A connector that knows one instance only is told nothing of the kind.
	old := newFakeSite(t)
	old.connector = "0.12.0"
	oid := h.addSite(old, "Alter Connector", 1, "stable")
	if status, body := h.call("POST", "/api/sites/"+oid+"/instances/2/approve", map[string]any{}, nil); status != 400 || body != "INVALID" {
		t.Fatalf("approval with an old connector: %d %s", status, body)
	}
}

// A site that ends the connection on its side says so; Lighthouse shows that instead of failing calls.
func TestSiteSaysGoodbye(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := newPullSite(t)
	id := h.addSite(p.fakeSite, "Abschied", 1, "stable")
	if status, _ := p.message("heartbeat", "goodbye", map[string]string{"reason": "unpaired"}); status != 200 {
		t.Fatalf("goodbye: %d", status)
	}
	var d struct {
		Site struct {
			LastError string `json:"last_error"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+id, nil, &d)
	if d.Site.LastError != "Die Verbindung wurde auf der Seite getrennt." {
		t.Fatalf("state after the goodbye: %q", d.Site.LastError)
	}
	if n := len(h.auditActions("site.goodbye")); n != 1 {
		t.Fatalf("goodbye not recorded: %d", n)
	}
	if status, _ := p.message("heartbeat", "goodbye", map[string]string{"reason": "removed"}); status != 200 {
		t.Fatalf("second goodbye: %d", status)
	}
	h.must("GET", "/api/sites/"+id, nil, &d)
	if d.Site.LastError != "Der Connector wurde von der Seite entfernt." {
		t.Fatalf("state after the removal: %q", d.Site.LastError)
	}
	// Later attempts to reach the site fail; the reason stays, not its consequence.
	h.app.Store.SetSiteError(id, "Die Seite hat nicht als Connector geantwortet (HTTP 403).")
	h.must("GET", "/api/sites/"+id, nil, &d)
	if d.Site.LastError != "Der Connector wurde von der Seite entfernt." {
		t.Fatalf("goodbye replaced by a later error: %q", d.Site.LastError)
	}
	// A contact that works again clears it, and errors are recorded as usual from then on.
	h.app.Store.SetSiteError(id, "")
	h.app.Store.SetSiteError(id, "Zeitüberschreitung")
	h.must("GET", "/api/sites/"+id, nil, &d)
	if d.Site.LastError != "Zeitüberschreitung" {
		t.Fatalf("error after the site came back: %q", d.Site.LastError)
	}
}
