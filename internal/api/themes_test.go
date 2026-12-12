package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// Themes of a site are managed like its plugins: installed from WordPress.org, made the
// theme of the site, deleted. The active theme stays, and the right for plugins decides.
func TestThemesAreManaged(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.29.0", ""
	id := h.addSite(f, "Alpha", 1, "stable")
	themes := func() map[string]store.SiteTheme {
		var detail struct {
			Themes []store.SiteTheme `json:"themes"`
		}
		h.must("GET", "/api/sites/"+id, nil, &detail)
		out := map[string]store.SiteTheme{}
		for _, th := range detail.Themes {
			out[th.Slug] = th
		}
		return out
	}
	job := func(action, theme string, activate bool) (int, string, store.Job) {
		var res struct {
			ID int64 `json:"id"`
		}
		status, message := h.refusal("POST", "/api/jobs", map[string]any{"action": action, "site_ids": []string{id}, "theme": theme, "activate": activate}, &res)
		if status != 200 {
			return status, message, store.Job{}
		}
		return status, "", h.waitJob(res.ID)
	}

	// Installing: a new theme, switched on only when asked for.
	status, message, done := job("theme.install", "astra", false)
	if got := themes(); status != 200 || done.Failed != 0 || got["astra"].Version != "1.0" || got["astra"].Active || !got["base"].Active || !strings.Contains(done.Title, "Theme installieren: astra") {
		t.Fatalf("install: %d %s %+v %+v", status, message, done, got)
	}
	if status, message, _ = job("theme.install", "astra", false); status != 400 || !strings.Contains(message, "bereits installiert") {
		t.Fatalf("installed twice: %d %s", status, message)
	}
	for _, bad := range []string{"", "../evil", "Has Space", "a/b"} {
		if status, _, _ = job("theme.install", bad, false); status != 400 {
			t.Fatalf("theme name %q accepted: %d", bad, status)
		}
	}

	// Activating: an installed theme that is not the active one.
	if status, message, _ = job("theme.activate", "missing", false); status != 400 || !strings.Contains(message, "nicht installiert") {
		t.Fatalf("activated a missing theme: %d %s", status, message)
	}
	if status, message, _ = job("theme.activate", "base", false); status != 400 || !strings.Contains(message, "bereits im gewünschten Zustand") {
		t.Fatalf("activated the active theme: %d %s", status, message)
	}
	status, _, done = job("theme.activate", "astra", false)
	if got := themes(); status != 200 || done.Failed != 0 || !got["astra"].Active || got["base"].Active {
		t.Fatalf("activate: %+v %+v", done, got)
	}

	// Deleting: never the active theme.
	if status, message, _ = job("theme.delete", "astra", false); status != 400 || !strings.Contains(message, "aktive Theme") {
		t.Fatalf("deleted the active theme: %d %s", status, message)
	}
	job("theme.activate", "base", false)
	status, _, done = job("theme.delete", "astra", false)
	if got := themes(); status != 200 || done.Failed != 0 || got["astra"].Slug != "" {
		t.Fatalf("delete: %+v %+v", done, got)
	}
	f.mu.Lock()
	seq := strings.Join(f.seq, ", ")
	f.mu.Unlock()
	if seq != "theme.install astra, theme.activate astra, theme.activate base, theme.delete astra" {
		t.Fatalf("commands: %s", seq)
	}
	// Several themes deleted as one job, one part each.
	job("theme.install", "neve", false)
	job("theme.install", "kadence", false)
	var many struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "theme.delete", "site_ids": []string{id}, "themes": []string{"neve", "kadence"}}, &many)
	if done := h.waitJob(many.ID); done.OK != 2 || themes()["neve"].Slug != "" || themes()["kadence"].Slug != "" || !strings.Contains(done.Title, "2 Themes löschen") {
		t.Fatalf("several themes: %+v %+v", done, themes())
	}
	// The history of the versions follows.
	closed := false
	for _, p := range h.siteHistory(id).Versions {
		closed = closed || (p.Kind == "theme" && p.Slug == "astra" && p.Ended == "removed")
	}
	if !closed {
		t.Fatal("the removed theme is missing in the history of the site")
	}

	// Who may only update sites does not manage themes; neither does a site without the right or with an older connector.
	updater := h.asOIDCUser("updater", auth.Grants{All: auth.LevelUpdate})
	if status, _ := updater.call("POST", "/api/jobs", map[string]any{"action": "theme.install", "site_ids": []string{id}, "theme": "neve"}, nil); status != 403 {
		t.Fatalf("theme installed without the right to manage the site: %d", status)
	}
	f.mu.Lock()
	f.connector = "0.28.0"
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, message, _ = job("theme.install", "neve", false); status != 400 || !strings.Contains(message, "0.29.0") {
		t.Fatalf("theme command for an old connector: %d %s", status, message)
	}
	f.mu.Lock()
	f.connector, f.caps = "0.29.0", []string{"inventory", "updates", "login"}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, message, _ = job("theme.install", "neve", false); status != 400 || !strings.Contains(message, "erlaubt das nicht") {
		t.Fatalf("theme command without the right on the site: %d %s", status, message)
	}
}

// The release of a version can be taken back: sites on the stable channel are no longer
// offered it, and the package stays what it was.
func TestReleaseCanBeWithdrawn(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.themeUpdate = ""
	f.plugins, f.active = map[string]string{"tool": "1.0.0"}, map[string]bool{"tool": true}
	siteID := h.addSite(f, "Alpha", 1, "stable")
	versions := map[string]int64{}
	for _, r := range h.upload(map[string][]byte{"a.zip": pluginZip("tool", "1.0.0", ""), "b.zip": pluginZip("tool", "1.1.0", "")}, false) {
		versions[r.Version] = r.VersionID
		h.must("POST", "/api/repo/versions/"+itoa(r.VersionID)+"/release", map[string]any{}, nil)
	}
	h.must("POST", "/api/sites/"+siteID+"/refresh", map[string]any{}, nil)
	updates := func() int {
		var detail struct {
			Site struct {
				UpdateCount int `json:"update_count"`
			} `json:"site"`
		}
		h.must("GET", "/api/sites/"+siteID, nil, &detail)
		return detail.Site.UpdateCount
	}
	if updates() != 1 {
		t.Fatalf("the released version is not offered: %d", updates())
	}
	withdraw := func(who *harness, version string) (int, string) {
		return who.call("POST", "/api/repo/versions/"+itoa(versions[version])+"/withdraw", map[string]any{}, nil)
	}
	reader := h.asOIDCUser("reader", auth.Grants{All: auth.LevelManage})
	if status, _ := withdraw(reader, "1.1.0"); status != 403 {
		t.Fatalf("release withdrawn without the right for the repository: %d", status)
	}
	if status, code := withdraw(h, "1.1.0"); status != 200 {
		t.Fatalf("withdraw: %d %s", status, code)
	}
	if status, _ := withdraw(h, "1.1.0"); status != 400 {
		t.Fatalf("withdrawn twice: %d", status)
	}
	p := h.repoPlugins().find("tool")
	if p == nil || p.LatestStable != "1.0.0" || p.LatestVersion != "1.1.0" || updates() != 0 {
		t.Fatalf("after withdrawing: %+v updates=%d", p, updates())
	}
	var detail repoDetail
	h.must("GET", "/api/repo/plugins/"+itoa(p.ID), nil, &detail)
	for _, v := range detail.Versions {
		if v.Version == "1.1.0" && (v.Stage != "test" || v.WithdrawnAt == 0 || v.WithdrawnBy != "admin" || v.ReleasedAt == 0) {
			t.Fatalf("withdrawn version: %+v", v)
		}
	}
	if len(h.auditActions("repo.withdraw")) != 1 {
		t.Fatal("withdrawing is not in the log")
	}
	// A site on the stable channel does not get it any more.
	if status, message := h.refusal("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{siteID}, "version_id": versions["1.1.0"]}, nil); status == 200 || !strings.Contains(message, "nicht für Stabil freigegeben") {
		t.Fatalf("withdrawn version distributed to a stable site: %d %s", status, message)
	}
	// The package that was released is not replaced by another one under the same number.
	res := h.upload(map[string][]byte{"b2.zip": pluginZip("tool", "1.1.0", "// changed")}, true)
	if len(res) != 1 || res[0].OK || !strings.Contains(res[0].Message, "war bereits freigegeben") {
		t.Fatalf("a withdrawn version was replaced: %+v", res)
	}
	// Released again it is offered as before.
	h.must("POST", "/api/repo/versions/"+itoa(versions["1.1.0"])+"/release", map[string]any{}, nil)
	if p = h.repoPlugins().find("tool"); p.LatestStable != "1.1.0" || updates() != 1 {
		t.Fatalf("released again: %+v updates=%d", p, updates())
	}
}
