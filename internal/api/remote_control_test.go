package api_test

import (
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// Lighthouse decides what it may do on a site; the site can keep that decision to itself.
func TestCapabilitiesAreSetFromLighthouse(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.12.0"
	id := h.addSite(f, "Seite", 1, "stable")

	var detail struct {
		Site struct {
			Caps          []string `json:"caps"`
			RequestedCaps []string `json:"requested_caps"`
			HideTechUser  bool     `json:"hide_tech_user"`
		} `json:"site"`
		Report struct {
			CapsLocked bool `json:"caps_locked"`
		} `json:"report"`
	}
	h.must("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": []string{"updates", "content", "users", "embed", "unknown"}, "hide_tech_user": true}, nil)
	h.must("GET", "/api/sites/"+id, nil, &detail)
	want := "inventory,updates,content,users,embed"
	if got := strings.Join(detail.Site.Caps, ","); got != want {
		t.Fatalf("capabilities on the site: %s", got)
	}
	if got := strings.Join(detail.Site.RequestedCaps, ","); got != want || !detail.Site.HideTechUser {
		t.Fatalf("remembered: %s hidden=%v", got, detail.Site.HideTechUser)
	}
	last := f.managed[len(f.managed)-1]
	if last.Cmd != "caps.set" || last.Args["hide_tech_user"] != true {
		t.Fatalf("command sent: %+v", last)
	}
	if len(h.auditActions("site.capabilities")) != 1 {
		t.Fatal("the change is missing in the log")
	}

	// Locked on the site: the answer of the site is passed on, nothing changes.
	f.capsLocked = true
	status, code := h.call("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": []string{"updates"}}, nil)
	if status < 400 || code != "LHC_LOCKED" {
		t.Fatalf("locked capabilities: %d %s", status, code)
	}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if got := strings.Join(detail.Site.Caps, ","); got != want || !detail.Report.CapsLocked {
		t.Fatalf("after a refused change: %s locked=%v", got, detail.Report.CapsLocked)
	}

	// An older connector does not know the command.
	old := newFakeSite(t)
	old.connector = "0.11.0"
	oldID := h.addSite(old, "Alt", 1, "stable")
	if status, _ := h.call("PUT", "/api/sites/"+oldID+"/capabilities", map[string]any{"capabilities": []string{"updates"}}, nil); status != 400 || len(old.managed) != 0 {
		t.Fatalf("old connector: %d, %d commands sent", status, len(old.managed))
	}

	// Only a system administrator sets capabilities.
	manager := h.asOIDCUser("verwalter", auth.Grants{All: auth.LevelManage, AllLogin: true})
	if status, _ := manager.call("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": []string{"updates"}}, nil); status != 403 {
		t.Fatalf("capabilities set without being administrator: %d", status)
	}
}

func frameSources(t *testing.T, h *harness) string {
	t.Helper()
	resp, err := http.Get(h.srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	csp := resp.Header.Get("Content-Security-Policy")
	for _, part := range strings.Split(csp, ";") {
		if part = strings.TrimSpace(part); strings.HasPrefix(part, "frame-src") {
			return part
		}
	}
	t.Fatalf("no frame-src in %q", csp)
	return ""
}

// The backend of a site is shown in a frame only when the site carries the capability, and the
// interface may frame exactly those sites.
func TestBackendInAFrame(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.23.0"
	id := h.addSite(f, "Seite", 1, "stable")
	other := newFakeSite(t)
	h.addSite(other, "Ohne Einbettung", 1, "stable")

	if got := frameSources(t, h); got != "frame-src 'self'" {
		t.Fatalf("frames allowed before any site embeds: %q", got)
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/login", map[string]any{"embed": true}, nil); status != 400 || len(f.managed) != 0 {
		t.Fatalf("embedded sign-in without the capability: %d, %d commands sent", status, len(f.managed))
	}

	h.must("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": []string{"updates", "plugins", "login", "content", "embed"}}, nil)
	if got := frameSources(t, h); got != "frame-src 'self' "+f.srv.URL {
		t.Fatalf("frame sources: %q", got)
	}
	var login struct {
		URL    string            `json:"url"`
		Fields map[string]string `json:"fields"`
	}
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{"embed": true, "to": "view?post=12"}, &login)
	last := f.managed[len(f.managed)-1]
	if last.Cmd != "login.token" || last.Args["embed"] != true || last.Args["to"] != "view?post=12" || login.Fields["token"] == "" {
		t.Fatalf("embedded sign-in: %+v fields=%v", last, login.Fields)
	}
	// A plain sign-in stays a plain one, and unknown targets are dropped.
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{"to": "options.php"}, &login)
	last = f.managed[len(f.managed)-1]
	if _, embedded := last.Args["embed"]; embedded || last.Args["to"] != nil {
		t.Fatalf("plain sign-in: %+v", last.Args)
	}
	embedded := 0
	for _, e := range h.auditActions("site.login") {
		if e.Detail == "Backend-Anmeldung in Lighthouse geöffnet" {
			embedded++
		}
	}
	if embedded != 1 {
		t.Fatalf("embedded sign-ins in the log: %d", embedded)
	}
}

// Findings of the file check name their files and how they were found. Single files can be
// left out, and a decision holds for the files it was made for.
func TestFileFindingsExceptionsAndDecisions(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.12.0", ""
	f.scan = map[string]any{"at": 1700000000, "version": "6.8", "core_checked": true, "core_editions": []string{"de_DE", "en_US"},
		"modified": []string{"wp-includes/version.php"}, "modified_count": 1, "unknown": []string{}, "unknown_count": 0,
		"uploads_checked": true, "uploads_php": []string{"cache/a.php", "forms/b.php"}, "uploads_php_count": 2,
		"uploads_php_files": []map[string]any{{"path": "cache/a.php", "size": 1200, "modified": 1690000000}, {"path": "forms/b.php", "size": 80, "modified": 1691000000}}}
	id := h.addSite(f, "Seite", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	find := func(key string) *struct {
		Key      string `json:"key"`
		Detail   string `json:"detail"`
		Method   string `json:"method"`
		Excepted int    `json:"excepted"`
		Accepted bool   `json:"accepted"`
		Files    []struct {
			Path     string `json:"path"`
			Size     int64  `json:"size"`
			Modified int64  `json:"modified"`
		} `json:"files"`
	} {
		t.Helper()
		var v struct {
			Security struct {
				Findings []struct {
					Key      string `json:"key"`
					Detail   string `json:"detail"`
					Method   string `json:"method"`
					Excepted int    `json:"excepted"`
					Accepted bool   `json:"accepted"`
					Files    []struct {
						Path     string `json:"path"`
						Size     int64  `json:"size"`
						Modified int64  `json:"modified"`
					} `json:"files"`
				} `json:"findings"`
			} `json:"security"`
		}
		h.must("GET", "/api/sites/"+id, nil, &v)
		for i := range v.Security.Findings {
			if v.Security.Findings[i].Key == key {
				return &v.Security.Findings[i]
			}
		}
		return nil
	}

	up := find("uploads_php")
	if up == nil || len(up.Files) != 2 || up.Files[0].Path != "cache/a.php" || up.Files[0].Size != 1200 || up.Files[0].Modified != 1690000000 || up.Method == "" {
		t.Fatalf("upload finding: %+v", up)
	}
	if core := find("core_modified"); core == nil || len(core.Files) != 1 || !strings.Contains(core.Method, "de_DE, en_US") || !strings.Contains(core.Method, "6.8") {
		t.Fatalf("core finding: %+v", core)
	}

	// An exception for this site leaves one file out; the other one keeps the finding open.
	if status, _ := h.call("POST", "/api/security/exceptions", map[string]any{"site_id": id, "key": "https", "path": "x"}, nil); status != 400 {
		t.Fatalf("exception for a finding without files: %d", status)
	}
	h.must("POST", "/api/security/exceptions", map[string]any{"site_id": id, "key": "uploads_php", "path": "cache/a.php"}, nil)
	if up = find("uploads_php"); up == nil || len(up.Files) != 1 || up.Files[0].Path != "forms/b.php" || up.Excepted != 1 || up.Detail != "forms/b.php" {
		t.Fatalf("after the first exception: %+v", up)
	}
	// One for all sites closes it here and on every other site that reports the same file.
	second := newFakeSite(t)
	second.connector, second.themeUpdate = "0.12.0", ""
	second.scan = map[string]any{"at": 1700000000, "version": "6.8", "core_checked": false, "uploads_checked": true, "uploads_php": []string{"forms/b.php"}, "uploads_php_count": 1}
	secondID := h.addSite(second, "Zweite", 1, "stable")
	h.must("POST", "/api/sites/"+secondID+"/refresh", map[string]any{}, nil)
	if !strings.Contains(h.findingKeys(secondID), "uploads_php") {
		t.Fatalf("second site: %s", h.findingKeys(secondID))
	}
	h.must("POST", "/api/security/exceptions", map[string]any{"key": "uploads_php", "path": "forms/b.php"}, nil)
	if find("uploads_php") != nil || strings.Contains(h.findingKeys(secondID), "uploads_php") {
		t.Fatal("finding still open although every file is excepted")
	}
	var list struct {
		Exceptions []store.ScanException `json:"exceptions"`
	}
	h.must("GET", "/api/security/exceptions", nil, &list)
	if len(list.Exceptions) != 2 {
		t.Fatalf("exceptions listed: %+v", list.Exceptions)
	}
	var global int64
	for _, e := range list.Exceptions {
		if e.SiteID == "" {
			global = e.ID
		} else if e.SiteName != "Seite" {
			t.Fatalf("site of an exception: %+v", e)
		}
	}

	// Somebody who manages the site may except files there, not for every site.
	manager := h.asOIDCUser("verwalter", auth.Grants{All: auth.LevelManage})
	if status, _ := manager.call("POST", "/api/security/exceptions", map[string]any{"key": "uploads_php", "path": "x.php"}, nil); status != 403 {
		t.Fatalf("exception for all sites without being administrator: %d", status)
	}
	if status, _ := manager.call("DELETE", "/api/security/exceptions/"+itoa(global), nil, nil); status != 403 {
		t.Fatalf("exception for all sites removed without being administrator: %d", status)
	}
	manager.must("POST", "/api/security/exceptions", map[string]any{"site_id": id, "key": "core_modified", "path": "wp-includes/version.php"}, nil)
	if find("core_modified") != nil {
		t.Fatal("core finding still open")
	}
	reader := h.asOIDCUser("leser", auth.Grants{All: auth.LevelRead})
	if status, _ := reader.call("POST", "/api/security/exceptions", map[string]any{"site_id": id, "key": "uploads_php", "path": "y.php"}, nil); status != 403 {
		t.Fatalf("exception with read access: %d", status)
	}

	// Removed, the file is reported again.
	h.must("DELETE", "/api/security/exceptions/"+itoa(global), nil, nil)
	if up = find("uploads_php"); up == nil || len(up.Files) != 1 || up.Excepted != 1 {
		t.Fatalf("after removing the exception: %+v", up)
	}

	// Accepting the finding covers the file it names. A further file opens it again and is reported.
	h.must("POST", "/api/sites/"+id+"/security/decide", map[string]any{"key": "uploads_php", "decision": "accepted", "note": "Formular-Cache"}, nil)
	if up = find("uploads_php"); up == nil || !up.Accepted {
		t.Fatalf("accepted: %+v", up)
	}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if up = find("uploads_php"); up == nil || !up.Accepted {
		t.Fatalf("an unchanged report reopened the finding: %+v", up)
	}
	before := len(h.auditActions("site.finding"))
	f.scan["uploads_php"], f.scan["uploads_php_count"] = []string{"cache/a.php", "forms/b.php", "shell.php"}, 3
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if up = find("uploads_php"); up == nil || up.Accepted || len(up.Files) != 2 {
		t.Fatalf("a new file did not reopen the finding: %+v", up)
	}
	if after := h.auditActions("site.finding"); len(after) != before+1 {
		t.Fatalf("the new file was not reported: %d entries before, %d after", before, len(after))
	}
}

// Sites and repository of another instance are separate accesses with a key each.
func TestSitesAndRepositoryAreCoupledSeparately(t *testing.T) {
	home := newHarness(t)
	home.setupAndLogin()
	site := newFakeSite(t)
	home.addSite(site, "Partnerseite", 1, "stable")
	var crew struct {
		ID int64 `json:"id"`
	}
	home.must("POST", "/api/groups", map[string]any{"name": "Bereiche"}, &crew)
	home.addSite(newFakeSite(t), "Bereichsseite", crew.ID, "stable")
	rel := home.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	home.must("POST", "/api/repo/versions/"+itoa(rel[0].VersionID)+"/release", map[string]any{}, nil)

	var created struct {
		IDs   []int64 `json:"ids"`
		Token string  `json:"token"`
	}
	home.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 2, "repo": true, "packages": 1}, &created)
	keys := strings.Split(created.Token, "+")
	if len(created.IDs) != 2 || len(keys) != 2 || keys[0] == keys[1] {
		t.Fatalf("accesses created: %v, %d keys", created.IDs, len(keys))
	}
	type tokens struct {
		Tokens []store.AccessToken `json:"tokens"`
	}
	var listed tokens
	home.must("GET", "/api/coupling", nil, &listed)
	if len(listed.Tokens) != 2 || listed.Tokens[0].Name != "Privat" || listed.Tokens[1].Name != "Privat" {
		t.Fatalf("accesses listed: %+v", listed.Tokens)
	}
	for _, tk := range listed.Tokens {
		if tk.Sites == (tk.Repo || tk.Packages > 0) {
			t.Fatalf("an access covers both parts or none: %+v", tk)
		}
	}
	// Each key opens its part only.
	if status, body := home.bearer("GET", "/api/remote/v1/sites", keys[0], ""); status != 200 || !strings.Contains(body, "Partnerseite") {
		t.Fatalf("sites with the key for sites: %d", status)
	}
	if status, _ := home.bearer("GET", "/api/remote/v1/repository", keys[0], ""); status != 403 {
		t.Fatalf("repository with the key for sites: %d", status)
	}
	if status, body := home.bearer("GET", "/api/remote/v1/sites", keys[1], ""); status != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("sites with the key for the repository: %d %s", status, body)
	}
	if status, _ := home.bearer("GET", "/api/remote/v1/repository", keys[1], ""); status != 200 {
		t.Fatalf("repository with its key: %d", status)
	}
	// A second access of the same kind for the same instance is refused.
	if status, _ := home.call("POST", "/api/coupling/tokens", map[string]any{"name": "privat", "level": 1}, nil); status != 400 {
		t.Fatalf("second access to the sites for the same instance: %d", status)
	}

	// The other instance takes the one string and gets two couplings.
	user := newHarness(t)
	user.setupAndLogin()
	var remote struct {
		IDs []int64 `json:"ids"`
	}
	user.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": home.srv.URL, "token": created.Token, "use_sites": true, "use_repo": true}, &remote)
	type remotes struct {
		Remotes []store.RemoteInstance `json:"remotes"`
	}
	var coupled remotes
	user.must("GET", "/api/coupling", nil, &coupled)
	if len(remote.IDs) != 2 || len(coupled.Remotes) != 2 {
		t.Fatalf("couplings: %v, listed %d", remote.IDs, len(coupled.Remotes))
	}
	for _, r := range coupled.Remotes {
		switch r.ID {
		case remote.IDs[0]:
			if !r.UseSites || r.UseRepo || !r.GrantSites || r.SiteCount != 2 || r.PluginCount != 0 {
				t.Fatalf("coupling of the sites: %+v", r)
			}
		case remote.IDs[1]:
			if r.UseSites || !r.UseRepo || !r.GrantRepo || r.SiteCount != 0 || r.PluginCount != 1 || r.Packages != 1 {
				t.Fatalf("coupling of the repository: %+v", r)
			}
		}
	}
	// The sites keep their site groups: the one of the same name, or a new one.
	var arrived []listedSite
	user.must("GET", "/api/sites", nil, &arrived)
	placed := map[string]string{}
	for _, s := range arrived {
		placed[s.Name] = s.GroupName
	}
	if len(arrived) != 2 || placed["Partnerseite"] != "Standard" || placed["Bereichsseite"] != "Bereiche" {
		t.Fatalf("site groups of the coupled sites: %v", placed)
	}
	if status, _ := user.call("POST", "/api/coupling/remotes", map[string]any{"name": "Nochmal", "url": home.srv.URL, "token": created.Token, "group_id": 1, "use_sites": true}, nil); status != 400 {
		t.Fatalf("sites coupled twice: %d", status)
	}

	// Withdrawing the access to the repository leaves the sites alone.
	var repoAccess int64
	for _, tk := range listed.Tokens {
		if !tk.Sites {
			repoAccess = tk.ID
		}
	}
	home.must("DELETE", "/api/coupling/tokens/"+itoa(repoAccess), nil, nil)
	if status, _ := user.call("POST", "/api/coupling/remotes/"+itoa(remote.IDs[1])+"/sync", map[string]any{}, nil); status != 502 {
		t.Fatalf("repository after its access was withdrawn: %d", status)
	}
	user.must("POST", "/api/coupling/remotes/"+itoa(remote.IDs[0])+"/sync", map[string]any{}, nil)
	var sites []listedSite
	user.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 2 {
		t.Fatalf("sites after the repository access was withdrawn: %d", len(sites))
	}
	// Removing the coupling of the sites leaves the one of the repository.
	user.must("DELETE", "/api/coupling/remotes/"+itoa(remote.IDs[0]), nil, nil)
	user.must("GET", "/api/coupling", nil, &coupled)
	if len(coupled.Remotes) != 1 || coupled.Remotes[0].ID != remote.IDs[1] {
		t.Fatalf("couplings left: %+v", coupled.Remotes)
	}

	// An access from before the separation covers both parts; each part is withdrawn on its own.
	legacy, _, err := home.app.CreateAccessToken(store.AccessToken{Name: "Alt", Level: 2, Sites: true, Repo: true, Packages: 2}, "test", "")
	if err != nil {
		t.Fatal(err)
	}
	home.must("GET", "/api/coupling", nil, &listed)
	var legacyID int64
	for _, tk := range listed.Tokens {
		if tk.Name == "Alt" {
			legacyID = tk.ID
		}
	}
	home.must("DELETE", "/api/coupling/tokens/"+itoa(legacyID)+"?part=repo", nil, nil)
	if status, _ := home.bearer("GET", "/api/remote/v1/repository", legacy, ""); status != 403 {
		t.Fatalf("repository after its part was withdrawn: %d", status)
	}
	if status, body := home.bearer("GET", "/api/remote/v1/sites", legacy, ""); status != 200 || !strings.Contains(body, "Partnerseite") {
		t.Fatalf("sites after the repository part was withdrawn: %d", status)
	}
	home.must("DELETE", "/api/coupling/tokens/"+itoa(legacyID)+"?part=sites", nil, nil)
	if status, _ := home.bearer("GET", "/api/remote/v1/sites", legacy, ""); status != 401 {
		t.Fatalf("access with no part left still works: %d", status)
	}
}

// Before "install all updates" the updates are listed; the job installs what was chosen.
func TestChosenUpdates(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.coreUpdate, f.translation = "6.9", 2
	id := h.addSite(f, "Seite", 1, "stable")
	rel := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(rel[0].VersionID)+"/release", map[string]any{}, nil)
	f.mu.Lock()
	f.plugins["tool"], f.active["tool"] = "0.5.0", true
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	type pending struct {
		Updates []struct {
			Key         string `json:"key"`
			Kind        string `json:"kind"`
			Name        string `json:"name"`
			Version     string `json:"version"`
			Update      string `json:"update"`
			Blocked     string `json:"blocked"`
			Preselected bool   `json:"preselected"`
		} `json:"updates"`
	}
	var list pending
	h.must("POST", "/api/updates/pending", map[string]any{"site_ids": []string{id}}, &list)
	byKind := map[string]int{}
	for i, u := range list.Updates {
		byKind[u.Kind] = i
	}
	if len(list.Updates) != 4 {
		t.Fatalf("pending updates: %+v", list.Updates)
	}
	tool, theme, lang, core := list.Updates[byKind["plugin"]], list.Updates[byKind["theme"]], list.Updates[byKind["translations"]], list.Updates[byKind["core"]]
	if tool.Blocked != "" || !tool.Preselected || tool.Version != "0.5.0" || tool.Update != "1.0.0" {
		t.Fatalf("plugin: %+v", tool)
	}
	if !theme.Preselected || theme.Update != "1.1" || !lang.Preselected || lang.Update != "2 Pakete" || core.Preselected || core.Blocked != "" || core.Update != "6.9" {
		t.Fatalf("theme %+v translations %+v core %+v", theme, lang, core)
	}

	// Only the theme: plugin, translations and WordPress stay as they are.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}, "only": []string{theme.Key}}, &job)
	done := h.waitJob(job.ID)
	labels := []string{}
	for _, it := range done.Items {
		labels = append(labels, it.Command)
	}
	if got := strings.Join(labels, ","); !strings.HasPrefix(got, "theme.update") || strings.Contains(got, "plugin.") || strings.Contains(got, "translations") || strings.Contains(got, "core") {
		t.Fatalf("items of the job: %s", got)
	}
	if f.themeUpdate != "" || f.plugins["tool"] != "0.5.0" || f.translation != 2 || f.wpVersion != "6.8" || !strings.HasPrefix(done.Title, "Ausgewählte Updates") {
		t.Fatalf("after the chosen update: theme=%q tool=%q translations=%d wp=%s title=%q", f.themeUpdate, f.plugins["tool"], f.translation, f.wpVersion, done.Title)
	}
	// WordPress itself is installed when it is chosen, together with the rest.
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}, "only": []string{core.Key, tool.Key}}, &job)
	h.waitJob(job.ID)
	if f.wpVersion != "6.9" || f.plugins["tool"] != "1.0.0" || f.translation != 2 {
		t.Fatalf("after WordPress and plugin: wp=%s tool=%q translations=%d", f.wpVersion, f.plugins["tool"], f.translation)
	}
	// Without a choice everything but WordPress, as before.
	f.coreUpdate = "7.0"
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}}, &job)
	h.waitJob(job.ID)
	if f.translation != 0 || f.wpVersion != "6.9" {
		t.Fatalf("all updates: translations=%d wp=%s", f.translation, f.wpVersion)
	}
	// A key of another site chooses nothing here.
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}, "only": []string{"other|core|"}}, nil); status != 400 {
		t.Fatalf("job with a foreign choice: %d", status)
	}

	// Somebody who may read sees the list, but nothing to choose.
	reader := h.asOIDCUser("leser", auth.Grants{All: auth.LevelRead})
	list = pending{}
	reader.must("POST", "/api/updates/pending", map[string]any{}, &list)
	if len(list.Updates) == 0 {
		t.Fatal("nothing listed for a reader")
	}
	for _, u := range list.Updates {
		if u.Blocked == "" {
			t.Fatalf("update offered without the right: %+v", u)
		}
	}
}

// What an account sets up for its overview is kept for that account.
func TestOverviewPreferences(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var prefs map[string]any
	h.must("GET", "/api/account/prefs", nil, &prefs)
	if len(prefs) != 0 {
		t.Fatalf("preferences of a new account: %v", prefs)
	}
	h.must("PUT", "/api/account/prefs", map[string]any{"overview": map[string]any{"tiles": []string{"sites", "running"}, "list": "all"}}, nil)
	h.must("GET", "/api/account/prefs", nil, &prefs)
	ov, _ := prefs["overview"].(map[string]any)
	if ov["list"] != "all" || len(ov["tiles"].([]any)) != 2 {
		t.Fatalf("stored preferences: %v", prefs)
	}
	other := h.asOIDCUser("zweite", auth.Grants{All: auth.LevelRead})
	var foreign map[string]any
	other.must("GET", "/api/account/prefs", nil, &foreign)
	if len(foreign) != 0 {
		t.Fatalf("preferences of another account: %v", foreign)
	}
	if status, _ := h.call("PUT", "/api/account/prefs", map[string]any{"overview": strings.Repeat("x", 9000)}, nil); status != 400 {
		t.Fatalf("oversized preferences: %d", status)
	}
}
