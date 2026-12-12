package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/wpvuln"
)

// fakeVulnDB answers like the vulnerability database and notes which plugins were asked for.
type fakeVulnDB struct {
	mu    sync.Mutex
	srv   *httptest.Server
	asked []string
	down  map[string]bool
	data  map[string][]map[string]any
}

func vulnEntry(id, title, min, max, maxOp, unfixed, cve, severity string) map[string]any {
	source := []map[string]any{{"id": "feed-" + id, "name": title, "link": "https://advisories.example/" + id, "description": nil, "date": "2026-10-01"}}
	if cve != "" {
		source = append([]map[string]any{{"id": cve, "name": cve, "link": "https://www.cve.org/CVERecord?id=" + cve, "description": "[en] Beschreibung zu " + cve + ".", "date": "2026-10-02"}}, source...)
	}
	var minV, minOp any
	if min != "" {
		minV, minOp = min, "ge"
	}
	var impact any = []any{}
	if severity != "" {
		impact = map[string]any{"cvss3": map[string]any{"score": "8.1", "severity": severity}}
	}
	return map[string]any{"uuid": id, "name": "raw " + title, "description": nil,
		"operator": map[string]any{"min_version": minV, "min_operator": minOp, "max_version": max, "max_operator": maxOp, "unfixed": unfixed, "closed": "0"},
		"source":   source, "impact": impact}
}

func newFakeVulnDB(t *testing.T) *fakeVulnDB {
	f := &fakeVulnDB{down: map[string]bool{}, data: map[string][]map[string]any{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		slug := strings.Trim(strings.TrimPrefix(r.URL.Path, "/plugin/"), "/")
		f.asked = append(f.asked, slug)
		if f.down[slug] {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		list, ok := f.data[slug]
		if !ok {
			w.Write([]byte(`{"error":0,"message":null,"data":{"name":null,"plugin":"` + slug + `","vulnerability":null}}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"error": 0, "message": nil, "data": map[string]any{"name": slug, "plugin": slug, "closed": 0, "vulnerability": list}})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeVulnDB) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]string{}, f.asked...)
	sort.Strings(out)
	return out
}

func TestPluginVulnerabilitiesAreLookedUp(t *testing.T) {
	now := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	db := newFakeVulnDB(t)
	db.data["demo-forms"] = []map[string]any{
		vulnEntry("aaaaaaaaaaaa1111", "Demo Forms < 2.4.0 - Missing Authorization", "", "2.4.0", "lt", "0", "CVE-2026-11111", "high"),
		vulnEntry("bbbbbbbbbbbb2222", "Demo Forms 2.0.0 - 2.2.9 - Stored XSS", "2.0.0", "2.2.9", "le", "0", "", ""),
		vulnEntry("cccccccccccc3333", "Demo Forms < 1.5.0 - Old Issue", "", "1.5.0", "lt", "0", "CVE-2020-00001", "critical"),
	}
	db.data["demo-gallery"] = []map[string]any{vulnEntry("dddddddddddd4444", "Demo Gallery <= 3.1.0 - SQL Injection", "", "3.1.0", "le", "1", "CVE-2026-44444", "critical")}
	db.data["own-plugin"] = []map[string]any{vulnEntry("eeeeeeeeeeee5555", "Same name, other plugin", "", "99.0", "lt", "0", "", "critical")}

	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.app.WPVuln = wpvuln.New(db.srv.URL)
	h.setupAndLogin()
	mail := h.withMail()

	old := newFakeSite(t)
	old.themeUpdate = ""
	old.plugins["demo-forms"], old.plugins["demo-gallery"], old.plugins["own-plugin"], old.plugins["tidy"] = "2.2.0", "3.1.0", "1.0.0", "4.0"
	old.wporg = map[string]string{"demo-forms": "2.4.1", "demo-gallery": "", "tidy": ""}
	oldID := h.addSite(old, "Altstand", 1, "stable")
	current := newFakeSite(t)
	current.themeUpdate = ""
	current.plugins["demo-forms"] = "2.4.1"
	current.wporg = map[string]string{"demo-forms": ""}
	currentID := h.addSite(current, "Aktuell", 1, "stable")

	advisoryFindings := func(id string) map[string]app.Finding {
		t.Helper()
		var detail struct {
			Security struct {
				Findings []app.Finding `json:"findings"`
			} `json:"security"`
		}
		h.must("GET", "/api/sites/"+id, nil, &detail)
		out := map[string]app.Finding{}
		for _, f := range detail.Security.Findings {
			if strings.HasPrefix(f.Key, "advisory:") {
				out[f.Key] = f
			}
		}
		return out
	}

	// Off by default: nothing leaves the instance, not by the round and not by hand.
	h.app.CheckDueSecurity(now)
	if status, _ := h.call("POST", "/api/settings/advisories/sync", map[string]any{}, nil); status != 400 {
		t.Fatalf("sync with both sources switched off: %d", status)
	}
	if got := db.requests(); len(got) != 0 {
		t.Fatalf("asked without the switch: %v", got)
	}

	// Switched on: only plugins from WordPress.org are asked for, each once.
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": false, "keywords": "WordPress, PHP", "mail": true, "plugins": true}, nil)
	var state struct {
		Plugins app.PluginVulnState `json:"plugins"`
	}
	h.must("POST", "/api/settings/advisories/sync", map[string]any{}, &state)
	if got := strings.Join(db.requests(), ","); got != "demo-forms,demo-gallery,tidy" {
		t.Fatalf("asked for: %s", got)
	}
	if !state.Plugins.Enabled || state.Plugins.Plugins != 3 || state.Plugins.Checked != 3 || state.Plugins.Known != 4 || state.Plugins.Error != "" || state.Plugins.LastRun != now.Unix() {
		t.Fatalf("state: %+v", state.Plugins)
	}

	hits := advisoryFindings(oldID)
	if len(hits) != 3 {
		t.Fatalf("findings of the old site: %+v", hits)
	}
	auth := hits["advisory:WPV-aaaaaaaaaaaa"]
	if auth.Severity != app.SevHigh || auth.Title != "Demo Forms < 2.4.0 - Missing Authorization" || auth.Detail != "DEMO-FORMS 2.2.0, behoben ab 2.4.0 · CVE-2026-11111" || auth.Fix != "DEMO-FORMS auf 2.4.0 oder neuer aktualisieren." ||
		auth.Why != "Beschreibung zu CVE-2026-11111." || auth.URL != "https://advisories.example/aaaaaaaaaaaa1111" || auth.Remedy != "job:update.all" || auth.Source != app.SourceAdvisory || auth.Ref != "CVE-2026-11111" {
		t.Fatalf("finding with a fix: %+v", auth)
	}
	// The day of the advisory is its earliest source.
	if auth.Published != time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Unix() || auth.Updated != 0 {
		t.Fatalf("day of the vulnerability: %d %d", auth.Published, auth.Updated)
	}
	xss := hits["advisory:WPV-bbbbbbbbbbbb"]
	if xss.Severity != app.SevMedium || xss.Detail != "DEMO-FORMS 2.2.0, betroffen bis 2.2.9" || xss.Fix != "DEMO-FORMS auf eine Version nach 2.2.9 aktualisieren." || xss.Remedy != "job:update.all" || xss.Ref != "" {
		t.Fatalf("finding with an inclusive bound: %+v", xss)
	}
	open := hits["advisory:WPV-dddddddddddd"]
	if open.Severity != app.SevHigh || open.Detail != "DEMO-GALLERY 3.1.0, noch nicht behoben · CVE-2026-44444" || !strings.Contains(open.Fix, "keine korrigierte Version") || open.Remedy != "" {
		t.Fatalf("finding without a fix: %+v", open)
	}
	if got := advisoryFindings(currentID); len(got) != 0 {
		t.Fatalf("findings of the current site: %+v", got)
	}

	// The list of advisories shows them with CVE, description and the affected sites.
	var list struct {
		Advisories []struct {
			Name      string   `json:"name"`
			Title     string   `json:"title"`
			Summary   string   `json:"summary"`
			Published int64    `json:"published"`
			CVEs      []string `json:"cves"`
			Affected  []struct {
				Site string `json:"site"`
			} `json:"affected"`
		} `json:"advisories"`
		Plugins bool `json:"plugins"`
		State   struct {
			Plugins app.PluginVulnState `json:"plugins"`
		} `json:"state"`
	}
	h.must("GET", "/api/advisories", nil, &list)
	found := false
	for _, a := range list.Advisories {
		if a.Name == "WPV-aaaaaaaaaaaa" {
			found = len(a.CVEs) == 1 && a.CVEs[0] == "CVE-2026-11111" && a.Summary != "" && a.Published == time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).Unix() && len(a.Affected) == 1 && a.Affected[0].Site == "Altstand"
		}
	}
	if !found || len(list.Advisories) != 3 || !list.Plugins || list.State.Plugins.Known != 4 {
		t.Fatalf("list of advisories: %+v", list)
	}

	// The first reading is the past, not news: no mail. A second run within the day asks nothing.
	if h.app.SyncPluginVulns(context.Background(), now.Add(time.Hour), 500) || len(db.requests()) != 3 {
		t.Fatalf("asked again within a day: %v", db.requests())
	}
	time.Sleep(200 * time.Millisecond)
	if n := len(mail.Messages()); n != 0 {
		t.Fatalf("%d mails after the first reading", n)
	}

	// A day later: a new entry hits the current site. That is news, and a severe one is mailed.
	now = now.Add(25 * time.Hour)
	db.mu.Lock()
	db.data["demo-forms"] = append(db.data["demo-forms"], vulnEntry("ffffffffffff6666", "Demo Forms <= 2.4.1 - Remote Code Execution", "", "2.4.1", "le", "0", "CVE-2026-66666", "critical"))
	db.down["demo-gallery"] = true
	db.mu.Unlock()
	h.app.CheckDueSecurity(now)
	if got := advisoryFindings(currentID); len(got) != 1 || got["advisory:WPV-ffffffffffff"].Severity != app.SevHigh {
		t.Fatalf("new entry on the current site: %+v", got)
	}
	msgs := mail.Wait(1, 5*time.Second)
	if raw, _ := json.Marshal(msgs); len(msgs) == 0 || !strings.Contains(string(raw), "Remote Code Execution") {
		t.Fatalf("mail about the new finding: %s", raw)
	}
	// The plugin whose lookup failed keeps what was known, and the state says so.
	if got := advisoryFindings(oldID); got["advisory:WPV-dddddddddddd"].Key == "" || len(got) != 4 {
		t.Fatalf("after a failed lookup: %+v", got)
	}
	if st := h.app.PluginVulnState(); st.Error == "" || st.Checked != 2 || st.Plugins != 3 {
		t.Fatalf("state after a failed lookup: %+v", st)
	}
	// It is asked again after an hour, not in every round.
	before := len(db.requests())
	h.app.SyncPluginVulns(context.Background(), now.Add(10*time.Minute), 500)
	if len(db.requests()) != before {
		t.Fatal("failed lookup repeated at once")
	}
	db.mu.Lock()
	db.down["demo-gallery"] = false
	db.mu.Unlock()
	h.app.SyncPluginVulns(context.Background(), now.Add(61*time.Minute), 500)
	if st := h.app.PluginVulnState(); len(db.requests()) != before+1 || st.Error != "" || st.Checked != 3 {
		t.Fatalf("retry after an hour: %d requests, %+v", len(db.requests())-before, st)
	}

	// An update that leaves the range closes the finding without another lookup.
	old.mu.Lock()
	old.plugins["demo-forms"] = "2.4.2"
	old.wporg["demo-forms"] = ""
	old.mu.Unlock()
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	if got := advisoryFindings(oldID); len(got) != 1 || got["advisory:WPV-dddddddddddd"].Key == "" {
		t.Fatalf("after the update: %+v", got)
	}

	// A plugin that is gone from every site is forgotten; a round has a limit.
	old.mu.Lock()
	delete(old.plugins, "demo-gallery")
	for i := 0; i < 20; i++ {
		slug := fmt.Sprintf("extra-%02d", i)
		old.plugins[slug], old.wporg[slug] = "1.0", ""
	}
	old.mu.Unlock()
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	before = len(db.requests())
	now = now.Add(2 * time.Hour)
	h.app.CheckDueSecurity(now)
	if n := len(db.requests()) - before; n != 15 {
		t.Fatalf("lookups in one round: %d", n)
	}
	if got := advisoryFindings(oldID); len(got) != 0 {
		t.Fatalf("after removing the plugin: %+v", got)
	}
	if st := h.app.PluginVulnState(); st.Plugins != 22 || st.Checked != 17 {
		t.Fatalf("state during the rounds: %+v", st)
	}

	// Only an administrator changes the setting; switching off forgets everything read.
	h.must("POST", "/api/users", map[string]any{"username": "leserin", "password": "ein-langes-passwort-zum-lesen", "restricted": true}, nil)
	reader := h.as("leserin", "ein-langes-passwort-zum-lesen")
	if status, _ := reader.call("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "PHP", "plugins": false}, nil); status != 403 {
		t.Fatalf("setting changed without the right: %d", status)
	}
	if status, _ := reader.call("POST", "/api/settings/advisories/sync", map[string]any{}, nil); status != 403 {
		t.Fatalf("lookup started without the right: %d", status)
	}
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": false, "keywords": "WordPress, PHP", "plugins": false}, nil)
	if got := advisoryFindings(currentID); len(got) != 0 {
		t.Fatalf("after switching off: %+v", got)
	}
	if st := h.app.PluginVulnState(); st.Enabled || st.Known != 0 || st.LastRun != 0 {
		t.Fatalf("state after switching off: %+v", st)
	}
	before = len(db.requests())
	h.app.CheckDueSecurity(now.Add(48 * time.Hour))
	if len(db.requests()) != before {
		t.Fatal("asked after switching off")
	}
	for _, slug := range db.requests() {
		if slug == "own-plugin" || slug == "hello" {
			t.Fatalf("a plugin that is not from WordPress.org was asked for: %v", db.requests())
		}
	}
}
