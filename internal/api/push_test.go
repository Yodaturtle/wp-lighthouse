package api_test

import (
	"context"
	"lighthouse/internal/lang"
	"strings"
	"testing"

	"lighthouse/internal/app"
	"lighthouse/internal/store"
)

type couplingView struct {
	Remotes []store.RemoteInstance `json:"remotes"`
}

func (h *harness) remoteView(id int64) store.RemoteInstance {
	h.t.Helper()
	var cp couplingView
	h.must("GET", "/api/coupling", nil, &cp)
	for _, r := range cp.Remotes {
		if r.ID == id {
			return r
		}
	}
	h.t.Fatalf("coupled instance %d not listed", id)
	return store.RemoteInstance{}
}

// An instance hands plugins of its own repository over to another one on its own: the ones
// chosen for that instance, as soon as a version is uploaded or released, and only as far as
// the access of the other instance accepts plugins.
func TestOwnPluginsAreHandedOver(t *testing.T) {
	target := newHarness(t) // receives
	target.setupAndLogin()
	source := newHarness(t) // uploads
	source.setupAndLogin()
	res := source.upload(map[string][]byte{"crew.zip": pluginZip("crew", "1.0.0", ""), "private.zip": pluginZip("private", "1.0.0", "")}, false)
	ids, versions := map[string]int64{}, map[string]int64{}
	for _, r := range res {
		ids[r.Slug], versions[r.Slug] = r.PluginID, r.VersionID
	}

	var trusting, careful, closed struct {
		Token string `json:"token"`
	}
	target.must("POST", "/api/coupling/tokens", map[string]any{"name": "Übernimmt die Freigabe", "sites": false, "packages": 2}, &trusting)
	other := newHarness(t)
	other.setupAndLogin()
	other.must("POST", "/api/coupling/tokens", map[string]any{"name": "Gibt selbst frei", "sites": false, "packages": 1}, &careful)
	third := newHarness(t)
	third.setupAndLogin()
	third.must("POST", "/api/coupling/tokens", map[string]any{"name": "Nimmt nichts an", "sites": false, "repo": true}, &closed)

	// What is to be handed over is chosen per instance; a selection without a plugin is none.
	base := map[string]any{"name": "Ziel", "url": target.srv.URL, "token": trusting.Token, "group_id": 1, "use_sites": false, "use_repo": false}
	if status, _ := source.call("POST", "/api/coupling/remotes", base, nil); status != 400 {
		t.Fatalf("coupling that uses nothing accepted: %d", status)
	}
	base["push_mode"] = app.PushSelected
	if status, _ := source.call("POST", "/api/coupling/remotes", base, nil); status != 400 {
		t.Fatalf("selection without a plugin accepted: %d", status)
	}
	base["push_plugin_ids"] = []int64{ids["crew"]}
	var remote struct {
		ID int64 `json:"id"`
	}
	source.must("POST", "/api/coupling/remotes", base, &remote)

	// The chosen plugin arrives, not released there because it is not released here; the other one stays.
	arrived := target.repoPlugins()
	if arrived.find("crew") == nil || arrived.find("private") != nil || arrived.find("crew").RemoteID != 0 || arrived.find("crew").LatestStable != "" {
		t.Fatalf("after coupling: %+v", arrived)
	}
	view := source.remoteView(remote.ID)
	if view.PushMode != app.PushSelected || len(view.PushPluginIDs) != 1 || view.PushNote != "" {
		t.Fatalf("stored choice: %+v", view)
	}

	// A release here is a release there, because the access says so. Nothing has to be done by hand.
	source.must("POST", "/api/repo/versions/"+itoa(versions["crew"])+"/release", map[string]any{}, nil)
	source.app.PushDue(context.Background(), false)
	if p := target.repoPlugins().find("crew"); p == nil || p.LatestStable != "1.0.0" {
		t.Fatalf("release did not arrive: %+v", p)
	}
	// A new version goes over as soon as it is uploaded.
	source.upload(map[string][]byte{"crew.zip": pluginZip("crew", "1.1.0", "")}, false)
	source.app.PushDue(context.Background(), false)
	if p := target.repoPlugins().find("crew"); p.LatestVersion != "1.1.0" || p.LatestStable != "1.0.0" || p.VersionCount != 2 {
		t.Fatalf("new version: %+v", p)
	}
	// What arrived is not sent again.
	before := len(target.auditActions("coupling.package"))
	source.app.PushDue(context.Background(), true)
	if after := len(target.auditActions("coupling.package")); after != before {
		t.Fatalf("sent again: %d -> %d", before, after)
	}

	// An access that leaves the release to the receiving instance: everything arrives unreleased.
	var second struct {
		ID int64 `json:"id"`
	}
	source.must("POST", "/api/coupling/remotes", map[string]any{"name": "Vorsichtig", "url": other.srv.URL, "token": careful.Token, "group_id": 1, "use_sites": false, "push_mode": app.PushAll}, &second)
	got := other.repoPlugins()
	if got.find("crew") == nil || got.find("private") == nil || got.find("crew").LatestStable != "" || got.find("crew").VersionCount != 2 {
		t.Fatalf("all plugins, released there by hand: %+v", got)
	}
	if got.find("lighthouse-connector") != nil && got.find("lighthouse-connector").VersionCount > 1 {
		t.Fatalf("the connector was handed over: %+v", got.find("lighthouse-connector"))
	}

	// An access that accepts nothing: nothing is sent, and the list says why.
	var none struct {
		ID int64 `json:"id"`
	}
	source.must("POST", "/api/coupling/remotes", map[string]any{"name": "Zu", "url": third.srv.URL, "token": closed.Token, "group_id": 1, "use_sites": false, "use_repo": true, "push_mode": app.PushAll}, &none)
	if note := source.remoteView(none.ID).PushNote; !strings.Contains(note, "nimmt keine Plugins an") || third.repoPlugins().find("crew") != nil {
		t.Fatalf("closed access: %q", note)
	}

	// What comes from the repository of another instance is never passed on, whatever is chosen.
	third.upload(map[string][]byte{"foreign.zip": pluginZip("foreign", "1.0.0", "")}, false)
	source.must("POST", "/api/coupling/remotes/"+itoa(none.ID)+"/sync", map[string]any{}, nil)
	foreign := source.repoPlugins().find("foreign")
	if foreign == nil || foreign.RemoteID == 0 {
		t.Fatalf("plugin of the read repository missing: %+v", source.repoPlugins())
	}
	if status, _ := source.call("PATCH", "/api/coupling/remotes/"+itoa(remote.ID), map[string]any{"push_plugin_ids": []int64{ids["crew"], foreign.ID}}, nil); status != 400 {
		t.Fatalf("foreign plugin chosen for handing over: %d", status)
	}
	source.app.PushDue(context.Background(), true)
	if other.repoPlugins().find("foreign") != nil {
		t.Fatal("a plugin of another instance was passed on")
	}

	// Switched off, nothing follows; a change that leaves the choice out keeps it.
	source.must("PATCH", "/api/coupling/remotes/"+itoa(second.ID), map[string]any{"name": "Vorsichtig 2"}, nil)
	if v := source.remoteView(second.ID); v.PushMode != app.PushAll || v.Name != "Vorsichtig 2" {
		t.Fatalf("choice lost by an unrelated change: %+v", v)
	}
	source.must("PATCH", "/api/coupling/remotes/"+itoa(remote.ID), map[string]any{"push_mode": app.PushNone, "use_repo": true}, nil)
	source.upload(map[string][]byte{"crew.zip": pluginZip("crew", "1.2.0", "")}, false)
	source.app.PushDue(context.Background(), true)
	if p := target.repoPlugins().find("crew"); p.LatestVersion != "1.1.0" {
		t.Fatalf("handed over although switched off: %+v", p)
	}
	if p := other.repoPlugins().find("crew"); p.LatestVersion != "1.2.0" {
		t.Fatalf("the instance that still receives is behind: %+v", p)
	}
}

func (h *harness) auditActions(action string) []store.AuditEntry {
	h.t.Helper()
	all, _, err := h.app.Store.AuditEntries(action, 500, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []store.AuditEntry
	for _, e := range all {
		if e.Action == action {
			e.Detail = lang.Render(e.Detail)
			out = append(out, e)
		}
	}
	return out
}

// A site whose domain name carries an umlaut can be added; the address is kept in the spelling
// used on the wire, and typing either spelling later means the same site.
func TestSiteWithInternationalDomainName(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var created struct {
		Site struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"site"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Bücher", "url": "https://bücher.example/", "group_id": 1, "channel": "stable"}, &created)
	if created.Site.URL != "https://xn--bcher-kva.example" {
		t.Fatalf("stored address: %q", created.Site.URL)
	}
	if status, body := h.call("POST", "/api/sites", map[string]any{"name": "Kaputt", "url": "https://buch laden.example/", "group_id": 1, "channel": "stable"}, nil); status != 400 {
		t.Fatalf("broken address accepted: %d %s", status, body)
	}
	h.must("PATCH", "/api/sites/"+created.Site.ID, map[string]any{"name": "Bücher am Markt", "url": "https://bücher.example", "group_id": 1, "channel": "stable"}, nil)
	var detail struct {
		Site struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+created.Site.ID, nil, &detail)
	if detail.Site.URL != "https://xn--bcher-kva.example" || detail.Site.Name != "Bücher am Markt" {
		t.Fatalf("after editing: %+v", detail.Site)
	}
}
