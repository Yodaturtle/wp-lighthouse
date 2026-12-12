package api_test

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"lighthouse/internal/app"
	"lighthouse/internal/store"
)

// Several plugins of a site are switched off, on and deleted as one job each.
func TestSeveralPluginsOfASiteAsOneJob(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	site := newFakeSite(t)
	site.plugins["one"], site.plugins["two"] = "1.0", "1.0"
	site.active["one"], site.active["two"] = true, false
	id := h.addSite(site, "Alpha", 1, "test")
	var created struct {
		ID      int64    `json:"id"`
		Skipped []string `json:"skipped"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.deactivate", "site_ids": []string{id}, "files": []string{"hello/hello.php", "one/one.php", "two/two.php"}}, &created)
	job := h.waitJob(created.ID)
	steps, reports := 0, 0
	for _, it := range job.Items {
		if it.Command == "plugin.deactivate" {
			steps++
		}
		if it.Command == "final.report" {
			reports++
		}
	}
	// "two" is off already: it is named and left out, the others are two steps of one job.
	if steps != 2 || reports != 1 || job.Failed != 0 || len(created.Skipped) != 1 || !strings.HasPrefix(created.Skipped[0], "two") || job.Kind != "plugin.deactivate" || !strings.Contains(job.Title, "3 Plugins deaktivieren") {
		t.Fatalf("deactivate: steps=%d reports=%d skipped=%v job=%+v", steps, reports, created.Skipped, job)
	}
	if site.active["hello"] || site.active["one"] {
		t.Fatalf("still active: %v", site.active)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.delete", "site_ids": []string{id}, "files": []string{"one/one.php", "two/two.php"}}, &created)
	job = h.waitJob(created.ID)
	if _, left := site.plugins["one"]; left || len(site.plugins) != 1 || !strings.Contains(job.Title, "2 Plugins löschen") {
		t.Fatalf("delete: %v %s", site.plugins, job.Title)
	}
	// One file is the job it always was.
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.activate", "site_ids": []string{id}, "files": []string{"hello/hello.php"}}, &created)
	if job = h.waitJob(created.ID); !strings.Contains(job.Title, "Plugin aktivieren") || !site.active["hello"] {
		t.Fatalf("single: %s %v", job.Title, site.active)
	}
}

// A bundle names plugins of the repository and of WordPress.org; pushing it installs each
// plugin as a step of its own and leaves alone what a site has already.
func TestBundles(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	a, b := newFakeSite(t), newFakeSite(t)
	a.connector, b.connector = "0.39.0", "0.38.0"
	aID := h.addSite(a, "Alpha", 1, "test")
	bID := h.addSite(b, "Beta", 1, "test")
	h.upload(map[string][]byte{"one-1.zip": pluginZip("one", "1.0.0", ""), "two.zip": pluginZip("two", "1.0.0", "")}, false)
	h.upload(map[string][]byte{"one-2.zip": pluginZip("one", "2.0.0", "")}, false)

	var bundle store.Bundle
	items := []map[string]any{{"source": "repo", "slug": "one", "version": "1.0.0"}, {"source": "repo", "slug": "two"}, {"source": "wporg", "slug": "demo-filter", "name": "Demo Filter", "version": "5.3"}}
	h.must("POST", "/api/bundles", map[string]any{"name": "Grundausstattung", "note": "für neue Seiten", "items": items}, &bundle)
	if bundle.ID == 0 || len(bundle.Items) != 3 || bundle.Items[0].Name != "ONE" || bundle.Items[0].Version != "1.0.0" || bundle.Items[2].Source != "wporg" {
		t.Fatalf("bundle: %+v", bundle)
	}
	for name, body := range map[string]map[string]any{
		"same name":       {"name": "grundausstattung", "items": items},
		"no name":         {"name": " ", "items": items},
		"no plugins":      {"name": "Leer", "items": []any{}},
		"unknown plugin":  {"name": "X", "items": []map[string]any{{"source": "repo", "slug": "nope"}}},
		"unknown version": {"name": "X", "items": []map[string]any{{"source": "repo", "slug": "one", "version": "9.9.9"}}},
		"twice":           {"name": "X", "items": []map[string]any{{"source": "repo", "slug": "one"}, {"source": "wporg", "slug": "one"}}},
		"other source":    {"name": "X", "items": []map[string]any{{"source": "https://example.org/x.zip", "slug": "one"}}},
		"bad slug":        {"name": "X", "items": []map[string]any{{"source": "wporg", "slug": "../x"}}},
	} {
		if status, _ := h.call("POST", "/api/bundles", body, nil); status != http.StatusBadRequest && status != http.StatusConflict {
			t.Fatalf("%s: %d", name, status)
		}
	}

	var refresh struct {
		ID int64 `json:"id"`
	}
	b.mu.Lock()
	b.plugins["two"] = "0.5.0"
	b.mu.Unlock()
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{aID, bID}}, &refresh)
	h.waitJob(refresh.ID)

	var created struct {
		ID      int64    `json:"id"`
		Skipped []string `json:"skipped"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugins.install", "bundle_id": bundle.ID, "site_ids": []string{aID, bID}, "activate": true}, &created)
	job := h.waitJob(created.ID)
	var steps []string
	for _, it := range job.Items {
		if it.Command == "plugin.install" {
			steps = append(steps, it.SiteName+":"+it.Label)
		}
	}
	// Alpha gets all three, each as its own step. Beta has "two" (in an older version: left alone)
	// and a connector that cannot install a named version from WordPress.org.
	want := "Alpha:one 1.0.0|Beta:one 1.0.0|Alpha:two 1.0.0|Alpha:demo-filter 5.3"
	if strings.Join(steps, "|") != want || job.Failed != 0 || len(created.Skipped) != 2 || !strings.Contains(job.Title, "Bundle „Grundausstattung“ installieren") {
		t.Fatalf("push: %v\nskipped=%v\ntitle=%s", steps, created.Skipped, job.Title)
	}
	if a.plugins["one"] != "1.0.0" || a.plugins["two"] != "1.0.0" || a.plugins["demo-filter"] != "5.3" || b.plugins["one"] != "1.0.0" || b.plugins["two"] != "0.5.0" {
		t.Fatalf("installed: %v %v", a.plugins, b.plugins)
	}
	// The bundle grows; pushing it again installs only what is new.
	h.upload(map[string][]byte{"three.zip": pluginZip("three", "1.0.0", "")}, false)
	h.must("PUT", "/api/bundles/"+itoa(bundle.ID), map[string]any{"name": "Grundausstattung", "items": append(items[:2:2], map[string]any{"source": "repo", "slug": "three"})}, &bundle)
	if len(bundle.Items) != 3 || bundle.UpdatedBy == "" {
		t.Fatalf("changed: %+v", bundle)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugins.install", "bundle_id": bundle.ID, "site_ids": []string{aID}}, &created)
	job = h.waitJob(created.ID)
	installs := 0
	for _, it := range job.Items {
		if it.Command == "plugin.install" {
			installs++
		}
	}
	if installs != 1 || a.plugins["three"] != "1.0.0" || a.plugins["one"] != "1.0.0" || len(created.Skipped) != 2 {
		t.Fatalf("again: installs=%d %v skipped=%v", installs, a.plugins, created.Skipped)
	}
	var list []store.Bundle
	h.must("GET", "/api/bundles", nil, &list)
	if len(list) != 1 || len(list[0].Items) != 3 {
		t.Fatalf("list: %+v", list)
	}
	h.must("DELETE", "/api/bundles/"+itoa(bundle.ID), nil, nil)
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "plugins.install", "bundle_id": bundle.ID, "site_ids": []string{aID}}, nil); status != http.StatusNotFound {
		t.Fatalf("deleted bundle: %d", status)
	}
}

// A plugin can come from an address: Lighthouse loads the package itself, keeps it in the
// repository and later asks the server whether the file changed before loading it again.
func TestPluginSources(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var current atomic.Value
	current.Store(pluginZip("ext", "1.0.0", ""))
	var gets, heads atomic.Int32
	var silent atomic.Bool
	etag := func() string { return fmt.Sprintf(`"%x"`, sha256.Sum256(current.Load().([]byte)))[:14] + `"` }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dl/latest.zip" {
			http.NotFound(w, r)
			return
		}
		if !silent.Load() {
			w.Header().Set("ETag", etag())
		}
		if r.Method == http.MethodHead {
			heads.Add(1)
			if silent.Load() {
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return
		}
		gets.Add(1)
		w.Write(current.Load().([]byte))
	}))
	defer srv.Close()
	address := srv.URL + "/dl/latest.zip"

	for _, bad := range []string{"ftp://example.org/x.zip", "https://user:pw@example.org/x.zip", "nonsense", srv.URL + "/missing.zip"} {
		if status, _ := h.call("POST", "/api/repo/sources", map[string]any{"url": bad}, nil); status != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, status)
		}
	}
	var res app.UploadResult
	h.must("POST", "/api/repo/sources", map[string]any{"url": address}, &res)
	if !res.OK || res.Slug != "ext" || res.Version != "1.0.0" || !res.NewPlugin {
		t.Fatalf("added: %+v", res)
	}
	plugin := "/api/repo/plugins/" + itoa(res.PluginID)
	var detail struct {
		Source   *store.PluginSource   `json:"source"`
		Versions []store.PluginVersion `json:"versions"`
	}
	h.must("GET", plugin, nil, &detail)
	if detail.Source == nil || detail.Source.URL != address || detail.Source.Auto || detail.Source.LimitMB != 50 || len(detail.Versions) != 1 {
		t.Fatalf("source: %+v", detail)
	}
	// Nothing changed: the server says so and the file is not loaded.
	var check app.SourceResult
	before := gets.Load()
	h.must("POST", plugin+"/source/check", nil, &check)
	if check.Changed || gets.Load() != before || heads.Load() == 0 || check.Source.State != "" {
		t.Fatalf("unchanged: %+v gets=%d", check, gets.Load()-before)
	}
	// A new version at the same address is stored, released nowhere.
	current.Store(pluginZip("ext", "1.1.0", ""))
	h.must("POST", plugin+"/source/check", nil, &check)
	h.must("GET", plugin, nil, &detail)
	if !check.Changed || check.Version != "1.1.0" || len(detail.Versions) != 2 || detail.Versions[0].Stage != "test" {
		t.Fatalf("new version: %+v %+v", check, detail.Versions)
	}
	// Another plugin at the address is refused and named.
	current.Store(pluginZip("other", "1.0.0", ""))
	h.must("POST", plugin+"/source/check", nil, &check)
	if check.Changed || check.Source.State != "failed" || check.Message == "" {
		t.Fatalf("other plugin: %+v", check)
	}
	current.Store(pluginZip("ext", "1.2.0", ""))

	// The look that runs on its own: a server that does not say whether the file changed is
	// only asked for the file up to the limit of the source.
	silent.Store(true)
	stored, _ := h.app.Store.Plugin(res.PluginID)
	src, _ := h.app.Store.PluginSource(res.PluginID)
	src.LimitMB = 1
	h.app.Store.SaveSource(src)
	big := make([]byte, 2<<20)
	keep := current.Load()
	current.Store(big)
	regular, err := h.app.CheckSource(t.Context(), stored, "test", true)
	if err != nil || regular.Source.State != "check" || regular.Changed {
		t.Fatalf("over the limit: %+v %v", regular, err)
	}
	current.Store(keep)
	regular, err = h.app.CheckSource(t.Context(), stored, "test", true)
	if err != nil || !regular.Changed || regular.Version != "1.2.0" || regular.Source.State != "" {
		t.Fatalf("under the limit: %+v %v", regular, err)
	}
	silent.Store(false)

	// Settings of the source; a new address is loaded at once and has to hold this plugin.
	h.must("PUT", plugin+"/source", map[string]any{"url": address, "auto": true, "limit_mb": 20}, &check)
	if !check.Source.Auto || check.Source.LimitMB != 20 {
		t.Fatalf("settings: %+v", check)
	}
	if status, _ := h.call("PUT", plugin+"/source", map[string]any{"url": address, "limit_mb": 100000}, nil); status != http.StatusBadRequest {
		t.Fatalf("limit: %d", status)
	}
	h.must("DELETE", plugin+"/source", nil, nil)
	detail.Source = nil
	h.must("GET", plugin, nil, &detail)
	if detail.Source != nil || len(detail.Versions) != 3 {
		t.Fatalf("removed: %+v", detail)
	}
	// The same package again only attaches the address.
	var again app.UploadResult
	h.must("POST", "/api/repo/sources", map[string]any{"url": address}, &again)
	detail.Source = nil
	h.must("GET", plugin, nil, &detail)
	if !again.OK || again.NewPlugin || detail.Source == nil || len(detail.Versions) != 3 {
		t.Fatalf("attached: %+v %+v", again, detail.Source)
	}
}
