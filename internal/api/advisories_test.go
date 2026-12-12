package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/wid"
)

// fakeWID serves the fixtures of the advisory service. The list can be switched off to
// force the fallback to the RSS feed, and entries can be added.
type fakeWID struct {
	mu       sync.Mutex
	srv      *httptest.Server
	listDown bool
	extra    []map[string]any
	requests map[string]int
}

func newFakeWID(t *testing.T) *fakeWID {
	f := &fakeWID{requests: map[string]int{}}
	read := func(name string) []byte {
		raw, err := os.ReadFile("../wid/testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests[r.URL.Path]++
		switch {
		case r.URL.Path == "/content/public/securityAdvisory":
			if f.listDown {
				http.Error(w, "down", 500)
				return
			}
			var doc map[string]any
			json.Unmarshal(read("list.json"), &doc)
			content := doc["content"].([]any)
			for _, e := range f.extra {
				content = append([]any{e}, content...)
			}
			doc["content"] = content
			json.NewEncoder(w).Encode(doc)
		case r.URL.Path == "/content/public/securityAdvisory/rss":
			w.Write(read("feed.xml"))
		case r.URL.Path == "/.well-known/csaf/white/index.txt":
			w.Write([]byte("2019/wid-sec-w-2026-9002.json\n2026/wid-sec-w-2026-4684.json\nkein Eintrag\n"))
		case r.URL.Path == "/.well-known/csaf/white/2019/wid-sec-w-2026-9002.json":
			w.Write(read("csaf-2026-4684.json")) // filed under the year of its first release
		case strings.HasPrefix(r.URL.Path, "/.well-known/csaf/white/2026/wid-sec-w-2026-"):
			name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/.well-known/csaf/white/2026/wid-sec-w-"), ".json")
			if name == "2026-9001" {
				name = "2026-4684" // the added entry reuses the content of a real one
			}
			raw, err := os.ReadFile("../wid/testdata/csaf-" + name + ".json")
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Write(raw)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type advisoryList struct {
	Advisories []struct {
		Name     string `json:"name"`
		Title    string `json:"title"`
		Severity string `json:"severity"`
		URL      string `json:"url"`
		Affected []struct {
			Site     string `json:"site"`
			Detail   string `json:"detail"`
			Decision string `json:"decision"`
		} `json:"affected"`
		Covered []struct {
			Site    string `json:"site"`
			Product string `json:"product"`
			Version string `json:"version"`
			FixedIn string `json:"fixed_in"`
		} `json:"covered"`
	} `json:"advisories"`
	State struct {
		Count      int    `json:"count"`
		Error      string `json:"error"`
		Backfilled bool   `json:"backfilled"`
	} `json:"state"`
}

func TestAdvisoriesMatchInstalledVersions(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	service := newFakeWID(t)
	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.app.WID = wid.New(service.srv.URL)
	h.setupAndLogin()
	mail := h.withMail()

	old := newFakeSite(t)
	old.wpVersion, old.phpVersion, old.coreUpdate, old.themeUpdate = "7.1.4", "8.3.6", "7.1.5", ""
	old.plugins["royal-elementor-addons"], old.active["royal-elementor-addons"] = "1.6.0", true
	oldID := h.addSite(old, "Altstand", 1, "stable")
	current := newFakeSite(t)
	current.wpVersion, current.phpVersion, current.themeUpdate = "7.1.5", "8.3.37", ""
	currentID := h.addSite(current, "Aktuell", 1, "stable")

	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "WordPress, PHP", "mail": true}, nil)
	if !h.app.SyncAdvisories(context.Background(), now) {
		t.Fatal("first run stored nothing")
	}
	var list advisoryList
	h.must("GET", "/api/advisories", nil, &list)
	names := map[string]int{}
	for i, a := range list.Advisories {
		names[a.Name] = i + 1
	}
	// Kept: WordPress, PHP and the plugin installed on a site. Not kept: PhpStorm, phpMyAdmin, IntelliJ.
	if len(list.Advisories) != 3 || names["WID-SEC-2026-4684"] == 0 || names["WID-SEC-2026-4667"] == 0 || names["WID-SEC-2026-4593"] == 0 || !list.State.Backfilled || list.State.Error != "" {
		t.Fatalf("stored advisories: %v state=%+v", names, list.State)
	}
	php := list.Advisories[names["WID-SEC-2026-4684"]-1]
	if php.Severity != app.SevHigh || len(php.Affected) != 1 || php.Affected[0].Site != "Altstand" || php.Affected[0].Detail != "PHP 8.3.6, behoben ab 8.3.37 · WID-SEC-2026-4684" ||
		len(php.Covered) != 1 || php.Covered[0].Site != "Aktuell" || php.Covered[0].FixedIn != "8.3.37" || !strings.Contains(php.URL, "WID-SEC-2026-4684") {
		t.Fatalf("PHP advisory: %+v", php)
	}
	wp := list.Advisories[names["WID-SEC-2026-4667"]-1]
	if len(wp.Affected) != 1 || wp.Affected[0].Site != "Altstand" || len(wp.Covered) != 1 || wp.Covered[0].Version != "7.1.5" {
		t.Fatalf("WordPress advisory: %+v", wp)
	}
	if plugin := list.Advisories[names["WID-SEC-2026-4593"]-1]; len(plugin.Affected) != 1 || !strings.Contains(plugin.Affected[0].Detail, "1.6.0, behoben ab 1.7.1071") || len(plugin.Covered) != 0 {
		t.Fatalf("plugin advisory: %+v", plugin)
	}

	// On the site the hits are findings with a way to fix them; the covered ones are listed apart.
	var detail struct {
		Security struct {
			Findings []app.Finding       `json:"findings"`
			Covered  []app.AdvisoryMatch `json:"covered"`
		} `json:"security"`
	}
	h.must("GET", "/api/sites/"+oldID, nil, &detail)
	byKey := map[string]app.Finding{}
	for _, f := range detail.Security.Findings {
		byKey[f.Key] = f
	}
	core := byKey["advisory:WID-SEC-2026-4667"]
	if core.Severity != app.SevHigh || core.Remedy != "job:core.update" || core.URL == "" || core.Why == "" || !strings.Contains(core.Fix, "WordPress auf 7.1.5") || len(detail.Security.Covered) != 0 {
		t.Fatalf("finding of the affected site: %+v covered=%v", core, detail.Security.Covered)
	}
	// An advisory says where it comes from and which number it is known by; a check of the hardening does not.
	for key, f := range byKey {
		fromAdvisory := strings.HasPrefix(key, "advisory:")
		if fromAdvisory != (f.Source == app.SourceAdvisory) || fromAdvisory != (f.Ref != "") {
			t.Fatalf("source of %s: %q %q", key, f.Source, f.Ref)
		}
		if fromAdvisory && !strings.HasPrefix(f.Ref, "CVE-") && f.Ref != strings.TrimPrefix(key, "advisory:") {
			t.Fatalf("reference of %s: %q", key, f.Ref)
		}
	}
	// The finding carries the day the advisory came out and, for a later revision, the day of that.
	released := time.Date(2026, 11, 18, 23, 0, 0, 0, time.UTC).Unix()
	if f := byKey["advisory:WID-SEC-2026-4684"]; f.Published != released || f.Updated != time.Date(2026, 11, 20, 12, 27, 1, 0, time.UTC).Unix() {
		t.Fatalf("days of the revised advisory: %d %d", f.Published, f.Updated)
	}
	if f := byKey["advisory:WID-SEC-2026-4667"]; f.Published != released || f.Updated != 0 {
		t.Fatalf("days of the new advisory: %d %d", f.Published, f.Updated)
	}
	for key, f := range byKey {
		if !strings.HasPrefix(key, "advisory:") && (f.Published != 0 || f.Updated != 0) {
			t.Fatalf("check of the hardening with an advisory day: %+v", f)
		}
	}
	var days struct {
		Advisories []struct {
			Name      string `json:"name"`
			Published int64  `json:"published"`
			Updated   int64  `json:"updated"`
		} `json:"advisories"`
	}
	h.must("GET", "/api/advisories", nil, &days)
	for _, a := range days.Advisories {
		if a.Name == "WID-SEC-2026-4684" && (a.Published != released || a.Updated == 0) || a.Name == "WID-SEC-2026-4667" && (a.Published != released || a.Updated != 0) {
			t.Fatalf("days in the list of advisories: %+v", a)
		}
	}
	if !strings.Contains(byKey["advisory:WID-SEC-2026-4684"].Fix, "Distribution") {
		t.Fatalf("PHP finding lacks the note about distribution packages: %+v", byKey["advisory:WID-SEC-2026-4684"])
	}
	h.must("GET", "/api/sites/"+currentID, nil, &detail)
	for _, f := range detail.Security.Findings {
		if strings.HasPrefix(f.Key, "advisory:") {
			t.Fatalf("patched site has an advisory finding: %+v", f)
		}
	}
	if len(detail.Security.Covered) != 2 {
		t.Fatalf("covered advisories of the patched site: %+v", detail.Security.Covered)
	}

	// Decisions: an advisory can be accepted or set aside, but not "confirmed".
	if status, _ := h.call("POST", "/api/sites/"+oldID+"/security/decide", map[string]any{"key": "advisory:WID-SEC-2026-4684", "decision": "confirmed"}, nil); status != 400 {
		t.Fatalf("automatic finding confirmed by hand: %d", status)
	}
	h.must("POST", "/api/sites/"+oldID+"/security/decide", map[string]any{"key": "advisory:WID-SEC-2026-4684", "decision": "irrelevant", "note": "Paket der Distribution"}, nil)
	h.must("GET", "/api/advisories", nil, &list)
	for _, a := range list.Advisories {
		if a.Name == "WID-SEC-2026-4684" && (len(a.Affected) != 1 || a.Affected[0].Decision != "irrelevant") {
			t.Fatalf("decision not shown at the advisory: %+v", a.Affected)
		}
	}
	stranger := h.asOIDCUser("fremd", auth.Grants{Groups: map[int64]int{99: auth.LevelManage}})
	stranger.must("GET", "/api/advisories", nil, &list)
	for _, a := range list.Advisories {
		if len(a.Affected)+len(a.Covered) != 0 {
			t.Fatalf("sites of other groups shown: %+v", a)
		}
	}

	// A second run fetches nothing again. The first one sent no mail: reading the history is not news.
	before := service.requests["/.well-known/csaf/white/2026/wid-sec-w-2026-4684.json"]
	if h.app.SyncAdvisories(context.Background(), now.Add(20*time.Minute)) || service.requests["/.well-known/csaf/white/2026/wid-sec-w-2026-4684.json"] != before {
		t.Fatal("unchanged advisories fetched again")
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(mail.Messages()); n != 0 {
		t.Fatalf("%d mails after reading the history", n)
	}
	// A new advisory is announced with the sites it hits.
	service.mu.Lock()
	service.extra = []map[string]any{{"name": "WID-SEC-2026-9001", "title": "PHP: Neue Schwachstelle", "classification": "kritisch", "status": "NEU",
		"published": now.Add(30 * time.Minute).Format(time.RFC3339), "productNames": []string{"Open Source PHP"}}}
	service.mu.Unlock()
	if !h.app.SyncAdvisories(context.Background(), now.Add(40*time.Minute)) {
		t.Fatal("new advisory not stored")
	}
	msgs := mail.Wait(1, 5*time.Second)
	if len(msgs) != 1 {
		t.Fatalf("expected one mail about the new advisory, got %d", len(msgs))
	}
	if raw, _ := json.Marshal(msgs[0]); !strings.Contains(string(raw), "Schwachstellenmeldung") || !strings.Contains(string(raw), "Betroffen: Altstand") {
		t.Fatalf("mail: %s", raw)
	}

	// Other keywords: the selection is rebuilt.
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "phpMyAdmin", "mail": false}, nil)
	h.app.SyncAdvisories(context.Background(), now.Add(50*time.Minute))
	h.must("GET", "/api/advisories", nil, &list)
	got := []string{}
	for _, a := range list.Advisories {
		got = append(got, a.Name)
	}
	if strings.Join(got, ",") != "WID-SEC-2026-4593,WID-SEC-2026-4278" && strings.Join(got, ",") != "WID-SEC-2026-4278,WID-SEC-2026-4593" {
		t.Fatalf("after changing the keywords: %v", got)
	}
	if status, _ := h.call("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "x"}, nil); status != 400 {
		t.Fatalf("one-letter keyword accepted: %d", status)
	}
}

func TestAdvisoriesFallBackToFeedAndExpire(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	service := newFakeWID(t)
	service.listDown = true
	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.app.WID = wid.New(service.srv.URL)
	h.setupAndLogin()
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "PHP"}, nil)
	h.app.SyncAdvisories(context.Background(), now)
	var list advisoryList
	h.must("GET", "/api/advisories", nil, &list)
	// The feed names two advisories about PHP; the service has details for one of them.
	if len(list.Advisories) != 2 || list.Advisories[0].Name != "WID-SEC-2026-4684" || list.Advisories[1].Name != "WID-SEC-2026-4145" || list.State.Backfilled || list.State.Error != "" {
		t.Fatalf("fallback to the feed: %+v", list)
	}
	// Half a year later the advisory is gone.
	h.app.SyncAdvisories(context.Background(), now.Add(200*24*time.Hour))
	h.must("GET", "/api/advisories", nil, &list)
	if len(list.Advisories) != 0 {
		t.Fatalf("old advisories kept: %+v", list.Advisories)
	}
}

func TestManualChecksAndDecisions(t *testing.T) {
	// Decisions are stamped with the real time, so the test clock starts there.
	now := time.Now().UTC().Truncate(time.Minute)
	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.setupAndLogin()
	f := newFakeSite(t)
	f.themeUpdate, f.phpVersion = "", "9.0" // a version without a known end of support, so the test does not age
	f.security = map[string]bool{"https": true, "file_editor": true, "debug_display": false}
	id := h.addSite(f, "Alpha", 1, "stable")

	type view struct {
		Site struct {
			SecurityFindings int `json:"security_findings"`
		} `json:"site"`
		Security struct {
			Findings   []app.Finding     `json:"findings"`
			PassedList []app.PassedCheck `json:"passed_list"`
		} `json:"security"`
	}
	get := func() (view, map[string]app.Finding) {
		var v view
		h.must("GET", "/api/sites/"+id, nil, &v)
		m := map[string]app.Finding{}
		for _, x := range v.Security.Findings {
			m[x.Key] = x
		}
		return v, m
	}
	v, m := get()
	if !m["manual_mfa"].Manual || m["manual_mfa"].Accepted || m["manual_backup"].Severity != app.SevAdvice || v.Site.SecurityFindings != 1 {
		t.Fatalf("manual checks: %+v (%d)", m["manual_mfa"], v.Site.SecurityFindings)
	}
	topics := map[string]string{}
	for _, p := range v.Security.PassedList {
		topics[p.Key] = p.Title
	}
	if topics["no_https"] != "Die Seite wird ausschließlich über HTTPS ausgeliefert" || topics["debug_display"] == "" || topics["file_editor"] != "" {
		t.Fatalf("list of passed checks: %v", topics)
	}

	// The three decisions are told apart; what Lighthouse checks itself cannot be confirmed by hand.
	decide := func(key, decision, note string) (int, string) {
		return h.call("POST", "/api/sites/"+id+"/security/decide", map[string]any{"key": key, "decision": decision, "note": note}, nil)
	}
	if status, _ := decide("file_editor", "confirmed", ""); status != 400 {
		t.Fatalf("automatic check confirmed by hand: %d", status)
	}
	if status, _ := decide("manual_mfa", "geprueft", ""); status != 400 {
		t.Fatalf("unknown decision: %d", status)
	}
	for key, decision := range map[string]string{"manual_mfa": "confirmed", "manual_backup": "accepted", "file_editor": "irrelevant"} {
		if status, code := decide(key, decision, "Notiz "+key); status != 200 {
			t.Fatalf("decide %s: %d %s", key, status, code)
		}
	}
	v, m = get()
	if m["manual_mfa"].Decision != "confirmed" || m["manual_backup"].Decision != "accepted" || m["file_editor"].Decision != "irrelevant" || !m["file_editor"].Accepted ||
		m["manual_mfa"].AcceptedBy != "admin" || m["manual_mfa"].Note != "Notiz manual_mfa" || v.Site.SecurityFindings != 0 {
		t.Fatalf("decisions: %+v (%d)", m, v.Site.SecurityFindings)
	}
	// Several findings at once, also across sites; rights are checked per site.
	var bulk struct {
		Changed int      `json:"changed"`
		Failed  []string `json:"failed"`
	}
	h.must("POST", "/api/security/decide", map[string]any{"decision": "irrelevant", "note": "zentral geregelt",
		"items": []map[string]any{{"site_id": id, "key": "manual_login"}, {"site_id": id, "key": "manual_accounts"}, {"site_id": id, "key": "gibtsnicht"}}}, &bulk)
	if bulk.Changed != 2 || len(bulk.Failed) != 1 {
		t.Fatalf("bulk decision: %+v", bulk)
	}
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	reader.must("POST", "/api/security/decide", map[string]any{"decision": "accepted", "items": []map[string]any{{"site_id": id, "key": "manual_login"}}}, &bulk)
	if bulk.Changed != 0 || len(bulk.Failed) != 1 {
		t.Fatalf("reader decided: %+v", bulk)
	}
	if v, _ = get(); v.Site.SecurityFindings != 0 {
		t.Fatalf("open findings after deciding everything: %d", v.Site.SecurityFindings)
	}

	// A confirmation by hand holds for a year, the other decisions stay.
	now = now.Add(366 * 24 * time.Hour)
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	v, m = get()
	if m["manual_mfa"].Accepted || !strings.Contains(m["manual_mfa"].Detail, "abgelaufen") || m["manual_backup"].Decision != "accepted" || v.Site.SecurityFindings != 0 {
		t.Fatalf("after a year: %+v (%d)", m["manual_mfa"], v.Site.SecurityFindings)
	}
	_, audit := h.get("/api/audit")
	if !strings.Contains(audit, "Von Hand bestätigt: manual_mfa") || !strings.Contains(audit, "Nicht relevant: file_editor") || !strings.Contains(audit, "Risiko akzeptiert: manual_backup") {
		t.Fatalf("audit: %s", audit)
	}
}

func TestBulkSecurityCheck(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	a, b := newFakeSite(t), newFakeSite(t)
	a.connector, b.connector = "0.8.0", "0.7.0"
	idA := h.addSite(a, "A", 1, "stable")
	idB := h.addSite(b, "B", 1, "stable")
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "security.check", "site_ids": []string{idA, idB}}, &job)
	done := h.waitJob(job.ID)
	if done.OK != 2 || len(done.Items) != 2 || a.scansAsked == 0 || b.scansAsked != 0 || !strings.Contains(done.Title, "Scan") {
		t.Fatalf("bulk check: %+v a=%v b=%v", done, a.reportArgs, b.reportArgs)
	}
}

func TestAdvisoriesFiledElsewhereOrWithoutDetails(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	service := newFakeWID(t)
	entry := func(name, title string) map[string]any {
		return map[string]any{"name": name, "title": title, "classification": "hoch", "status": "UPDATE", "published": now.Add(-time.Hour).Format(time.RFC3339), "productNames": []string{"Open Source PHP"}}
	}
	service.extra = []map[string]any{entry("WID-SEC-2026-9002", "PHP: Ältere Meldung"), entry("WID-SEC-2026-9003", "PHP: Meldung ohne Einzelheiten")}
	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.app.WID = wid.New(service.srv.URL)
	h.setupAndLogin()
	old := newFakeSite(t)
	old.phpVersion, old.themeUpdate = "8.3.6", ""
	h.addSite(old, "Altstand", 1, "stable")
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "PHP"}, nil)
	h.app.SyncAdvisories(context.Background(), now)
	var list advisoryList
	h.must("GET", "/api/advisories", nil, &list)
	found := map[string]int{}
	for _, a := range list.Advisories {
		found[a.Name] = len(a.Affected) + 1
	}
	// The one filed under another year is found through the directory and matched; the one
	// without details is listed, matches nothing and is no error.
	if found["WID-SEC-2026-9002"] != 2 || found["WID-SEC-2026-9003"] != 1 || found["WID-SEC-2026-4684"] != 2 || list.State.Error != "" {
		t.Fatalf("advisories: %v state=%+v", found, list.State)
	}
	if n := service.requests["/.well-known/csaf/white/index.txt"]; n != 1 {
		t.Fatalf("directory read %d times", n)
	}
}
