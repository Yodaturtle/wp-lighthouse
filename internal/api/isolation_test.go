package api_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A site that was taken over holds its own key and may say about itself whatever it likes.
// None of that may reach beyond the site: not to the repository, not to other sites, not to
// the server Lighthouse runs on.

// A site of this instance gets from the repository what is published for its channel, for the
// plugins it has: there is no release per site and plugin. What stays closed: versions that are
// not published for the channel, and plugins the site does not have.
func TestSitesGetWhatTheRepositoryPublishes(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	internal := h.upload(map[string][]byte{"crew-intern.zip": pluginZip("crew-intern", "1.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(internal[0].VersionID)+"/release", map[string]any{}, nil)
	newer := h.upload(map[string][]byte{"crew-intern.zip": pluginZip("crew-intern", "1.1.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(newer[0].VersionID)+"/release", map[string]any{}, nil)
	h.upload(map[string][]byte{"crew-intern.zip": pluginZip("crew-intern", "1.2.0", "")}, false) // not released
	other := h.upload(map[string][]byte{"other.zip": pluginZip("other", "3.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(other[0].VersionID)+"/release", map[string]any{}, nil)

	// The site came with the plugin in an old version; nobody distributed it from here.
	p := newPullSite(t)
	p.plugins["crew-intern"], p.active["crew-intern"] = "0.1.0", true
	id := h.addSite(p.fakeSite, "Übernommene Seite", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	var detail struct {
		Site struct {
			UpdateCount int `json:"update_count"`
		} `json:"site"`
		Plugins []struct {
			Slug   string `json:"slug"`
			Source string `json:"source"`
			Update string `json:"update_version"`
		} `json:"plugins"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	offered := false
	for _, pl := range detail.Plugins {
		if pl.Slug == "crew-intern" {
			offered = pl.Source == "repository" && pl.Update == "1.1.0"
		}
	}
	if !offered {
		t.Fatalf("the update of the installed plugin should be offered without further ado: %+v", detail.Plugins)
	}

	// Asking as the site, as the plugin list of WordPress does.
	claim := map[string]any{"plugins": []map[string]string{{"file": "crew-intern/crew-intern.php", "slug": "crew-intern", "version": "0.1.0"}}}
	status, answer := p.message("catalog", "catalog", claim)
	list, _ := answer["plugins"].([]any)
	if status != 200 || len(list) != 1 || list[0].(map[string]any)["version"] != "1.1.0" {
		t.Fatalf("catalog for an installed plugin: %d %v", status, answer["plugins"])
	}
	if status, _ := p.message("package", "package", map[string]string{"slug": "crew-intern", "version": "1.1.0"}); status != 200 {
		t.Fatalf("package of the published version: %d", status)
	}
	if status, _ := p.message("package", "package", map[string]string{"slug": "crew-intern", "version": "1.2.0"}); status == 200 {
		t.Fatal("a version that is not released reached a site in the stable channel")
	}
	// A plugin the site does not have is not handed out on request of the site.
	if status, _ := p.message("package", "package", map[string]string{"slug": "other", "version": "3.0.0"}); status == 200 {
		t.Fatal("package of a plugin that is not installed on the site")
	}

	// Updating from Lighthouse works right away, alone and with everything else.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}}, &job)
	if done := h.waitJob(job.ID); done.Failed != 0 || p.plugins["crew-intern"] != "1.1.0" {
		t.Fatalf("update of the installed plugin: %+v, installed %q", done.Items, p.plugins["crew-intern"])
	}
	// Nothing is recorded as a release any more.
	if n := len(h.auditActions("site.plugin_granted")); n != 0 {
		t.Fatalf("release recorded although there is none any more: %d", n)
	}
	if status, _ := h.call("PUT", "/api/sites/"+id+"/grants/crew-intern", map[string]any{}, nil); status != 404 && status != 405 {
		t.Fatalf("the release per site should be gone: %d", status)
	}
}

// A report is kept within bounds, whatever the site puts into it.
func TestReportsOfASiteAreBounded(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	id := h.addSite(f, "Seite", 1, "stable")

	long := strings.Repeat("x", 5000)
	f.plugins["riesig"], f.active["riesig"] = long, true
	f.wpVersion = "6.8\r\nX-Injected: 1" + long
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	var detail struct {
		Site struct {
			WPVersion string `json:"wp_version"`
		} `json:"site"`
		Plugins []struct {
			Slug    string `json:"slug"`
			Version string `json:"version"`
			Source  string `json:"source"`
		} `json:"plugins"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if len(detail.Site.WPVersion) > 44 || strings.ContainsAny(detail.Site.WPVersion, "\r\n") {
		t.Fatalf("version kept as reported: %q", detail.Site.WPVersion)
	}
	for _, p := range detail.Plugins {
		if len(p.Version) > 64 || (p.Source != "wporg" && p.Source != "other" && p.Source != "repository") {
			t.Fatalf("plugin kept as reported: %d characters, source %q", len(p.Version), p.Source)
		}
	}

	for i := 0; i < 2100; i++ {
		f.plugins["p"+itoa(int64(i))] = "1.0"
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil); status < 400 {
		t.Fatalf("report with thousands of plugins accepted: %d", status)
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if len(detail.Plugins) > 50 {
		t.Fatalf("%d plugins stored", len(detail.Plugins))
	}
}

// A site decides where it redirects to. Checks from outside follow only what stays with the site.
func TestChecksDoNotFollowASiteElsewhere(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var internalHits int
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { internalHits++ }))
	defer internal.Close()
	f := newFakeSite(t)
	f.redirectFrontTo = strings.Replace(internal.URL, "127.0.0.1", "localhost", 1) + "/admin/delete-everything"
	id := h.addSite(f, "Seite", 1, "stable")
	h.app.Store.SetSetting("security_probe_mode", "standard")
	h.app.CheckReachability(context.Background(), h.site(id))
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, nil)
	if internalHits != 0 {
		t.Fatalf("a redirect of the site sent Lighthouse to another host %d times", internalHits)
	}
	if s := h.site(id); s.HTTPStatus != http.StatusFound || s.HTTPState == "down" {
		t.Fatalf("the redirect itself counts as an answer: %d %s", s.HTTPStatus, s.HTTPState)
	}
}

// A site that flips a fact back and forth with every report gets one alert, not one per report.
func TestFlappingFindingsDoNotFloodTheLog(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.security = map[string]bool{"https": true}
	id := h.addSite(f, "Seite", 1, "stable")
	for i := 0; i < 6; i++ {
		f.mu.Lock()
		f.security["https"] = i%2 == 1 // a finding of the highest level comes and goes
		f.mu.Unlock()
		h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	}
	if n := len(h.auditActions("site.finding")); n != 1 {
		t.Fatalf("%d alerts for one finding that comes and goes", n)
	}
	f.mu.Lock()
	f.security["https"] = false
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if keys := h.findingKeys(id); !strings.Contains(keys, "no_https") {
		t.Fatalf("the current state is not shown: %s", keys)
	}
	if n := len(h.auditActions("site.finding")); n != 1 {
		t.Fatalf("%d alerts in the end", n)
	}
}
