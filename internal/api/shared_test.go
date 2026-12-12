package api_test

import (
	"strings"
	"testing"
	"time"
)

type sharedFinding struct {
	Key        string `json:"key"`
	Accepted   bool   `json:"accepted"`
	Decision   string `json:"decision"`
	AcceptedBy string `json:"accepted_by"`
	DecidedIn  string `json:"decided_in"`
}

func (h *harness) findingsOf(id string) (map[string]sharedFinding, string, string) {
	h.t.Helper()
	var detail struct {
		Security struct {
			Findings  []sharedFinding `json:"findings"`
			ProbeMode string          `json:"probe_mode"`
			ProbeFrom string          `json:"probe_from"`
		} `json:"security"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	out := map[string]sharedFinding{}
	for _, f := range detail.Security.Findings {
		out[f.Key] = f
	}
	return out, detail.Security.ProbeMode, detail.Security.ProbeFrom
}

// sharedNow waits until the site holds the notes of this instance and returns them.
func sharedNow(t *testing.T, f *fakeSite, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	for i := 0; i < 100; i++ {
		f.mu.Lock()
		args := f.sharedArgs
		f.mu.Unlock()
		if args != nil && ok(args) {
			return args
		}
		time.Sleep(30 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t.Fatalf("the site did not get the expected notes: %v", f.sharedArgs)
	return nil
}

func decisionKeys(args map[string]any) []string {
	var out []string
	list, _ := args["decisions"].([]any)
	for _, d := range list {
		m, _ := d.(map[string]any)
		out = append(out, m["key"].(string)+"="+m["decision"].(string))
	}
	return out
}

func TestSharedSecurityNotes(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.24.0"
	f.uid = "0d8f3c2e-1111-4222-8333-944445555666"
	id := h.addSite(f, "Geteilt", 1, "stable")

	// An own decision is left on the site.
	h.must("POST", "/api/sites/"+id+"/security/decide", map[string]any{"key": "manual_mfa", "decision": "confirmed", "note": "zentral"}, nil)
	sharedNow(t, f, func(a map[string]any) bool { return strings.Join(decisionKeys(a), ",") == "manual_mfa=confirmed" })

	// What another instance left applies here, named with that instance; so does its probe.
	at := time.Now().Unix()
	f.mu.Lock()
	f.sharedOthers = []map[string]any{{
		"instance": "Partner", "at": at, "probe": "gentle",
		"decisions":  []map[string]any{{"key": "manual_backup", "decision": "confirmed", "note": "Rücksicherung geprüft", "by": "anna", "at": at}, {"key": "manual_login", "decision": "intended", "by": "anna", "at": at}},
		"exceptions": []map[string]any{{"key": "uploads_php", "path": "wp-content/uploads/demo-cookies/", "note": "Cache", "by": "anna", "at": at}},
	}}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	found, probe, from := h.findingsOf(id)
	if b := found["manual_backup"]; !b.Accepted || b.Decision != "confirmed" || b.DecidedIn != "Partner" || b.AcceptedBy != "anna" {
		t.Fatalf("decision of the other instance not applied: %+v", b)
	}
	if m := found["manual_mfa"]; !m.Accepted || m.DecidedIn != "" {
		t.Fatalf("own decision lost: %+v", m)
	}
	if probe != "gentle" || from != "Partner" {
		t.Fatalf("probe of the other instance: %q %q", probe, from)
	}
	// Decisions taken over are not handed on as own ones.
	sharedNow(t, f, func(a map[string]any) bool { return strings.Join(decisionKeys(a), ",") == "manual_mfa=confirmed" })

	// Opening it here sets it aside for this instance, until the other instance decides again.
	h.must("POST", "/api/sites/"+id+"/security/decide", map[string]any{"key": "manual_backup", "decision": ""}, nil)
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if found, _, _ = h.findingsOf(id); found["manual_backup"].Accepted {
		t.Fatalf("set aside decision applied again: %+v", found["manual_backup"])
	}
	f.mu.Lock()
	f.sharedOthers[0]["decisions"] = []map[string]any{{"key": "manual_backup", "decision": "accepted", "by": "bernd", "at": at + 100}}
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if found, _, _ = h.findingsOf(id); !found["manual_backup"].Accepted || found["manual_backup"].AcceptedBy != "bernd" {
		t.Fatalf("a newer decision of the other instance applies again: %+v", found["manual_backup"])
	}

	// The exceptions of the other instance are listed and can be set aside here.
	var ex struct {
		Foreign []struct {
			Key, Path, Instance string
			Ignored             bool
		} `json:"foreign"`
	}
	h.must("GET", "/api/sites/"+id+"/security/exceptions", nil, &ex)
	if len(ex.Foreign) != 1 || ex.Foreign[0].Path != "wp-content/uploads/demo-cookies/" || ex.Foreign[0].Instance != "Partner" || ex.Foreign[0].Ignored {
		t.Fatalf("foreign exceptions: %+v", ex.Foreign)
	}
	h.must("POST", "/api/sites/"+id+"/security/foreign-exception", map[string]any{"key": "uploads_php", "path": "wp-content/uploads/demo-cookies/", "ignore": true}, nil)
	h.must("GET", "/api/sites/"+id+"/security/exceptions", nil, &ex)
	if !ex.Foreign[0].Ignored {
		t.Fatalf("exception not set aside: %+v", ex.Foreign)
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/security/foreign-exception", map[string]any{"key": "uploads_php", "path": "/etc/", "ignore": true}, nil); status != 400 {
		t.Fatalf("an exception that is not on the site: %d", status)
	}

	// Resetting: own decisions and exceptions are gone, those of the other instance set aside, a scan follows.
	h.must("POST", "/api/security/exceptions", map[string]any{"site_id": id, "key": "uploads_php", "path": "wp-content/uploads/eigen/", "note": "x"}, nil)
	reportsBefore := f.reports
	var res struct {
		Message string `json:"message"`
	}
	h.must("POST", "/api/sites/"+id+"/security/reset", map[string]any{}, &res)
	if !strings.HasPrefix(res.Message, "Bewertung zurückgesetzt.") || f.reports <= reportsBefore {
		t.Fatalf("reset: %q, reports %d -> %d", res.Message, reportsBefore, f.reports)
	}
	found, _, _ = h.findingsOf(id)
	if found["manual_mfa"].Accepted || found["manual_backup"].Accepted || found["manual_login"].Accepted {
		t.Fatalf("decisions survived the reset: %+v", found)
	}
	h.must("GET", "/api/sites/"+id+"/security/exceptions", nil, &ex)
	if !ex.Foreign[0].Ignored {
		t.Fatalf("foreign exception applies after the reset: %+v", ex.Foreign)
	}
	args := sharedNow(t, f, func(a map[string]any) bool { return len(decisionKeys(a)) == 0 })
	if list, _ := args["exceptions"].([]any); len(list) != 0 {
		t.Fatalf("own exceptions still on the site: %v", args)
	}
	if _, audit := h.get("/api/audit?area=security"); !strings.Contains(audit, "Bewertung zurückgesetzt: 1 Entscheidung, 1 Ausnahme") {
		t.Fatalf("reset not logged: %s", audit)
	}
}

// A site this instance reaches directly is not listed a second time as a copy of a coupled instance.
func TestDirectSiteHidesCopy(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	shared := newFakeSite(t)
	shared.uid = "7e57c0de-aaaa-4bbb-8ccc-dddddddddddd"
	owner.addSite(shared, "Gemeinsame Seite", 1, "stable")
	other := newFakeSite(t)
	other.uid = "7e57c0de-0000-4000-8000-000000000001"
	owner.addSite(other, "Partnerseite", 1, "stable")
	var token struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 2, "group_ids": []int64{1}}, &token)

	priv := newHarness(t)
	priv.setupAndLogin()
	direct := newFakeSite(t)
	direct.uid = shared.uid // the same WordPress, reached by its second connection
	priv.addSite(direct, "Direkt verbunden", 1, "stable")
	var remote struct {
		ID int64 `json:"id"`
	}
	priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": token.Token, "group_id": 1}, &remote)
	var list []listedSite
	priv.must("GET", "/api/sites", nil, &list)
	names := []string{}
	for _, s := range list {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "Direkt verbunden,Partnerseite" {
		t.Fatalf("sites with the copy of a directly connected site: %v", names)
	}
	var coupling struct {
		Remotes []struct {
			ID      int64    `json:"id"`
			Skipped []string `json:"skipped"`
		} `json:"remotes"`
	}
	priv.must("GET", "/api/coupling", nil, &coupling)
	if len(coupling.Remotes) != 1 || strings.Join(coupling.Remotes[0].Skipped, ",") != "Gemeinsame Seite" {
		t.Fatalf("skipped sites not named: %+v", coupling.Remotes)
	}
}
