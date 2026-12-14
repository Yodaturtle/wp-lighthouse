package api_test

import (
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
	"lighthouse/internal/wpvuln"
)

type securityHistory struct {
	Security struct {
		Findings []app.Finding       `json:"findings"`
		Gone     []store.GoneFinding `json:"gone"`
	} `json:"security"`
	Versions []store.VersionPeriod `json:"versions"`
}

func (h *harness) siteHistory(id string) securityHistory {
	h.t.Helper()
	var out securityHistory
	h.must("GET", "/api/sites/"+id, nil, &out)
	return out
}

// A finding that is no longer reported stays visible with the reason: the product was
// updated or removed, or the check found nothing any more.
func TestGoneFindingsKeepTheirReason(t *testing.T) {
	now := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	db := newFakeVulnDB(t)
	db.data["demo-forms"] = []map[string]any{vulnEntry("aaaaaaaaaaaa1111", "Demo Forms < 2.4.0 - Missing Authorization", "", "2.4.0", "lt", "0", "CVE-2026-11111", "high")}
	db.data["demo-gallery"] = []map[string]any{vulnEntry("dddddddddddd4444", "Demo Gallery <= 3.1.0 - SQL Injection", "", "3.1.0", "le", "1", "CVE-2026-44444", "critical")}
	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.app.WPVuln = wpvuln.New(db.srv.URL)
	h.setupAndLogin()

	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.8.0", ""
	f.plugins["demo-forms"], f.plugins["demo-gallery"] = "2.2.0", "3.1.0"
	f.wporg = map[string]string{"demo-forms": "2.4.1", "demo-gallery": ""}
	f.security = map[string]bool{"https": true, "file_editor": true}
	id := h.addSite(f, "Alpha", 1, "stable")
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": false, "keywords": "WordPress, PHP", "mail": false, "plugins": true}, nil)
	h.must("POST", "/api/settings/advisories/sync", map[string]any{}, nil)
	refresh := func(change func()) {
		t.Helper()
		f.mu.Lock()
		change()
		f.mu.Unlock()
		h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	}

	first := h.siteHistory(id)
	keys := map[string]app.Finding{}
	for _, x := range first.Security.Findings {
		keys[x.Key] = x
	}
	forms := keys["advisory:WPV-aaaaaaaaaaaa"]
	if forms.Subject != "plugin:demo-forms/demo-forms.php" || forms.SubjectVersion != "2.2.0" || keys["advisory:WPV-dddddddddddd"].Key == "" || keys["file_editor"].Key == "" || len(first.Security.Gone) != 0 {
		t.Fatalf("starting point: %+v gone=%+v", keys, first.Security.Gone)
	}
	// A decision made before the finding went is kept with it.
	h.must("POST", "/api/sites/"+id+"/security/decide", map[string]any{"key": "advisory:WPV-dddddddddddd", "decision": "accepted", "note": "bekannt"}, nil)

	// The same evaluation again notes nothing.
	refresh(func() {})
	if got := h.siteHistory(id); len(got.Security.Gone) != 0 {
		t.Fatalf("unchanged evaluation noted: %+v", got.Security.Gone)
	}

	later := now.Add(3 * time.Hour)
	h.app.SetClock(func() time.Time { return later })
	refresh(func() {
		f.plugins["demo-forms"] = "2.4.1"
		delete(f.plugins, "demo-gallery")
		f.security["file_editor"] = false
	})
	got := h.siteHistory(id)
	gone := map[string]store.GoneFinding{}
	for _, g := range got.Security.Gone {
		gone[g.Key] = g
	}
	if len(got.Security.Gone) != 3 {
		t.Fatalf("gone findings: %+v", got.Security.Gone)
	}
	if g := gone["advisory:WPV-aaaaaaaaaaaa"]; g.Reason != "DEMO-FORMS von 2.2.0 auf 2.4.1 aktualisiert" || g.Title != forms.Title || g.Severity != app.SevHigh || g.Ref != "CVE-2026-11111" ||
		g.Since != forms.Since || g.EndedAt != later.Unix() || g.URL == "" || g.Decision != "" || !g.Fixed {
		t.Fatalf("updated plugin: %+v", g)
	}
	if g := gone["advisory:WPV-dddddddddddd"]; g.Reason != "DEMO-GALLERY entfernt" || g.Decision != "accepted" {
		t.Fatalf("removed plugin: %+v", g)
	}
	if g := gone["file_editor"]; g.Reason != "Prüfung unauffällig" || g.Source != "" {
		t.Fatalf("check that passes now: %+v", g)
	}
	for _, x := range got.Security.Findings {
		if gone[x.Key].Key != "" {
			t.Fatalf("%s is listed as open and as gone", x.Key)
		}
	}

	// A coupled instance shows the history the owning instance keeps, with its reasons.
	var token struct {
		Token string `json:"token"`
	}
	h.must("POST", "/api/coupling/tokens", map[string]any{"name": "Partner", "level": 2, "sites": true}, &token)
	priv := newHarness(t)
	priv.setupAndLogin()
	priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": h.srv.URL, "token": token.Token, "group_id": 1}, nil)
	var copies []struct {
		ID string `json:"id"`
	}
	priv.must("GET", "/api/sites", nil, &copies)
	copied := map[string]store.GoneFinding{}
	for _, g := range priv.siteHistory(copies[0].ID).Security.Gone {
		copied[g.Key] = g
	}
	if len(copied) != 3 || copied["advisory:WPV-aaaaaaaaaaaa"].Reason != gone["advisory:WPV-aaaaaaaaaaaa"].Reason || copied["advisory:WPV-dddddddddddd"].Decision != "accepted" || !copied["file_editor"].Fixed {
		t.Fatalf("history of the copy: %+v", copied)
	}

	// The overview of all sites carries the same entries.
	var overview struct {
		Sites []struct {
			ID   string              `json:"id"`
			Gone []store.GoneFinding `json:"gone"`
		} `json:"sites"`
	}
	h.must("GET", "/api/security", nil, &overview)
	if len(overview.Sites) != 1 || len(overview.Sites[0].Gone) != 3 {
		t.Fatalf("overview: %+v", overview.Sites)
	}

	// A finding that comes back is open again; the earlier entry stays in the history.
	refresh(func() { f.security["file_editor"] = true })
	got = h.siteHistory(id)
	back := false
	for _, x := range got.Security.Findings {
		back = back || x.Key == "file_editor"
	}
	if !back || len(got.Security.Gone) != 3 {
		t.Fatalf("finding that came back: open=%v gone=%d", back, len(got.Security.Gone))
	}

	// The entries go with the retention period of the history, and with the site.
	h.must("PUT", "/api/settings/retention", map[string]any{"history_days": 30}, nil)
	h.app.SetClock(func() time.Time { return later.Add(31 * 24 * time.Hour) })
	h.app.EnforceRetention()
	if got = h.siteHistory(id); len(got.Security.Gone) != 0 {
		t.Fatalf("history after the retention period: %+v", got.Security.Gone)
	}
}

// WordPress, PHP and the themes of a site have a history like the plugins.
func TestVersionHistoryOfASite(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.wpVersion, f.phpVersion = "6.8.1", "8.2.20"
	start := time.Now().Unix()
	id := h.addSite(f, "Alpha", 1, "stable")
	refresh := func(change func()) {
		t.Helper()
		f.mu.Lock()
		change()
		f.mu.Unlock()
		h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	}
	byKind := func() map[string][]store.VersionPeriod {
		out := map[string][]store.VersionPeriod{}
		for _, p := range h.siteHistory(id).Versions {
			out[p.Kind] = append(out[p.Kind], p)
		}
		return out
	}

	// What the first inventory shows is the starting point, not a change.
	got := byKind()
	if wp := got["wordpress"]; len(wp) != 1 || wp[0].Version != "6.8.1" || !wp[0].Baseline || wp[0].EndedAt != 0 || wp[0].SeenAt < start || wp[0].Name != "WordPress" {
		t.Fatalf("WordPress at the start: %+v", wp)
	}
	if php, theme := got["php"], got["theme"]; len(php) != 1 || php[0].Version != "8.2.20" || len(theme) != 1 || theme[0].Slug != "base" || theme[0].Version != "1.0" || !theme[0].Baseline {
		t.Fatalf("PHP and theme at the start: %+v %+v", php, theme)
	}
	refresh(func() {})
	if got = byKind(); len(got["wordpress"])+len(got["php"])+len(got["theme"]) != 3 {
		t.Fatalf("an unchanged inventory added a period: %+v", got)
	}

	// An update closes the period of the old version and opens one for the new.
	refresh(func() { f.wpVersion, f.phpVersion, f.themeVersion = "6.8.2", "8.3.14", "1.1" })
	got = byKind()
	for kind, want := range map[string][2]string{"wordpress": {"6.8.2", "6.8.1"}, "php": {"8.3.14", "8.2.20"}, "theme": {"1.1", "1.0"}} {
		rows := got[kind]
		if len(rows) != 2 || rows[0].Version != want[0] || rows[0].Baseline || rows[0].EndedAt != 0 || rows[0].AfterAt < start ||
			rows[1].Version != want[1] || rows[1].Ended != "updated" || rows[1].EndedAt < start {
			t.Fatalf("%s after the update: %+v", kind, rows)
		}
	}

	// The plugins of the site are part of the same list.
	if rows := got["plugin"]; len(rows) == 0 || rows[0].Slug == "" || rows[0].EndedAt != 0 {
		t.Fatalf("plugins in the versions of the site: %+v", rows)
	}

	// Closed periods go after the retention period of the history, what runs stays.
	h.must("PUT", "/api/settings/retention", map[string]any{"history_days": 30}, nil)
	h.app.SetClock(func() time.Time { return time.Now().Add(31 * 24 * time.Hour) })
	h.app.EnforceRetention()
	h.app.SetClock(time.Now)
	if got = byKind(); len(got["wordpress"]) != 1 || got["wordpress"][0].Version != "6.8.2" || len(got["php"]) != 1 || len(got["theme"]) != 1 {
		t.Fatalf("history after the retention period: %+v", got)
	}

	// Somebody without the site does not see it.
	other := h.asOIDCUser("no-sites", auth.Grants{Repository: true})
	if status, _ := other.call("GET", "/api/sites/"+id, nil, nil); status != 404 && status != 403 {
		t.Fatalf("history without rights on the site: %d", status)
	}
}
