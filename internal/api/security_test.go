package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/wporg"
)

type secView struct {
	Site struct {
		SecurityFindings int `json:"security_findings"`
	} `json:"site"`
	Security struct {
		Findings   []app.Finding     `json:"findings"`
		Passed     int               `json:"passed"`
		PassedList []app.PassedCheck `json:"passed_list"`
		ProbeAt    int64             `json:"probe_at"`
		ScanAt     int64             `json:"scan_at"`
	} `json:"security"`
	Message string `json:"message"`
}

func (h *harness) security(siteID string) secView {
	h.t.Helper()
	var v secView
	h.must("GET", "/api/sites/"+siteID, nil, &v)
	return v
}

// manualChecks is the number of recommendations Lighthouse cannot check itself. They are listed
// on every site but are no findings: the count of open findings leaves them out.
const manualChecks = 4

// findingKeys lists the open findings of a site in display order. Findings about the PHP
// version are left out, they depend on the day the test runs.
func (h *harness) findingKeys(siteID string) string {
	h.t.Helper()
	var keys []string
	for _, f := range h.security(siteID).Security.Findings {
		if !strings.HasPrefix(f.Key, "php_") && !f.Manual && !f.Accepted {
			keys = append(keys, f.Key)
		}
	}
	return strings.Join(keys, ",")
}

func TestSecurityFindingsAcceptAndReopen(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.8.0", ""
	f.security = map[string]bool{"https": true, "xmlrpc": false, "file_editor": true, "debug_display": false, "open_registration": true, "default_admin_name": true,
		"app_passwords": false, "debug_log": false, "config_writable": false, "auto_updates_off": false}
	f.secInfo = map[string]any{"default_role": "editor", "admin_count": 5}
	f.scan = map[string]any{"at": time.Now().Unix(), "core_checked": true, "modified": []string{"wp-includes/pluggable.php"}, "modified_count": 1, "unknown": []string{}, "unknown_count": 0,
		"uploads_checked": true, "uploads_php": []string{"2026/shell.php"}, "uploads_php_count": 1}
	id := h.addSite(f, "Alpha", 1, "stable")

	v := h.security(id)
	if keys := h.findingKeys(id); keys != "core_modified,uploads_php,registration_role,default_admin_name,file_editor,many_admins" || v.Site.SecurityFindings != 6 {
		t.Fatalf("findings: %s (%d)", keys, v.Site.SecurityFindings)
	}
	first := v.Security.Findings[0]
	if first.Severity != app.SevHigh || first.Detail != "wp-includes/pluggable.php" || first.Why == "" || first.Fix == "" || first.Since == 0 || v.Security.Passed < 8 || v.Security.ScanAt == 0 {
		t.Fatalf("finding incomplete: %+v passed=%d", first, v.Security.Passed)
	}

	// The overview lists the same findings for everyone who may see the site.
	var overview struct {
		Sites []struct {
			ID       string        `json:"id"`
			Name     string        `json:"name"`
			Findings []app.Finding `json:"findings"`
		} `json:"sites"`
	}
	h.must("GET", "/api/security", nil, &overview)
	if len(overview.Sites) != 1 || overview.Sites[0].Name != "Alpha" || len(overview.Sites[0].Findings) != len(v.Security.Findings) {
		t.Fatalf("overview wrong: %+v", overview)
	}
	stranger := h.asOIDCUser("fremd", auth.Grants{Groups: map[int64]int{99: auth.LevelManage}})
	stranger.must("GET", "/api/security", nil, &overview)
	if len(overview.Sites) != 0 {
		t.Fatalf("overview shows sites of other groups: %+v", overview)
	}

	// Accepting needs the manage level; the finding stays visible but no longer counts.
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	if status, _ := reader.call("POST", "/api/sites/"+id+"/security/accept", map[string]any{"key": "many_admins"}, nil); status != 403 {
		t.Fatalf("reader may accept: %d", status)
	}
	if status, code := h.call("POST", "/api/sites/"+id+"/security/accept", map[string]any{"key": "nonsense"}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("unknown key: %d %s", status, code)
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/security/accept", map[string]any{"key": "no_https"}, nil); status != 404 {
		t.Fatalf("finding that does not exist accepted: %d", status)
	}
	h.must("POST", "/api/sites/"+id+"/security/accept", map[string]any{"key": "many_admins", "note": "So gewollt"}, &v)
	if v.Site.SecurityFindings != 5 || !strings.HasSuffix(h.findingKeys(id), "file_editor") {
		t.Fatalf("after accepting: %d %s", v.Site.SecurityFindings, h.findingKeys(id))
	}
	var accepted app.Finding
	for _, x := range h.security(id).Security.Findings {
		if x.Key == "many_admins" {
			accepted = x
		}
	}
	if !accepted.Accepted || accepted.AcceptedBy != "admin" || accepted.Note != "So gewollt" || accepted.AcceptedAt == 0 {
		t.Fatalf("acceptance not stored: %+v", accepted)
	}
	// A new report does not touch the acceptance.
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if n := h.security(id).Site.SecurityFindings; n != 5 {
		t.Fatalf("acceptance lost with the next report: %d", n)
	}
	h.must("POST", "/api/sites/"+id+"/security/reopen", map[string]any{"key": "many_admins"}, &v)
	if v.Site.SecurityFindings != 6 {
		t.Fatalf("after reopening: %d", v.Site.SecurityFindings)
	}
	// A finding that was fixed is forgotten; when it comes back it is new and open.
	h.must("POST", "/api/sites/"+id+"/security/accept", map[string]any{"key": "file_editor"}, nil)
	f.security["file_editor"] = false
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	f.security["file_editor"] = true
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if keys := h.findingKeys(id); !strings.Contains(keys, "file_editor") {
		t.Fatalf("returned finding still accepted: %s", keys)
	}
	_, audit := h.get("/api/audit")
	if !strings.Contains(audit, "site.finding_accept") || !strings.Contains(audit, "So gewollt") || !strings.Contains(audit, "site.finding_reopen") {
		t.Fatalf("audit log wrong: %s", audit)
	}
}

func TestSecurityCheckFromOutsideAndFileCheck(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.SetSetting("security_probe_mode", "full")
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.33.0", ""
	f.security = map[string]bool{"https": true, "xmlrpc": true, "debug_log": true, "author_pages": true, "config_backup": true, "debug_log_public": true, "dir_listing": true}
	id := h.addSite(f, "Alpha", 1, "stable")
	if keys := h.findingKeys(id); keys != "config_backup,debug_log_public,dir_listing,xmlrpc,author_enum" {
		t.Fatalf("before the check: %s", keys)
	}
	f.mu.Lock()
	f.pages = map[string]fakePage{
		"/xmlrpc.php":                            {status: 405, body: "XML-RPC server accepts POST requests only."},
		"/wp-json/wp/v2/users?per_page=100":      {body: `[{"id":1,"slug":"chef"},{"id":2,"slug":"redaktion"}]`},
		"/?author=1":                             {status: 301, header: map[string]string{"Location": "/author/chef/"}},
		"/wp-content/debug.log":                  {header: map[string]string{"Content-Type": "text/plain"}, body: "[20-Nov-2026 10:00:00 UTC] PHP Warning: x"},
		"/wp-content/uploads/":                   {body: "<html><head><title>Index of /wp-content/uploads</title></head></html>"},
		"/wp-config.php~":                        {body: "<?php define( 'DB_PASSWORD', 'geheim' );"},
		"/wp-config.php.bak":                     {status: 404},
		"/?rest_route=/wp/v2/users&per_page=100": {status: 404},
	}
	f.scan = map[string]any{"at": time.Now().Unix(), "core_checked": true, "modified_count": 0, "unknown": []string{"wp-includes/x.php"}, "unknown_count": 1, "uploads_checked": true, "uploads_php_count": 0}
	f.mu.Unlock()

	var v secView
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	if f.scansAsked == 0 {
		t.Fatalf("the site was not asked to check its files: %v", f.reportArgs)
	}
	want := "config_backup,debug_log_public,core_unknown,rest_users,xmlrpc,dir_listing,author_enum,headers"
	if keys := h.findingKeys(id); keys != want || v.Security.ProbeAt == 0 || v.Message != "Scan abgeschlossen." {
		t.Fatalf("after the check: %s (%+v)", keys, v.Message)
	}
	details := map[string]string{}
	severity := map[string]string{}
	for _, x := range v.Security.Findings {
		details[x.Key], severity[x.Key] = x.Detail, x.Severity
	}
	// What only attackers ask for is looked at from inside; from outside nothing of it is asked.
	f.mu.Lock()
	outside := strings.Join(f.asked, " ")
	f.mu.Unlock()
	if strings.Contains(outside, "wp-config") || strings.Contains(outside, "debug.log") || strings.Contains(outside, "/uploads/") {
		t.Fatalf("asked like an attacker: %s", outside)
	}
	if details["config_backup"] != "Im Verzeichnis der Seite gefunden" || details["rest_users"] != "2 Konten sichtbar" || severity["xmlrpc"] != app.SevMedium || !strings.Contains(details["headers"], "X-Content-Type-Options") {
		t.Fatalf("details wrong: %v %v", details, severity)
	}
	// Nothing of the page content is kept: the stored result has flags only.
	if raw := h.app.Store.SiteSecurity(id).Probe; strings.Contains(raw, "geheim") || strings.Contains(raw, "chef") {
		t.Fatalf("probe result keeps page content: %s", raw)
	}

	// An older connector is not asked for the file check, and says so.
	old := newFakeSite(t)
	old.connector = "0.7.0"
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/security/check", map[string]any{}, &v)
	if old.reportArgs["scan"] != nil || !strings.Contains(v.Message, "0.8.0") {
		t.Fatalf("old connector: %v %q", old.reportArgs, v.Message)
	}

	// A site that refuses the list of users is asked once, not a second time through the other address.
	f.mu.Lock()
	f.pages["/wp-json/wp/v2/users?per_page=100"] = fakePage{status: 401, body: `{"code":"rest_forbidden"}`}
	f.pages["/?rest_route=/wp/v2/users&per_page=100"] = fakePage{status: 401, body: `{"code":"rest_forbidden"}`}
	f.asked = nil
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	f.mu.Lock()
	asked := strings.Join(f.asked, " ")
	f.mu.Unlock()
	if !strings.Contains(asked, "/wp-json/wp/v2/users") || strings.Contains(asked, "rest_route") || strings.Contains(h.findingKeys(id), "rest_users") {
		t.Fatalf("refused user list: asked %s, findings %s", asked, h.findingKeys(id))
	}

	// A site that does not answer from outside keeps its other findings; the outside checks are simply not evaluated.
	f.mu.Lock()
	f.frontStatus, f.pages = 503, nil
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	if keys := h.findingKeys(id); keys != "config_backup,debug_log_public,core_unknown,dir_listing,xmlrpc,author_enum" {
		t.Fatalf("unreachable site: %s", keys)
	}
}

func TestSecurityNotificationForNewHighFindings(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	srv := h.withMail()
	f := newFakeSite(t)
	f.connector = "0.8.0"
	f.security = map[string]bool{"https": false}
	id := h.addSite(f, "Alpha", 1, "stable")
	time.Sleep(300 * time.Millisecond)
	if n := len(srv.Messages()); n != 0 {
		t.Fatalf("the first evaluation sent %d mails", n)
	}
	f.scan = map[string]any{"at": time.Now().Unix(), "core_checked": true, "modified": []string{"wp-login.php"}, "modified_count": 1, "uploads_checked": true}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	srv.Wait(1, 5*time.Second)
	time.Sleep(300 * time.Millisecond)
	msgs := srv.Messages()
	if len(msgs) != 1 {
		t.Fatalf("expected one mail for the new finding, got %d", len(msgs))
	}
	raw, _ := json.Marshal(msgs[0])
	if !strings.Contains(string(raw), "Sicherheitshinweis") {
		t.Fatalf("mail wrong: %s", raw)
	}
	if _, audit := h.get("/api/audit"); !strings.Contains(audit, "site.finding") || !strings.Contains(audit, "wp-login.php") {
		t.Fatalf("new finding not logged: %s", audit)
	}
}

// The owning instance evaluates its sites; a coupled instance shows the result and can ask for a check.
func TestSecurityFindingsThroughCoupling(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.8.0", ""
	f.security = map[string]bool{"https": true, "file_editor": true}
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")
	owner.must("POST", "/api/sites/"+ownID+"/security/accept", map[string]any{"key": "file_editor", "note": "bewusst"}, nil)
	var access struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 3}, &access)

	priv := newHarness(t)
	priv.setupAndLogin()
	var remote struct {
		ID int64 `json:"id"`
	}
	priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": access.Token, "group_id": 1}, &remote)
	var list []listedSite
	priv.must("GET", "/api/sites", nil, &list)
	copyID := list[0].ID
	v := priv.security(copyID)
	if len(v.Security.Findings) != 1+manualChecks || v.Security.Findings[0].Key != "file_editor" || !v.Security.Findings[0].Accepted || v.Security.Findings[0].Note != "bewusst" || v.Site.SecurityFindings != 0 {
		t.Fatalf("copy does not show the findings of the owner: %+v", v)
	}
	if status, code := priv.call("POST", "/api/sites/"+copyID+"/security/reopen", map[string]any{"key": "file_editor"}, nil); status != 409 || code != "REMOTE_SITE" {
		t.Fatalf("findings of a copy changed locally: %d %s", status, code)
	}
	// A check asked for on the copy runs in the owning instance and comes back with the next synchronisation.
	f.scan = map[string]any{"at": time.Now().Unix(), "core_checked": true, "modified": []string{"index.php"}, "modified_count": 1, "uploads_checked": true}
	var checked secView
	priv.must("POST", "/api/sites/"+copyID+"/security/check", map[string]any{}, &checked)
	if f.scansAsked == 0 || len(checked.Security.Findings) != 2+manualChecks || checked.Security.Findings[0].Key != "core_modified" || checked.Site.SecurityFindings != 1 {
		t.Fatalf("check through the coupling: %v %+v", f.reportArgs, checked)
	}
}

// A plugin that WordPress.org has closed no longer appears in the update data of a site;
// Lighthouse asks the directory itself, once a day per plugin.
func TestSecurityClosedPlugin(t *testing.T) {
	asked := map[string]int{}
	dir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := r.URL.Query().Get("request[slug]")
		asked[slug]++
		switch slug {
		case "oldie":
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"closed","name":"Oldie","slug":"oldie","closed":true,"closed_date":"2021-01-30","reason":"security-issue","reason_text":"Security Issue"}`)
		case "hello":
			io.WriteString(w, `{"name":"Hello","slug":"hello","version":"1.0","last_updated":"2026-10-01 9:15am GMT"}`)
		default:
			w.WriteHeader(404)
			io.WriteString(w, `{"error":"Plugin not found."}`)
		}
	}))
	defer dir.Close()

	h := newHarness(t)
	h.setupAndLogin()
	h.app.WPOrg = wporg.New(dir.URL + "/")
	f := newFakeSite(t)
	f.themeUpdate = ""
	f.plugins["oldie"], f.active["oldie"] = "2.0", true
	f.plugins["eigenbau"], f.active["eigenbau"] = "1.0", true
	id := h.addSite(f, "Alpha", 1, "stable")
	h.app.CheckDueSecurity(time.Now())
	var closed app.Finding
	for _, x := range h.security(id).Security.Findings {
		if x.Key == "plugin_closed" {
			closed = x
		}
	}
	if closed.Severity != app.SevHigh || closed.Detail != "OLDIE (Sicherheitsproblem, geschlossen am 30.01.2021)" {
		t.Fatalf("closed plugin not reported: %+v (%s)", closed, h.findingKeys(id))
	}
	if asked["oldie"] != 1 || asked["eigenbau"] != 1 {
		t.Fatalf("directory asked unexpectedly: %v", asked)
	}
	// Within a day nothing is asked again, also not for plugins the directory does not know.
	h.app.CheckDueSecurity(time.Now())
	if asked["oldie"] != 1 || asked["eigenbau"] != 1 {
		t.Fatalf("directory asked again: %v", asked)
	}
}

// Some findings can be closed from Lighthouse: with a protective switch of the connector or with a job.
func TestSecurityFixWithSwitchAndCleanup(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.9.0", ""
	f.caps = []string{"inventory", "updates", "plugins", "settings"}
	f.security = map[string]bool{"https": true, "file_editor": true}
	f.plugins["alt"], f.plugins["uralt"] = "1.0", "1.0"
	id := h.addSite(f, "Alpha", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	remedies := map[string]string{}
	for _, x := range h.security(id).Security.Findings {
		remedies[x.Key] = x.Remedy + "|" + x.RemedyLabel
	}
	if remedies["file_editor"] != "switch|Datei-Editor sperren" || remedies["inactive_plugins"] != "job:plugins.cleanup|Inaktive Plugins löschen" {
		t.Fatalf("remedies: %v", remedies)
	}
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	if status, _ := reader.call("POST", "/api/sites/"+id+"/security/fix", map[string]any{"key": "file_editor"}, nil); status != 403 {
		t.Fatalf("reader may fix: %d", status)
	}
	if status, code := h.call("POST", "/api/sites/"+id+"/security/fix", map[string]any{"key": "inactive_plugins"}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("finding without a switch: %d %s", status, code)
	}
	var v secView
	h.must("POST", "/api/sites/"+id+"/security/fix", map[string]any{"key": "file_editor"}, &v)
	last := f.managed[len(f.managed)-1]
	values, _ := last.Args["values"].(map[string]any)
	if last.Cmd != "settings.set" || last.Args["slug"] != "lighthouse-connector" || last.Args["base_hash"] != "h1" || len(values) != 1 || values["harden_file_editor"] != true {
		t.Fatalf("switch not set: %+v", last)
	}
	if keys := h.findingKeys(id); strings.Contains(keys, "file_editor") || v.Message != "Datei-Editor sperren: eingeschaltet." {
		t.Fatalf("finding not closed: %s (%q)", keys, v.Message)
	}
	if _, audit := h.get("/api/audit"); !strings.Contains(audit, "site.finding_fix") {
		t.Fatalf("fix not logged: %s", audit)
	}

	// The clean-up deletes every inactive plugin, one item each.
	inactive := 0
	for slug := range f.plugins {
		if !f.active[slug] {
			inactive++
		}
	}
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugins.cleanup", "site_ids": []string{id}}, &job)
	done := h.waitJob(job.ID)
	left := 0
	for slug := range f.plugins {
		if !f.active[slug] {
			left++
		}
	}
	if inactive < 2 || done.OK != inactive || left != 0 || strings.Contains(h.findingKeys(id), "inactive_plugins") {
		t.Fatalf("clean-up: job=%+v inactive=%d left=%d findings=%s", done, inactive, left, h.findingKeys(id))
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "plugins.cleanup", "site_ids": []string{id}}, nil); status != 400 {
		t.Fatalf("clean-up without anything to do: %d", status)
	}

	// Without the capability or with an older connector there is no switch on offer.
	old := newFakeSite(t)
	old.connector, old.themeUpdate = "0.8.0", ""
	old.caps = []string{"inventory", "settings"}
	old.security = map[string]bool{"https": true, "file_editor": true}
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	for _, x := range h.security(oldID).Security.Findings {
		if x.Key == "file_editor" && x.Remedy != "" {
			t.Fatalf("switch offered for an old connector: %+v", x)
		}
	}
	if status, code := h.call("POST", "/api/sites/"+oldID+"/security/fix", map[string]any{"key": "file_editor"}, nil); status != 409 || code != "CONNECTOR_TOO_OLD" {
		t.Fatalf("fix on an old connector: %d %s", status, code)
	}
}

// The gentle look from outside is one request for the start page; the rest comes from inside.
func TestSecurityGentleProbeAsksForTheStartPageOnly(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.SetSetting("security_probe", "1") // nothing chosen yet: the standard look
	var settings struct {
		Monitor struct {
			Probe        string `json:"probe"`
			SecurityHour int    `json:"security_hour"`
		} `json:"monitor"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Monitor.Probe != app.ProbeStandard || settings.Monitor.SecurityHour != 3 {
		t.Fatalf("defaults: %+v", settings.Monitor)
	}
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "gentle"}, nil)
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.10.0", ""
	f.security = map[string]bool{"https": true, "xmlrpc": true, "rest_user_listing": true, "author_pages": true, "config_backup": true}
	id := h.addSite(f, "Alpha", 1, "stable")
	f.mu.Lock()
	// The site would answer everything an attacker asks for.
	f.pages = map[string]fakePage{
		"/xmlrpc.php":                       {body: "<methodResponse><params><value>wp.getUsersBlogs</value></params></methodResponse>"},
		"/wp-json/wp/v2/users?per_page=100": {body: `[{"id":1,"slug":"chef"}]`},
		"/wp-config.php~":                   {body: "<?php define( 'DB_PASSWORD', 'geheim' );"},
	}
	f.asked = nil
	f.mu.Unlock()

	var v secView
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	f.mu.Lock()
	asked := strings.Join(f.asked, " ")
	f.mu.Unlock()
	if asked != "/" {
		t.Fatalf("requests from outside: %q", asked)
	}
	details, severity := map[string]string{}, map[string]string{}
	for _, x := range v.Security.Findings {
		details[x.Key], severity[x.Key] = x.Detail, x.Severity
	}
	// What the site reports from inside is a finding, marked as not confirmed from outside.
	if keys := h.findingKeys(id); keys != "config_backup,rest_users,xmlrpc,author_enum,headers" ||
		details["rest_users"] != "Nicht von außen geprüft" || severity["rest_users"] != app.SevLow || severity["xmlrpc"] != app.SevLow || severity["config_backup"] != app.SevHigh || v.Security.ProbeAt == 0 {
		t.Fatalf("gentle check: %s %v %v", h.findingKeys(id), details, severity)
	}
	// With the switches on the site the findings are gone, again without a request from outside.
	f.mu.Lock()
	f.security["rest_user_listing"], f.security["author_pages"], f.security["config_backup"], f.security["xmlrpc"] = false, false, false, false
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	if keys := h.findingKeys(id); keys != "headers" {
		t.Fatalf("after hardening: %s", keys)
	}
	// An older connector does not report these facts; nothing is assumed about them.
	old := newFakeSite(t)
	old.connector, old.themeUpdate = "0.9.0", ""
	old.security = map[string]bool{"https": true, "rest_user_listing": true}
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/security/check", map[string]any{}, &v)
	if keys := h.findingKeys(oldID); keys != "headers" {
		t.Fatalf("older connector: %s", keys)
	}

	// The full look has to be chosen; unknown values are refused.
	if status, _ := h.call("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "alles"}, nil); status != 400 {
		t.Fatalf("unknown mode accepted: %d", status)
	}
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "full"}, nil)
	f.mu.Lock()
	f.asked = nil
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	f.mu.Lock()
	asked = strings.Join(f.asked, " ")
	f.mu.Unlock()
	// The former full look asks the same as the standard look.
	if !strings.Contains(asked, "/xmlrpc.php") || strings.Contains(asked, "wp-config") || strings.Contains(asked, "debug.log") {
		t.Fatalf("full check: %q", asked)
	}
	// The copy of the configuration only counts when the site finds it inside.
	if keys := h.findingKeys(id); strings.Contains(keys, "config_backup") || !strings.Contains(keys, "rest_users") {
		t.Fatalf("full check findings: %s", keys)
	}
}

// A site can be looked at differently from the rest: fully where nothing stands in the way, not at all elsewhere.
func TestSecurityProbeModePerSite(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.SetSetting("security_probe_mode", "gentle")
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.10.0", ""
	f.security = map[string]bool{"https": true, "author_pages": false}
	id := h.addSite(f, "Alpha", 1, "stable")
	asked := func() string {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := strings.Join(f.asked, " ")
		f.asked = nil
		return out
	}
	asked()
	var v secView
	if status, _ := h.call("PATCH", "/api/sites/"+id, map[string]any{"probe_mode": "alles"}, nil); status != 400 {
		t.Fatalf("unknown mode accepted: %d", status)
	}
	h.must("PATCH", "/api/sites/"+id, map[string]any{"probe_mode": "full"}, nil)
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	if got := asked(); !strings.Contains(got, "/xmlrpc.php") || h.app.Store.SiteSecurity(id).Probe == "" {
		t.Fatalf("full look for this site: %q", got)
	}
	var detail struct {
		Site struct {
			ProbeMode string `json:"probe_mode"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.ProbeMode != "standard" {
		t.Fatalf("stored mode: %q", detail.Site.ProbeMode)
	}
	// Switched off for the site: nothing is asked, and the earlier result no longer counts.
	h.must("PATCH", "/api/sites/"+id, map[string]any{"probe_mode": "off"}, nil)
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	if got := asked(); got != "" || h.app.Store.SiteSecurity(id).Probe != "" || strings.Contains(h.findingKeys(id), "headers") {
		t.Fatalf("look switched off: %q probe=%q findings=%s", got, h.app.Store.SiteSecurity(id).Probe, h.findingKeys(id))
	}
	// Back to the setting of the instance.
	h.must("PATCH", "/api/sites/"+id, map[string]any{"probe_mode": ""}, nil)
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	if got := asked(); got != "/" {
		t.Fatalf("setting of the instance: %q", got)
	}
}

// The standard look confirms from outside what every WordPress serves anyway, with plain
// requests, and leaves out what only an attacker would ask for.
func TestSecurityStandardProbeConfirmsFromOutside(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.SetSetting("security_probe_mode", "standard")
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.11.0", ""
	// From inside the site says everything is closed; from outside two addresses answer all the same.
	f.security = map[string]bool{"https": true, "xmlrpc": true, "rest_user_listing": false, "author_pages": false, "config_backup": false}
	id := h.addSite(f, "Alpha", 1, "stable")
	f.mu.Lock()
	f.pages = map[string]fakePage{
		"/xmlrpc.php":                       {status: 405, body: "XML-RPC server accepts POST requests only."},
		"/wp-json/wp/v2/users?per_page=100": {body: `[{"id":1,"slug":"chef"},{"id":2,"slug":"redaktion"}]`},
		"/wp-config.php.bak":                {body: "<?php define( 'DB_PASSWORD', 'geheim' );"},
	}
	f.asked = nil
	f.mu.Unlock()
	var v secView
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	f.mu.Lock()
	asked := strings.Join(f.asked, " ")
	f.mu.Unlock()
	if asked != "/ /xmlrpc.php /wp-json/wp/v2/users?per_page=100 /?author=1" {
		t.Fatalf("requests of the standard look: %q", asked)
	}
	details, severity := map[string]string{}, map[string]string{}
	for _, x := range v.Security.Findings {
		details[x.Key], severity[x.Key] = x.Detail, x.Severity
	}
	if keys := h.findingKeys(id); keys != "rest_users,xmlrpc,headers" || details["xmlrpc"] != "Von außen erreichbar" || severity["xmlrpc"] != app.SevMedium ||
		details["rest_users"] != "2 Konten sichtbar" || severity["rest_users"] != app.SevMedium {
		t.Fatalf("standard look: %s %v %v", h.findingKeys(id), details, severity)
	}
	// Closed from outside, the findings are gone and listed as fine.
	f.mu.Lock()
	f.pages = map[string]fakePage{"/xmlrpc.php": {status: 403, body: "Forbidden"}}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &v)
	passed := map[string]bool{}
	for _, p := range v.Security.PassedList {
		passed[p.Key] = true
	}
	if keys := h.findingKeys(id); keys != "headers" || !passed["xmlrpc"] || !passed["rest_users"] || !passed["author_enum"] || passed["dir_listing"] {
		t.Fatalf("after closing: %s %v", keys, passed)
	}

	// The daily run waits for the chosen hour and then happens once.
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "standard", "security_hour": 3}, nil)
	if status, _ := h.call("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "standard", "security_hour": 24}, nil); status != 400 {
		t.Fatalf("hour 24 accepted: %d", status)
	}
	count := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		n := 0
		for _, a := range f.asked {
			if a == "/xmlrpc.php" {
				n++
			}
		}
		return n
	}
	before := count()
	// The next night after the check that just ran: tomorrow, or today before three o'clock.
	day := time.Now().In(time.Local)
	if day.Hour() >= 3 {
		day = day.AddDate(0, 0, 1)
	}
	at := func(hour, min int) time.Time {
		return time.Date(day.Year(), day.Month(), day.Day(), hour, min, 0, 0, time.Local)
	}
	run := func(now time.Time) {
		h.app.SetClock(func() time.Time { return now })
		h.app.CheckDueSecurity(now)
	}
	run(at(2, 59)) // checked today already; the next night has not come yet
	if count() != before {
		t.Fatal("checked before the chosen hour")
	}
	run(at(3, 1))
	if count() != before+1 {
		t.Fatalf("not checked at the chosen hour: %d -> %d", before, count())
	}
	run(at(3, 30))
	run(at(23, 0))
	if count() != before+1 {
		t.Fatalf("checked more than once a day: %d -> %d", before, count())
	}
}

// Decisions and exceptions about a site of a coupled instance are recorded there, when the
// access allows managing; a folder exception covers the files below it.
func TestSecurityDecisionsThroughCoupling(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.themeUpdate = ""
	f.security = map[string]bool{"https": true, "file_editor": true}
	f.scan = map[string]any{"at": time.Now().Unix(), "uploads_checked": true,
		"uploads_php": []string{"demo-cookies/1/0c56.php", "demo-cookies/1/2e4f.php", "demo-forms/cache/other.php"}, "uploads_php_count": 3}
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")
	owner.must("POST", "/api/sites/"+ownID+"/security/check", map[string]any{}, nil)
	if !strings.Contains(owner.findingKeys(ownID), "uploads_php") {
		t.Fatalf("no finding to work with: %s", owner.findingKeys(ownID))
	}

	couple := func(level int) (*harness, string) {
		var access struct {
			Token string `json:"token"`
		}
		owner.must("POST", "/api/coupling/tokens", map[string]any{"name": fmt.Sprintf("Stufe %d", level), "level": level}, &access)
		other := newHarness(t)
		other.setupAndLogin()
		other.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": access.Token, "group_id": 1}, nil)
		var list []listedSite
		other.must("GET", "/api/sites", nil, &list)
		return other, list[0].ID
	}
	ownFinding := func(key string) (app.Finding, bool) {
		for _, x := range owner.security(ownID).Security.Findings {
			if x.Key == key {
				return x, true
			}
		}
		return app.Finding{}, false
	}

	// With the level "maintain" the access does not reach decisions.
	reader, readerCopy := couple(2)
	if status, code := reader.call("POST", "/api/sites/"+readerCopy+"/security/decide", map[string]any{"key": "file_editor", "decision": "accepted"}, nil); status != 403 {
		t.Fatalf("decision with a maintaining access: %d %s", status, code)
	}
	if status, _ := reader.call("POST", "/api/security/exceptions", map[string]any{"site_id": readerCopy, "key": "uploads_php", "path": "demo-cookies/1/"}, nil); status != 403 {
		t.Fatalf("exception with a maintaining access: %d", status)
	}

	priv, copyID := couple(3)
	var decided secView
	priv.must("POST", "/api/sites/"+copyID+"/security/decide", map[string]any{"key": "file_editor", "decision": "accepted", "note": "von der anderen Instanz"}, &decided)
	if x, _ := ownFinding("file_editor"); x.Decision != "accepted" || x.Note != "von der anderen Instanz" || !strings.Contains(x.AcceptedBy, "admin") {
		t.Fatalf("decision not recorded by the owner: %+v", x)
	}
	for _, x := range decided.Security.Findings {
		if x.Key == "file_editor" && x.Decision != "accepted" {
			t.Fatalf("copy does not show the decision at once: %+v", x)
		}
	}
	// The selection on the security page goes the same way.
	var bulk struct {
		Changed int      `json:"changed"`
		Failed  []string `json:"failed"`
	}
	priv.must("POST", "/api/security/decide", map[string]any{"decision": "", "items": []map[string]any{{"site_id": copyID, "key": "file_editor"}}}, &bulk)
	if x, _ := ownFinding("file_editor"); bulk.Changed != 1 || x.Decision != "" {
		t.Fatalf("bulk decision through the coupling: %+v %+v", bulk, x)
	}

	// A folder exception from the other instance: the owner keeps it and leaves the folder out.
	priv.must("POST", "/api/security/exceptions", map[string]any{"site_id": copyID, "key": "uploads_php", "path": "demo-cookies/1/"}, nil)
	x, _ := ownFinding("uploads_php")
	if len(x.Files) != 1 || x.Files[0].Path != "demo-forms/cache/other.php" || x.Excepted != 2 {
		t.Fatalf("folder exception at the owner: %+v", x)
	}
	var ex struct {
		Exceptions []app.ScanException `json:"exceptions"`
	}
	owner.must("GET", "/api/security/exceptions", nil, &ex)
	if len(ex.Exceptions) != 1 || ex.Exceptions[0].SiteID != ownID || ex.Exceptions[0].Path != "demo-cookies/1/" {
		t.Fatalf("exceptions of the owner: %+v", ex.Exceptions)
	}
	// "All sites" stays with the owner; an exception for all from elsewhere goes nowhere.
	if status, _ := priv.call("POST", "/api/security/exceptions", map[string]any{"site_id": "", "key": "uploads_php", "path": "demo-forms/"}, nil); status != 200 {
		t.Fatalf("own exception for all sites: %d", status)
	}
	if x, _ := ownFinding("uploads_php"); len(x.Files) != 1 {
		t.Fatalf("the other instance's own exception reached the owner: %+v", x)
	}
	// Paths that climb out or cover everything are refused.
	for _, p := range []string{"/", "/etc/", "../", "a/../../b.php"} {
		if status, _ := owner.call("POST", "/api/security/exceptions", map[string]any{"site_id": ownID, "key": "uploads_php", "path": p}, nil); status != 400 {
			t.Fatalf("path %q: %d", p, status)
		}
	}
}

// Since connector 0.14 the files of the upload folder come with evidence: their content, the
// plugin they belong to, and whether PHP runs there. Only real evidence is reported high.
func TestUploadFilesJudgedByEvidence(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.14.0", ""
	f.security = map[string]bool{"https": true}
	f.caps = []string{"inventory", "updates", "plugins", "settings"}
	files := []map[string]any{
		{"path": "2026/11/shell.php", "size": 120, "modified": 1795000000, "class": "suspicious", "signals": []string{"run", "request"}},
		{"path": "demo-cookies/1/x.php", "size": 900, "modified": 1795000000, "class": "suspicious", "owner": "Demo Cookies", "signals": []string{"hide"}},
		{"path": "old-plugin/cache.php", "size": 40, "class": "unknown"},
		{"path": "demo-cookies/1/0c56.php", "size": 2000, "class": "plugin", "owner": "Demo Cookies"},
		{"path": "demo-cookies/1/2e4f.php", "size": 2000, "class": "plugin", "owner": "Demo Cookies"},
	}
	scan := func(exec string) {
		f.mu.Lock()
		f.scan = map[string]any{"at": time.Now().Unix(), "uploads_checked": true, "uploads_php": []string{"2026/11/shell.php", "demo-cookies/1/x.php", "old-plugin/cache.php", "demo-cookies/1/0c56.php", "demo-cookies/1/2e4f.php"},
			"uploads_php_count": 5, "uploads_php_files": files, "uploads_php_counts": map[string]int{"suspicious": 2, "unknown": 1, "plugin": 2}, "uploads_exec": exec}
		f.mu.Unlock()
	}
	scan("yes")
	id := h.addSite(f, "Alpha", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, nil)
	byKey := func() map[string]app.Finding {
		out := map[string]app.Finding{}
		for _, x := range h.security(id).Security.Findings {
			out[x.Key] = x
		}
		return out
	}
	m := byKey()
	sus, unknown, plugin, exec := m["uploads_php"], m["uploads_php_unknown"], m["uploads_php_plugin"], m["uploads_exec"]
	if sus.Severity != app.SevHigh || len(sus.Files) != 2 || sus.Files[0].Note != "führt Code oder Befehle aus, liest Anfrageparameter" || sus.Files[1].Note != "enthält verschleierten Code · liegt im Ordner von Demo Cookies" {
		t.Fatalf("suspicious files: %+v", sus)
	}
	if unknown.Severity != app.SevMedium || len(unknown.Files) != 1 || unknown.Files[0].Note != "keinem Plugin und keinem Theme zuzuordnen" {
		t.Fatalf("files of unknown origin: %+v", unknown)
	}
	if plugin.Severity != app.SevLow || len(plugin.Files) != 2 || plugin.Files[0].Note != "gehört zu Demo Cookies" {
		t.Fatalf("files of plugins: %+v", plugin)
	}
	if exec.Severity != app.SevMedium || exec.Remedy != "switch" || exec.RemedyLabel != "PHP-Ausführung sperren" || !strings.Contains(exec.Fix, "deny all") {
		t.Fatalf("PHP runs in the upload folder: %+v", exec)
	}

	// With PHP locked in the folder, the files of plugins are no finding any more.
	scan("no")
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, nil)
	m = byKey()
	if _, ok := m["uploads_php_plugin"]; ok || m["uploads_exec"].Key != "" || m["uploads_php"].Key == "" || m["uploads_php_unknown"].Key == "" {
		t.Fatalf("after locking: %s", h.findingKeys(id))
	}
	var passed []string
	for _, p := range h.security(id).Security.PassedList {
		passed = append(passed, p.Key)
	}
	if !slices.Contains(passed, "uploads_exec") || !slices.Contains(passed, "uploads_php_plugin") {
		t.Fatalf("passed checks: %v", passed)
	}

	// An exception made at one of the upload findings holds for all of them.
	h.must("POST", "/api/security/exceptions", map[string]any{"site_id": id, "key": "uploads_php_unknown", "path": "old-plugin/"}, nil)
	if _, ok := byKey()["uploads_php_unknown"]; ok {
		t.Fatalf("exception did not take: %s", h.findingKeys(id))
	}
	var ex struct {
		Exceptions []app.ScanException `json:"exceptions"`
	}
	h.must("GET", "/api/security/exceptions", nil, &ex)
	if len(ex.Exceptions) != 1 || ex.Exceptions[0].Key != "uploads_php" {
		t.Fatalf("stored exception: %+v", ex.Exceptions)
	}

	// A connector before 0.14 reports files without judgement: all of them count as before.
	f.mu.Lock()
	f.connector = "0.13.1"
	f.scan = map[string]any{"at": time.Now().Unix(), "uploads_checked": true, "uploads_php": []string{"a/b.php"}, "uploads_php_count": 1}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, nil)
	if m = byKey(); m["uploads_php"].Severity != app.SevHigh || len(m["uploads_php"].Files) != 1 || m["uploads_exec"].Key != "" {
		t.Fatalf("older connector: %s", h.findingKeys(id))
	}
}

func TestBackupStateOfSites(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.15.0", ""
	f.security = map[string]bool{"https": true}
	day := int64(86400)
	f.backups = []map[string]any{{"plugin": "backup-one", "name": "Backup One", "last": time.Now().Unix() - 10*day, "ok": true, "remote": true, "schedule": "daily"}}
	id := h.addSite(f, "Alpha", 1, "stable")
	site := func() map[string]any {
		var out struct {
			Site map[string]any `json:"site"`
		}
		h.must("GET", "/api/sites/"+id, nil, &out)
		return out.Site
	}
	findings := func() string {
		var keys []string
		for _, x := range h.security(id).Security.Findings {
			keys = append(keys, x.Key)
		}
		return strings.Join(keys, " ")
	}
	s := site()
	if s["backup_stale"] != true || s["backup_by"] != "Backup One" || s["backup_tools"] != float64(1) {
		t.Fatalf("old backup: %v %v %v", s["backup_stale"], s["backup_by"], s["backup_tools"])
	}
	if !strings.Contains(findings(), "backup_missing") {
		t.Fatalf("findings: %s", findings())
	}
	// Allowing older backups judges all sites again at once.
	h.must("PUT", "/api/settings/monitor", map[string]any{"backup_days": 14}, nil)
	if s := site(); s["backup_stale"] != false || strings.Contains(findings(), "backup_missing") {
		t.Fatalf("14 days: %v %s", s["backup_stale"], findings())
	}
	if status, _ := h.call("PUT", "/api/settings/monitor", map[string]any{"backup_days": 0}, nil); status != 400 {
		t.Fatalf("0 days accepted: %d", status)
	}
	// A connector without backup plugins on the site: nothing to judge, and not marked.
	f.mu.Lock()
	f.backups = []map[string]any{}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if s := site(); s["backup_stale"] != false || s["backup_tools"] != float64(0) {
		t.Fatalf("no plugin: %v %v", s["backup_stale"], s["backup_tools"])
	}
	// An older connector does not report them at all.
	f.mu.Lock()
	f.backups, f.connector = nil, "0.14.0"
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if s := site(); s["backup_tools"] != float64(-1) {
		t.Fatalf("old connector: %v", s["backup_tools"])
	}
}

// The finding about missing security headers is fixed by the connector (0.36): Lighthouse
// switches on what the look from outside missed and shows where every header comes from. When
// that does not help, the finding says why and offers the lines for the hosting provider.
func TestSecurityHeadersFix(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.SetSetting("security_probe_mode", "standard")
	f := newFakeSite(t)
	f.connector, f.themeUpdate = "0.36.0", ""
	f.caps = []string{"inventory", "settings"}
	f.security = map[string]bool{"https": true}
	f.frontHeaders = map[string]string{"X-Frame-Options": "DENY"}
	f.headers = map[string]any{"on": map[string]any{}, "sources": map[string]any{}, "notes": []string{}, "hsts_age": "15552000", "frame_value": "DENY", "method": "auto"}
	id := h.addSite(f, "Alpha", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, nil)
	headers := func() (app.Finding, bool) {
		for _, x := range h.security(id).Security.Findings {
			if x.Key == "headers" {
				return x, true
			}
		}
		return app.Finding{}, false
	}
	hf, ok := headers()
	if !ok || hf.Remedy != "headers" || hf.RemedyLabel != "Beheben" || hf.Blocked != "" || hf.Severity != app.SevLow {
		t.Fatalf("finding: %+v", hf)
	}
	// The site is looked at over plain HTTP here, so HSTS is not part of it.
	sources := map[string]string{}
	for _, s := range hf.Headers {
		sources[s.Name] = s.Source
	}
	if len(hf.Headers) != 4 || sources["X-Frame-Options"] != "upstream" || sources["Referrer-Policy"] != "missing" || sources["Permissions-Policy"] != "missing" || sources["X-Content-Type-Options"] != "missing" {
		t.Fatalf("sources: %+v", hf.Headers)
	}
	if hf.Provider == nil || !strings.Contains(hf.Provider.Apache, `Header always set Referrer-Policy "strict-origin-when-cross-origin"`) || !strings.Contains(hf.Provider.Nginx, `add_header X-Content-Type-Options "nosniff" always;`) || strings.Contains(hf.Provider.Nginx, "X-Frame-Options") {
		t.Fatalf("provider config: %+v", hf.Provider)
	}

	var v secView
	h.must("POST", "/api/sites/"+id+"/security/fix", map[string]any{"key": "headers"}, &v)
	last := f.managed[len(f.managed)-1]
	values := last.Args["values"].(map[string]any)
	if last.Cmd != "settings.set" || len(values) != 3 || values["headers_nosniff"] != true || values["headers_referrer"] != true || values["headers_permissions"] != true || values["headers_frame"] != nil {
		t.Fatalf("switches: %+v", last)
	}
	if v.Message != "Sicherheits-Header eingeschaltet und erneut geprüft." {
		t.Fatalf("message: %q", v.Message)
	}
	if _, still := headers(); still {
		t.Fatalf("finding still open: %s", h.findingKeys(id))
	}
	// The passed check names the origin of every header.
	var passed *app.PassedCheck
	for _, p := range h.security(id).Security.PassedList {
		if p.Key == "headers" {
			passed = &p
		}
	}
	got := []string{}
	if passed != nil {
		for _, s := range passed.Headers {
			got = append(got, s.Name+"="+s.Source)
		}
	}
	if want := "X-Content-Type-Options=htaccess X-Frame-Options=upstream Referrer-Policy=htaccess Permissions-Policy=htaccess"; strings.Join(got, " ") != want {
		t.Fatalf("origin after the fix: %v", got)
	}

	// Headers the connector switched on that still do not arrive: not fixable from here.
	g := newFakeSite(t)
	g.connector, g.themeUpdate = "0.36.0", ""
	g.caps = []string{"inventory", "settings"}
	g.noHeaders = true
	g.headers = map[string]any{"on": map[string]any{}, "sources": map[string]any{}, "notes": []string{"php_missing:nosniff", "evil:<b>", "lost:nope"}, "frame_value": "<script>"}
	gid := h.addSite(g, "Beta", 1, "stable")
	h.must("POST", "/api/sites/"+gid+"/security/check", map[string]any{}, nil)
	h.must("POST", "/api/sites/"+gid+"/security/fix", map[string]any{"key": "headers"}, nil)
	var gf app.Finding
	for _, x := range h.security(gid).Security.Findings {
		if x.Key == "headers" {
			gf = x
		}
	}
	if gf.Blocked != "Der Connector hat die Header eingeschaltet, sie kommen aber nicht an." || gf.Remedy != "" || gf.Severity != app.SevLow {
		t.Fatalf("blocked finding: %+v", gf)
	}
	if len(gf.HeaderNotes) != 1 || gf.HeaderNotes[0] != "X-Content-Type-Options per PHP kommt nicht an; etwas Vorgelagertes entfernt ihn." {
		t.Fatalf("notes: %q", gf.HeaderNotes)
	}
	if gf.Provider == nil || strings.Contains(gf.Provider.Apache, "script") || !strings.Contains(gf.Provider.Apache, `X-Frame-Options "SAMEORIGIN"`) {
		t.Fatalf("provider config takes values from the site: %+v", gf.Provider)
	}

	// An older connector or a site without settings: the reason is named, nothing is offered.
	old := newFakeSite(t)
	old.connector, old.themeUpdate = "0.35.0", ""
	old.caps = []string{"inventory", "settings"}
	oid := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oid+"/security/check", map[string]any{}, nil)
	for _, x := range h.security(oid).Security.Findings {
		if x.Key == "headers" && (x.Remedy != "" || x.Blocked != "Der Connector setzt Sicherheits-Header erst ab Version 0.36.0." || x.Provider == nil) {
			t.Fatalf("old connector: %+v", x)
		}
	}
	if status, code := h.call("POST", "/api/sites/"+oid+"/security/fix", map[string]any{"key": "headers"}, nil); status != 409 || code != "CONNECTOR_TOO_OLD" {
		t.Fatalf("fix with an old connector: %d %s", status, code)
	}
}

// Updates that a plugin hides from WordPress are a finding that names them and the plugin; a site
// that has not looked for updates for days is one as well.
func TestSecurityHiddenUpdates(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.updateWatch = map[string]any{
		"hidden": []map[string]any{{"kind": "plugin", "name": "Demo Forms", "version": "6.1"}, {"kind": "core", "name": "WordPress", "version": "7.2"}},
		"by":     []string{"Demo Notice Hider"},
		"age":    5 * 24 * 3600,
	}
	id := h.addSite(f, "Alpha", 1, "stable")
	h.app.CheckDueSecurity(time.Now())
	found := map[string]app.Finding{}
	for _, x := range h.security(id).Security.Findings {
		found[x.Key] = x
	}
	hidden, stale := found["updates_hidden"], found["updates_stale"]
	if hidden.Severity != app.SevHigh || !strings.Contains(hidden.Detail, "Demo Forms 6.1") || !strings.Contains(hidden.Detail, "WordPress 7.2") || !strings.Contains(hidden.Detail, "Demo Notice Hider") {
		t.Fatalf("hidden updates: %+v (%s)", hidden, h.findingKeys(id))
	}
	if stale.Key == "" || !strings.Contains(stale.Detail, "5 Tagen") {
		t.Fatalf("stale update data: %+v", stale)
	}
	// Nothing hidden and fresh data: both checks are passed.
	f.mu.Lock()
	f.updateWatch = map[string]any{"hidden": []any{}, "by": []any{}, "age": 600}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.app.CheckDueSecurity(time.Now().Add(48 * time.Hour))
	if keys := h.findingKeys(id); strings.Contains(keys, "updates_hidden") || strings.Contains(keys, "updates_stale") {
		t.Fatalf("still reported: %s", keys)
	}
}
