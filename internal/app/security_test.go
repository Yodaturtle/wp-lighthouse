package app

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"slices"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/store"
	"lighthouse/internal/wid"
)

func keysOf(findings []Finding) string {
	var keys []string
	for _, f := range findings {
		keys = append(keys, f.Key+":"+f.Severity)
	}
	return strings.Join(keys, " ")
}

func TestEvaluateSecurity(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	clean := func() secInput {
		return secInput{
			now: now,
			rep: Report{PHPVersion: "8.4.1", Security: map[string]bool{"https": true, "xmlrpc": false, "app_passwords": false, "file_editor": false, "debug_display": false,
				"open_registration": false, "default_admin_name": false, "debug_log": false, "config_writable": false, "auto_updates_off": false,
				"author_pages": false, "config_backup": false, "debug_log_public": false, "dir_listing": false},
				SecurityInfo: &SecurityInfo{DefaultRole: "subscriber", AdminCount: 2},
				Scan:         &ScanResult{At: now.Unix(), CoreChecked: true, UploadsChecked: true}},
			probe:   &ProbeResult{Reachable: true, Level: ProbeStandard},
			wporg:   map[string]store.WPOrgStatus{"seo": {Slug: "seo", LastUpdated: now.Add(-30 * 24 * time.Hour).Unix()}},
			plugins: []store.SitePlugin{{Slug: "seo", Name: "SEO", Active: true, Source: "wporg"}},
			themes:  []store.SiteTheme{{Slug: "a", Name: "A", Active: true}, {Slug: "b", Name: "B"}},
		}
	}
	findings, passed := evaluateSecurity(clean())
	if len(findings) != 0 || len(passed) < 25 {
		t.Fatalf("clean site: %s, passed %d", keysOf(findings), len(passed))
	}

	cases := []struct {
		name   string
		change func(*secInput)
		want   string
		detail string
	}{
		{"no https", func(in *secInput) { in.rep.Security["https"] = false }, "no_https:high", ""},
		{"php without support", func(in *secInput) { in.rep.PHPVersion = "8.1.30" }, "php_eol:high", "PHP 8.1, Unterstützung endete am 31.12.2025"},
		{"very old php", func(in *secInput) { in.rep.PHPVersion = "5.6.40" }, "php_eol:high", ""},
		{"php ending soon", func(in *secInput) { in.rep.PHPVersion = "8.2.20" }, "php_eol_soon:low", "PHP 8.2, Unterstützung endet am 31.12.2026"},
		{"unknown php", func(in *secInput) { in.rep.PHPVersion = "9.1.0" }, "", ""},
		{"modified core", func(in *secInput) { in.rep.Scan.Modified, in.rep.Scan.ModifiedCount = []string{"a.php", "b.php"}, 30 }, "core_modified:high", "a.php, b.php und 28 weitere"},
		{"php in uploads", func(in *secInput) { in.rep.Scan.UploadsPHP, in.rep.Scan.UploadsCount = []string{"x.php"}, 1 }, "uploads_php:high", "x.php"},
		{"registration with rights", func(in *secInput) {
			in.rep.Security["open_registration"], in.rep.SecurityInfo.DefaultRole = true, "administrator"
		}, "registration_role:high", "Standardrolle: administrator"},
		{"plain registration", func(in *secInput) { in.rep.Security["open_registration"] = true }, "open_registration:medium", ""},
		{"xmlrpc confirmed", func(in *secInput) { in.rep.Security["xmlrpc"], in.probe.XMLRPC = true, true }, "xmlrpc:medium", "Von außen erreichbar"},
		{"xmlrpc blocked by the server", func(in *secInput) { in.rep.Security["xmlrpc"] = true }, "", ""},
		{"xmlrpc without a look from outside", func(in *secInput) { in.rep.Security["xmlrpc"], in.probe = true, nil }, "xmlrpc:low", "Nicht von außen geprüft"},
		{"public log replaces the plain one", func(in *secInput) { in.rep.Security["debug_log"], in.rep.Security["debug_log_public"] = true, true }, "debug_log_public:high", "Im Verzeichnis der Seite gefunden"},
		{"listing of the uploads, seen from inside", func(in *secInput) { in.rep.Security["dir_listing"] = true }, "dir_listing:medium", ""},
		{"what attackers ask for counts only from inside", func(in *secInput) {
			in.probe.Full, in.probe.DebugLog, in.probe.DirListing, in.probe.ConfigBackup = true, true, true, "wp-config.php.bak" // result of an earlier full look
		}, "", ""},
		{"log in the default place", func(in *secInput) { in.rep.Security["debug_log"] = true }, "debug_log:low", ""},
		{"standard look: confirmed from outside, the rest from inside", func(in *secInput) {
			in.probe.Full, in.probe.Level, in.probe.XMLRPC, in.probe.RestUsers, in.probe.AuthorEnum = false, ProbeStandard, true, 2, true
			in.probe.ConfigBackup, in.probe.DebugLog, in.probe.DirListing = "wp-config.php.bak", true, true // not asked for in this look
			in.rep.Security["xmlrpc"], in.rep.Security["author_pages"], in.rep.Security["config_backup"] = true, true, false
		}, "author_enum:low rest_users:medium xmlrpc:medium", ""},
		{"gentle look: the site reports from inside", func(in *secInput) {
			in.probe.Level, in.probe.XMLRPC, in.probe.RestUsers = ProbeGentle, true, 3 // stale details of an earlier look do not count
			in.rep.Security["rest_user_listing"], in.rep.Security["author_pages"], in.rep.Security["config_backup"] = true, true, false
		}, "rest_users:low author_enum:low", "Nicht von außen geprüft"},
		{"gentle look: copy of the configuration", func(in *secInput) {
			in.probe.Level = ProbeGentle
			in.rep.Security["rest_user_listing"], in.rep.Security["author_pages"], in.rep.Security["config_backup"] = false, false, true
		}, "config_backup:high", "Im Verzeichnis der Seite gefunden"},
		{"gentle look and an older connector: nothing is assumed", func(in *secInput) {
			in.probe.Level = ProbeGentle
			for _, k := range []string{"author_pages", "config_backup", "debug_log_public", "dir_listing"} {
				delete(in.rep.Security, k)
			}
			in.rep.Security["rest_user_listing"] = true
		}, "", ""},
		{"risky files in the web directory", func(in *secInput) {
			in.rep.Security["exposed_files"], in.rep.SecurityInfo.ExposedFiles = true, []string{".git", "dump.sql"}
		}, "exposed_files:high", ".git, dump.sql"},
		{"php shows errors", func(in *secInput) { in.rep.Security["php_display_errors"] = true }, "php_display_errors:medium", ""},
		{"ai providers set up", func(in *secInput) {
			in.rep.Security["ai_connectors"], in.rep.SecurityInfo.AIConnectors = true, []string{"Provider A", "Provider B"}
		}, "ai_connectors:low", "Provider A, Provider B"},
		{"ai support without providers", func(in *secInput) { in.rep.Security["ai_connectors"] = false }, "", ""},
		{"closed plugin", func(in *secInput) {
			in.wporg["seo"] = store.WPOrgStatus{Slug: "seo", Closed: true, Reason: "Sicherheitsproblem"}
		}, "plugin_closed:high", "SEO (Sicherheitsproblem)"},
		{"abandoned plugin", func(in *secInput) {
			in.wporg["seo"] = store.WPOrgStatus{Slug: "seo", LastUpdated: time.Date(2023, 3, 1, 0, 0, 0, 0, time.UTC).Unix()}
		}, "plugin_abandoned:low", "SEO (zuletzt 03/2023)"},
		{"own plugins are not judged by the directory", func(in *secInput) {
			in.plugins[0].Source = "repository"
			in.wporg["seo"] = store.WPOrgStatus{Slug: "seo", Closed: true}
		}, "", ""},
		{"updates", func(in *secInput) {
			in.rep.CoreUpdate = "7.2"
			in.plugins = append(in.plugins, store.SitePlugin{Slug: "x", Name: "X", Active: true, UpdateVersion: "2"}, store.SitePlugin{Slug: "y", Name: "Y", Active: true, UpdateVersion: "3"})
			in.themes[0].UpdateVersion = "2"
		}, "updates_pending:medium", "WordPress 7.2, 2 Plugins, 1 Theme"},
		{"inactive plugins and themes", func(in *secInput) {
			in.plugins = append(in.plugins, store.SitePlugin{Slug: "x", Name: "Alt"})
			in.themes = append(in.themes, store.SiteTheme{Slug: "c", Name: "C"})
		}, "inactive_plugins:low inactive_themes:low", "Alt"},
		{"many administrators", func(in *secInput) { in.rep.SecurityInfo.AdminCount = 4 }, "many_admins:low", "4 Administratoren"},
		{"certificate", func(in *secInput) { in.site.CertExpiresAt = now.Add(5 * 24 * time.Hour).Unix() }, "cert_expiring:medium", "Gültig bis 25.11.2026"},
		{"rest closed with open plugin routes", func(in *secInput) {
			in.rep.Rest = &RestReport{OnlySignedIn: true, Open: []string{"forms/v1"}, Owners: []RestOwner{
				{Owner: "core", Kind: "core", Name: "WordPress", Namespaces: []string{"wp/v2"}, Routes: 200, Public: 3},
				{Owner: "plugin:forms", Kind: "plugin", Name: "Forms", Namespaces: []string{"forms/v1"}, Routes: 4, Public: 2},
				{Owner: "plugin:child", Kind: "plugin", Name: "Child App", Namespaces: []string{"child/v1"}, Routes: 6, Public: 1},
				{Owner: "plugin:closed", Kind: "plugin", Name: "Closed", Namespaces: []string{"closed/v1"}, Routes: 2, Public: 0}}}
		}, "rest_blocked:low", "Child App"},
		{"rest open", func(in *secInput) {
			in.rep.Rest = &RestReport{OnlySignedIn: false, Owners: []RestOwner{{Owner: "plugin:child", Kind: "plugin", Name: "Child App", Namespaces: []string{"child/v1"}, Routes: 6, Public: 1}}}
		}, "", ""},
		{"outside findings", func(in *secInput) {
			in.probe.RestUsers, in.probe.AuthorEnum, in.probe.MissingHeaders = 1, true, []string{"X-Frame-Options"}
			in.rep.Security["config_backup"], in.rep.Security["dir_listing"] = true, true
		}, "config_backup:high dir_listing:medium author_enum:low rest_users:medium headers:low", "Im Verzeichnis der Seite gefunden"},
	}
	for _, c := range cases {
		in := clean()
		c.change(&in)
		got, _ := evaluateSecurity(in)
		if keysOf(got) != c.want {
			t.Errorf("%s: got %q, want %q", c.name, keysOf(got), c.want)
			continue
		}
		if c.detail != "" && lang.Render(got[0].Detail) != c.detail {
			t.Errorf("%s: detail %q, want %q", c.name, lang.Render(got[0].Detail), c.detail)
		}
	}

	// A connector before 0.8 reports a few facts only; nothing else is judged, nothing is guessed.
	old := secInput{now: now, rep: Report{PHPVersion: "8.4.0", Security: map[string]bool{"https": true, "xmlrpc": true, "file_editor": true, "rest_user_listing": true}}}
	findings, passed = evaluateSecurity(old)
	if keysOf(findings) != "xmlrpc:low file_editor:medium" || len(passed) != 5 {
		t.Fatalf("old connector: %s, passed %v", keysOf(findings), passed)
	}
	// Every check has a name for the list of checks that found nothing.
	for _, key := range passed {
		if checkTopics[key] == "" {
			t.Errorf("check %s has no topic", key)
		}
	}
	all, _ := evaluateSecurity(clean())
	_ = all
	for _, c := range securityChecks {
		if checkTopics[c.Key] == "" && c.Key != "registration_role" && c.Key != "php_eol_soon" {
			t.Errorf("check %s has no topic", c.Key)
		}
	}
	// Every finding comes with its explanation.
	for _, c := range securityChecks {
		if c.Title == "" || c.Why == "" || c.Fix == "" || severityRank[c.Severity] == 0 && c.Severity != SevHigh {
			t.Errorf("check %s is incomplete", c.Key)
		}
	}
}

func TestAISwitchNeedsAConnectorThatKnowsIt(t *testing.T) {
	site := store.Site{ConnectorVersion: "1.0.0", Caps: []string{"settings"}}
	if kind, _ := remedyFor(site, "ai_connectors"); kind != "" {
		t.Fatalf("connector 1.0.0 offers %q", kind)
	}
	site.ConnectorVersion = "1.1.0"
	if kind, label := remedyFor(site, "ai_connectors"); kind != "switch" || label != "@checks.harden_ai" {
		t.Fatalf("connector 1.1.0: %q %q", kind, label)
	}
	if _, label := remedyFor(site, "xmlrpc"); label != "@checks.harden_xmlrpc" {
		t.Fatalf("xmlrpc switch label %q", label)
	}
}

func TestAdvisoryRef(t *testing.T) {
	for _, c := range []struct {
		cves []string
		want string
	}{
		{nil, "WID-SEC-2026-0001"},
		{[]string{"CVE-2026-1111"}, "CVE-2026-1111"},
		{[]string{"CVE-2026-1111", "CVE-2026-2222", "CVE-2026-3333"}, "CVE-2026-1111 +2"},
	} {
		if got := advisoryRef(c.cves, "WID-SEC-2026-0001"); got != c.want {
			t.Fatalf("%v: %q, want %q", c.cves, got, c.want)
		}
	}
}

// A domain name with an umlaut is a valid address. It is kept in the spelling used on the wire.
func TestAddressWithInternationalDomainName(t *testing.T) {
	for raw, want := range map[string]string{
		"https://bücher.example/":         "https://xn--bcher-kva.example",
		"https://BÜCHER.example/shop/":    "https://xn--bcher-kva.example/shop",
		"https://www.müller.example:8443": "https://www.xn--mller-kva.example:8443",
		"https://xn--bcher-kva.example":   "https://xn--bcher-kva.example",
		"https://example.org/":            "https://example.org",
	} {
		u, err := parseHTTPURL(raw)
		if err != nil {
			t.Fatalf("%s rejected: %v", raw, err)
		}
		if got := strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/"); got != want {
			t.Fatalf("%s: %s, want %s", raw, got, want)
		}
	}
	for _, raw := range []string{"https://exa mple.org", "https://-bad-.example", "https://user@bücher.example", "ftp://bücher.example", "https://bü\u200bcher.example/x\x00"} {
		if _, err := parseHTTPURL(raw); err == nil {
			t.Fatalf("%q accepted", raw)
		}
	}
}

func TestBackupsJudgedFromBackupPlugins(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	yes, no := true, false
	day := int64(86400)
	judge := func(days int, tools ...BackupTool) ([]Finding, []string) {
		return evaluateSecurity(secInput{now: now, backupDays: days, rep: Report{Backups: tools}})
	}
	has := func(passed []string, key string) bool {
		for _, k := range passed {
			if k == key {
				return true
			}
		}
		return false
	}

	// Nothing is said about backups when no plugin the connector can read is active.
	f, p := judge(7)
	if len(f) != 0 || has(p, "backup_missing") {
		t.Fatalf("no plugin: %s %v", keysOf(f), p)
	}
	// A recent backup stored elsewhere passes both checks.
	f, p = judge(7, BackupTool{Name: "Backup One", Last: now.Unix() - 2*day, OK: &yes, Remote: &yes})
	if len(f) != 0 || !has(p, "backup_missing") || !has(p, "backup_local") {
		t.Fatalf("recent: %s %v", keysOf(f), p)
	}
	// Too old, only on the web server.
	f, _ = judge(7, BackupTool{Name: "Backup Two", Last: now.Unix() - 9*day, Remote: &no})
	if keysOf(f) != "backup_missing:medium backup_local:low" || !strings.Contains(lang.Render(f[0].Detail), "9 Tagen") {
		t.Fatalf("old: %s %+v", keysOf(f), f)
	}
	// The allowed age is a setting.
	if f, _ = judge(14, BackupTool{Name: "Backup Two", Last: now.Unix() - 9*day, Remote: &yes}); len(f) != 0 {
		t.Fatalf("14 days allowed: %s", keysOf(f))
	}
	// A failed newer run does not count, and is named.
	f, _ = judge(7, BackupTool{Name: "Backup Three", Last: now.Unix() - day, OK: &no}, BackupTool{Name: "Backup Four", Last: now.Unix() - 20*day, OK: &yes})
	if keysOf(f) != "backup_missing:medium" || !strings.Contains(lang.Render(f[0].Detail), "Backup Four") || !strings.Contains(lang.Render(f[0].Detail), "Fehlern (Backup Three)") {
		t.Fatalf("failed run: %s %+v", keysOf(f), f)
	}
	// A plugin without any backup yet; whether it stores elsewhere is not judged then.
	f, _ = judge(7, BackupTool{Name: "Backup Five", Remote: &no})
	if keysOf(f) != "backup_missing:medium" || !strings.HasPrefix(lang.Render(f[0].Detail), "Noch keine Sicherung · Backup Five") {
		t.Fatalf("none: %s %+v", keysOf(f), f)
	}
	if at, by := LatestBackup([]BackupTool{{Name: "A", Last: 5}, {Name: "B", Last: 9, OK: &no}, {Name: "C", Last: 7}}); at != 7 || by != "C" {
		t.Fatalf("latest: %d %s", at, by)
	}
}

func TestLoginTargetsOfPluginPages(t *testing.T) {
	for to, want := range map[string]bool{
		"":                             true,
		"plugins.php":                  true,
		"admin.php?page=demo-overview": true,
		"options-general.php?page=demo-key-config":   true,
		"edit.php?post_type=event&page=event-export": true,
		"admin.php?page=folder/page.php":             true,
		"admin.php?page=a/../../wp-config.php":       false,
		"https://example.com/":                       false,
		"admin.php?page=x&action=delete":             false,
		"../wp-login.php":                            false,
		"admin.php?page=":                            false,
		"Admin.php?page=x":                           false,
	} {
		if got := LoginTarget(to); got != want {
			t.Errorf("%q: %v, want %v", to, got, want)
		}
	}
}

func TestPHPBranchesOfAdvisories(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	// WID-SEC-2026-1793 names PHP <8.4.22 and <8.5.7 only.
	adv := parsedAdvisory{Advisory: store.Advisory{Name: "WID-SEC-2026-1793", Title: "PHP: Mehrere Schwachstellen", Severity: "niedrig", Published: now.Unix(), Released: now.Unix()},
		products: []wid.Product{{Vendor: "Open Source", Name: "PHP", Fixed: []string{"8.4.22", "8.5.7"}}}}
	judge := func(php string) (string, string) {
		hits, covered := matchAdvisories(store.Site{}, Report{PHPVersion: php}, nil, []parsedAdvisory{adv}, now, 180*24*time.Hour)
		if len(hits) > 0 {
			return "affected", hits[0].Detail
		}
		if len(covered) > 0 {
			return "covered", covered[0].FixedIn
		}
		return "", ""
	}
	for php, want := range map[string]string{"8.3.37": "covered", "8.2.30": "covered", "8.4.21": "affected", "8.4.22": "covered", "8.5.6": "affected", "8.1.33": "affected", "7.4.33": "affected"} {
		if got, detail := judge(php); got != want {
			t.Errorf("PHP %s: %s (%s), want %s", php, got, detail, want)
		}
	}
	if _, fixed := judge("8.3.37"); lang.Render(fixed) != "nicht betroffen" {
		t.Errorf("8.3.37 is shown as %q", fixed)
	}
}

func TestTranslationPacksNameOffers(t *testing.T) {
	got := translationPacks(json.RawMessage(`{"translation_list":[{"type":"core","slug":"default","name":"WordPress","language":"de_DE","updated":"2026-11-23 21:11:52"}]}`))
	if len(got) != 1 || lang.Render(got[0]) != "WordPress (de_DE, 23.11.2026)" {
		t.Fatalf("packs: %q", got)
	}
	if translationPacks(json.RawMessage(`{"translation_updates":1}`)) != nil && len(translationPacks(json.RawMessage(`{"translation_updates":1}`))) != 0 {
		t.Fatal("older connectors report no list")
	}
}

// Drop-ins, accounts unused for a long time and open pingbacks are judged from what a connector
// 1.6 reports; an excepted drop-in no longer counts.
func TestCatalogChecks(t *testing.T) {
	rep := Report{
		Security: map[string]bool{"dropins": true, "stale_accounts": true, "pingbacks": true},
		SecurityInfo: &SecurityInfo{
			Dropins: []FindingFile{{Path: "object-cache.php", Owner: "Cache Drop-In", Size: 900}, {Path: "db.php"}},
			Stale:   &StaleAccounts{Days: 180, Count: 2, List: []string{"alt", "gast"}},
		},
	}
	findings, _ := evaluateSecurity(secInput{now: time.Now(), rep: rep})
	got := map[string]Finding{}
	for _, f := range findings {
		got[f.Key] = f
	}
	if d := got["dropins"]; len(d.Files) != 2 || d.Files[0].Owner != "Cache Drop-In" {
		t.Fatalf("drop-ins: %+v", d)
	}
	if _, ok := got["stale_accounts"]; !ok {
		t.Fatal("stale accounts not found")
	}
	if _, ok := got["pingbacks"]; !ok {
		t.Fatal("pingbacks not found")
	}
	findings, passed := evaluateSecurity(secInput{now: time.Now(), rep: rep, except: map[string]map[string]bool{"dropins": {"object-cache.php": true, "db.php": true}}})
	for _, f := range findings {
		if f.Key == "dropins" {
			t.Fatalf("excepted drop-ins still found: %+v", f)
		}
	}
	if !slices.Contains(passed, "dropins") {
		t.Fatalf("passed: %v", passed)
	}
	rep.Security = map[string]bool{"dropins": false, "pingbacks": false}
	_, passed = evaluateSecurity(secInput{now: time.Now(), rep: rep})
	if !slices.Contains(passed, "dropins") || !slices.Contains(passed, "pingbacks") || slices.Contains(passed, "stale_accounts") {
		t.Fatalf("passed without findings: %v", passed)
	}
}
