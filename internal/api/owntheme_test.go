package api_test

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

func themeZip(slug, version, template string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(slug + "/style.css")
	fmt.Fprintf(w, "/*\nTheme Name: %s\nVersion: %s\nAuthor: Example\nDescription: Test theme\n", strings.ToUpper(slug), version)
	if template != "" {
		fmt.Fprintf(w, "Template: %s\n", template)
	}
	fmt.Fprint(w, "*/\n")
	i, _ := zw.Create(slug + "/index.php")
	fmt.Fprint(i, "<?php\n")
	zw.Close()
	return buf.Bytes()
}

// Themes of the own repository: recognised by their style.css, signed as themes, installed
// and updated on the sites like plugins, but never switched on by an installation.
func TestOwnThemesInTheRepository(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.30.0", ""
	siteID := h.addSite(f, "Alpha", 1, "stable")
	upload := func(name string, data []byte) (ok bool, kind, message string, versionID, pluginID int64) {
		res := h.upload(map[string][]byte{name: data}, false)
		if len(res) != 1 {
			t.Fatalf("upload results: %+v", res)
		}
		return res[0].OK, res[0].Kind, res[0].Message, res[0].VersionID, res[0].PluginID
	}

	ok, kind, message, v1, id := upload("demodesign.zip", themeZip("demodesign", "1.0.0", ""))
	if !ok || kind != "theme" {
		t.Fatalf("theme upload: %v %s %s", ok, kind, message)
	}
	p := h.repoPlugins().find("demodesign")
	if p == nil || p.Kind != store.KindTheme || p.Name != "DEMODESIGN" || p.InstallCount != 0 {
		t.Fatalf("theme in the list: %+v", p)
	}
	// A slug is a plugin or a theme, never both; a child theme names its parent.
	if ok, _, message, _, _ = upload("clash.zip", pluginZip("demodesign", "2.0.0", "")); ok || !strings.Contains(message, "anderer Art") {
		t.Fatalf("plugin under the slug of a theme: %v %s", ok, message)
	}
	if ok, _, message, _, _ = upload("child.zip", themeZip("kind", "1.0.0", "../eltern")); ok {
		t.Fatalf("child theme with a bad parent accepted: %s", message)
	}
	if status, _ := h.call("PUT", "/api/repo/plugins/"+itoa(id)+"/successor", map[string]any{"successor_id": 0}, nil); status != 200 {
		t.Fatalf("clearing the successor of a theme: %d", status)
	}

	// Distributing on the stable channel needs the release; the site checks the theme signature.
	if status, message := h.refusal("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{siteID}, "version_id": v1, "activate": true}, nil); status == 200 || !strings.Contains(message, "nicht für Stabil freigegeben") {
		t.Fatalf("unreleased theme distributed: %d %s", status, message)
	}
	h.must("POST", "/api/repo/versions/"+itoa(v1)+"/release", map[string]any{}, nil)
	var res struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{siteID}, "version_id": v1, "activate": true}, &res)
	if job := h.waitJob(res.ID); job.Failed != 0 {
		t.Fatalf("theme job: %+v", job.Items)
	}
	f.mu.Lock()
	installed, active, seq := f.themes["demodesign"], f.activeTheme, strings.Join(f.seq, ",")
	f.mu.Unlock()
	if installed != "1.0.0" || active != "" || seq != "theme.install demodesign" {
		t.Fatalf("on the site: %q active=%q seq=%s", installed, active, seq)
	}
	siteTheme := func() store.SiteTheme {
		var d struct {
			Themes []store.SiteTheme `json:"themes"`
		}
		h.must("GET", "/api/sites/"+siteID, nil, &d)
		for _, th := range d.Themes {
			if th.Slug == "demodesign" {
				return th
			}
		}
		return store.SiteTheme{}
	}
	if th := siteTheme(); th.Source != "repository" || th.Version != "1.0.0" || th.UpdateVersion != "" {
		t.Fatalf("theme in the inventory: %+v", th)
	}
	if p = h.repoPlugins().find("demodesign"); p.InstallCount != 1 {
		t.Fatalf("installations of the theme: %d", p.InstallCount)
	}
	var detail struct {
		Installs []struct {
			SiteID  string `json:"site_id"`
			Version string `json:"version"`
		} `json:"installs"`
	}
	h.must("GET", "/api/repo/plugins/"+itoa(id), nil, &detail)
	if len(detail.Installs) != 1 || detail.Installs[0].Version != "1.0.0" {
		t.Fatalf("installations in the view: %+v", detail.Installs)
	}

	// A new release is an update of the theme; "update the theme" installs the package from here.
	_, _, _, v2, _ := upload("demodesign-2.zip", themeZip("demodesign", "1.1.0", ""))
	if th := siteTheme(); th.UpdateVersion != "" {
		t.Fatalf("an unreleased version is offered to a stable site: %+v", th)
	}
	h.must("POST", "/api/repo/versions/"+itoa(v2)+"/release", map[string]any{}, nil)
	if th := siteTheme(); th.UpdateVersion != "1.1.0" {
		t.Fatalf("update of the theme: %+v", th)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "theme.update", "site_ids": []string{siteID}, "theme": "demodesign"}, &res)
	if job := h.waitJob(res.ID); job.Failed != 0 {
		t.Fatalf("theme update job: %+v", job.Items)
	}
	if th := siteTheme(); th.Version != "1.1.0" || th.UpdateVersion != "" {
		t.Fatalf("after the update: %+v", th)
	}
	// The history of the theme follows the inventories.
	var periods []struct {
		Version string `json:"version"`
		Ended   string `json:"ended"`
	}
	h.must("GET", "/api/plugins/demodesign/history", nil, &periods)
	if len(periods) != 2 || periods[0].Version != "1.1.0" || periods[1].Ended != "updated" {
		t.Fatalf("history of the theme: %+v", periods)
	}

	// An older connector gets no theme.
	old := newFakeSite(t)
	old.connector, old.themeUpdate = "0.29.0", ""
	oldID := h.addSite(old, "Alt", 1, "stable")
	if status, message := h.refusal("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{oldID}, "slug": "demodesign"}, nil); status == 200 || !strings.Contains(message, "0.30.0") {
		t.Fatalf("theme for an old connector: %d %s", status, message)
	}
	// Installing anew needs the right to manage the site.
	updater := h.asOIDCUser("updater", auth.Grants{All: auth.LevelUpdate})
	other := newFakeSite(t)
	other.connector, other.themeUpdate = "0.30.0", ""
	otherID := h.addSite(other, "Neu", 1, "stable")
	if status, _ := updater.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{otherID}, "slug": "demodesign"}, nil); status != 403 {
		t.Fatalf("theme installed without the right to manage: %d", status)
	}

	// Only an instance that asks for themes gets them offered through the coupling.
	var tok struct {
		Token string `json:"token"`
	}
	h.must("POST", "/api/coupling/tokens", map[string]any{"name": "Repository", "sites": false, "repo": true, "level": 3, "login": true}, &tok)
	if _, list := h.bearer("GET", "/api/remote/v1/repository", tok.Token, ""); strings.Contains(list, "demodesign") {
		t.Fatal("a theme was offered to an instance that knows only plugins")
	}
	if _, list := h.bearer("GET", "/api/remote/v1/repository?themes=1", tok.Token, ""); !strings.Contains(list, `"kind":"theme"`) || !strings.Contains(list, "demodesign") {
		t.Fatalf("themes for a new instance: %s", list)
	}
}

// The header "Lighthouse Replaces" notes the uploaded plugin as successor of the plugins it names.
func TestSuccessorFromTheHeader(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.upload(map[string][]byte{"old.zip": pluginZip("oldone", "1.0.0", ""), "taken.zip": pluginZip("taken", "1.0.0", ""), "first.zip": pluginZip("first", "1.0.0", "")}, false)
	takenID := h.repoPlugins().find("taken").ID
	h.must("PUT", "/api/repo/plugins/"+itoa(takenID)+"/successor", map[string]any{"successor_id": h.repoPlugins().find("first").ID}, nil)
	zipWith := func(slug, version, header string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, _ := zw.Create(slug + "/" + slug + ".php")
		fmt.Fprintf(w, "<?php\n/*\nPlugin Name: %s\nVersion: %s\nLighthouse Replaces: %s\n*/\n", strings.ToUpper(slug), version, header)
		zw.Close()
		return buf.Bytes()
	}
	res := h.upload(map[string][]byte{"new.zip": zipWith("newone", "1.0.0", "oldone, taken, missing, newone")}, false)
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("upload: %+v", res)
	}
	notes := strings.Join(res[0].Notes, " | ")
	list := h.repoPlugins()
	if o := list.find("oldone"); o.SuccessorSlug != "newone" || o.SuccessorBy != "admin" {
		t.Fatalf("successor from the header: %+v", o)
	}
	if o := list.find("taken"); o.SuccessorSlug != "first" {
		t.Fatalf("an existing successor was replaced: %+v", o)
	}
	if !strings.Contains(notes, "als Nachfolger eingetragen") || !strings.Contains(notes, "bleibt dabei") || !strings.Contains(notes, "„missing“ liegt nicht") || strings.Count(notes, "|") != 2 {
		t.Fatalf("notes: %s", notes)
	}
}

// A plugin on a site of a coupled instance is replaced by that instance, with its own successor.
func TestReplaceOnACoupledInstance(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.29.0", ""
	f.plugins, f.active = map[string]string{"oldtool": "1.0.0"}, map[string]bool{"oldtool": true}
	ownSite := owner.addSite(f, "Partnerseite", 1, "stable")
	ids := map[string]int64{}
	for _, r := range owner.upload(map[string][]byte{"old.zip": pluginZip("oldtool", "1.0.0", ""), "new.zip": pluginZip("newtool", "2.0.0", "")}, false) {
		ids[r.Slug] = r.PluginID
		owner.must("POST", "/api/repo/versions/"+itoa(r.VersionID)+"/release", map[string]any{}, nil)
	}
	owner.must("PUT", "/api/repo/plugins/"+itoa(ids["oldtool"])+"/successor", map[string]any{"successor_id": ids["newtool"]}, nil)
	// The overview counts where replaced plugins still run; the site names their successor.
	var dash struct {
		Superseded int `json:"superseded"`
	}
	owner.must("GET", "/api/dashboard", nil, &dash)
	var detail struct {
		Repository map[string]struct {
			ID            int64  `json:"id"`
			Kind          string `json:"kind"`
			SuccessorID   int64  `json:"successor_id"`
			SuccessorName string `json:"successor_name"`
		} `json:"repository"`
	}
	owner.must("GET", "/api/sites/"+ownSite, nil, &detail)
	if e := detail.Repository["oldtool"]; dash.Superseded != 1 || e.SuccessorID != ids["newtool"] || e.SuccessorName != "NEWTOOL" || e.Kind != "plugin" {
		t.Fatalf("replaced plugin on the site: %d %+v", dash.Superseded, detail.Repository)
	}
	var tok struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 3, "login": true, "group_ids": []int64{1}}, &tok)

	couple := func(version string) (*harness, string) {
		owner.app.Version = version
		priv := newHarness(t)
		priv.setupAndLogin()
		priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": tok.Token, "group_id": 1}, nil)
		var list []listedSite
		priv.must("GET", "/api/sites", nil, &list)
		for _, s := range list {
			if s.RemoteID != 0 {
				return priv, s.ID
			}
		}
		t.Fatal("no site of the coupled instance")
		return nil, ""
	}
	replace := map[string]any{"action": "plugin.replace", "slug": "oldtool", "delete_old": true}

	old, oldSite := couple("0.43.0")
	replace["site_ids"] = []string{oldSite}
	if status, message := old.refusal("POST", "/api/jobs", replace, nil); status == 200 || !strings.Contains(message, "0.44.0") {
		t.Fatalf("replaced through an instance that cannot: %d %s", status, message)
	}

	priv, siteID := couple("0.45.0")
	replace["site_ids"] = []string{siteID}
	var res struct {
		ID int64 `json:"id"`
	}
	priv.must("POST", "/api/jobs", replace, &res)
	if job := priv.waitJob(res.ID); job.Failed != 0 {
		t.Fatalf("remote replace: %+v", job.Items)
	}
	f.mu.Lock()
	seq := strings.Join(f.seq, ", ")
	_, oldLeft := f.plugins["oldtool"]
	f.mu.Unlock()
	if seq != "plugin.install newtool, plugin.deactivate oldtool, plugin.activate newtool, plugin.delete oldtool" || oldLeft {
		t.Fatalf("steps on the site: %s (old left: %v)", seq, oldLeft)
	}
}
