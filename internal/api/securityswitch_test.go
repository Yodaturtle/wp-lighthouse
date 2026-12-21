package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/wid"
)

// The security check and the matching against vulnerability reports are switched off for the
// instance, a site group or a site. Off at any level means off for the site; nothing is listed,
// and the decisions about the findings stay for the time the check runs again.
func TestSecuritySwitches(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	service := newFakeWID(t)
	h := newHarness(t)
	h.app.SetClock(func() time.Time { return now })
	h.app.WID = wid.New(service.srv.URL)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.wpVersion, f.phpVersion, f.coreUpdate, f.themeUpdate = "7.1.4", "8.3.6", "7.1.5", ""
	id := h.addSite(f, "Altstand", 1, "stable")
	h.must("PUT", "/api/settings/advisories", map[string]any{"enabled": true, "keywords": "WordPress, PHP"}, nil)
	if !h.app.SyncAdvisories(context.Background(), now) {
		t.Fatal("no advisories stored")
	}
	h.app.RecomputeSecurity(id)

	type detail struct {
		Site struct {
			SecurityFindings int  `json:"security_findings"`
			SecurityActive   bool `json:"security_active"`
		} `json:"site"`
		Security struct {
			Findings []app.Finding `json:"findings"`
		} `json:"security"`
		State app.SiteSecurityState `json:"security_state"`
	}
	load := func() (d detail, advisories, checks int) {
		h.must("GET", "/api/sites/"+id, nil, &d)
		for _, f := range d.Security.Findings {
			if strings.HasPrefix(f.Key, "advisory:") {
				advisories++
			} else if !f.Manual {
				checks++
			}
		}
		return
	}
	d, adv, checks := load()
	if adv == 0 || checks == 0 || d.Site.SecurityFindings <= 0 || !d.State.Security || !d.State.Vulns || !d.Site.SecurityActive {
		t.Fatalf("before: %d advisories, %d checks, %+v", adv, checks, d)
	}
	// A decision about a finding from an advisory survives switching the matching off and on.
	var key string
	for _, f := range d.Security.Findings {
		if strings.HasPrefix(f.Key, "advisory:") {
			key = f.Key
			break
		}
	}
	h.must("POST", "/api/sites/"+id+"/security/decide", map[string]any{"key": key, "decision": "accepted", "note": "known"}, nil)

	// Only the matching of the site off: the checks stay, the advisories go.
	h.must("PUT", "/api/sites/"+id+"/security-switches", map[string]any{"security": true, "vulnerabilities": false}, nil)
	d, adv, checks = load()
	if adv != 0 || checks == 0 || d.State.Vulns || d.State.VulnsOff != "site" || !d.State.Security {
		t.Fatalf("matching off: %d advisories, %d checks, %+v", adv, checks, d.State)
	}
	for _, g := range h.siteHistory(id).Security.Gone {
		if strings.HasPrefix(g.Key, "advisory:") {
			t.Fatalf("an advisory not looked at counts as gone: %+v", g)
		}
	}
	h.must("PUT", "/api/sites/"+id+"/security-switches", map[string]any{"security": true, "vulnerabilities": true}, nil)
	d, adv, _ = load()
	accepted := false
	for _, f := range d.Security.Findings {
		accepted = accepted || (f.Key == key && f.Accepted && f.Note == "known")
	}
	if adv == 0 || !accepted {
		t.Fatalf("matching on again: %d advisories, decision kept=%v", adv, accepted)
	}

	// The whole check of the site off.
	h.must("PUT", "/api/sites/"+id+"/security-switches", map[string]any{"security": false, "vulnerabilities": true}, nil)
	d, _, _ = load()
	if len(d.Security.Findings) != 0 || d.Site.SecurityFindings != -1 || d.Site.SecurityActive || d.State.SecurityOff != "site" || d.State.VulnsOff != "site" {
		t.Fatalf("check of the site off: %+v", d)
	}
	var msg struct {
		Message string `json:"message"`
	}
	h.must("POST", "/api/sites/"+id+"/security/check", map[string]any{}, &msg)
	if !strings.Contains(msg.Message, "scan_security_off") && !strings.Contains(msg.Message, "ausgeschaltet") {
		t.Fatalf("scan of a site without the check: %q", msg.Message)
	}
	h.must("PUT", "/api/sites/"+id+"/security-switches", map[string]any{"security": true, "vulnerabilities": true}, nil)

	// The group off: the site follows, its own switch stays on.
	var groups []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	h.must("GET", "/api/groups", nil, &groups)
	h.must("PATCH", "/api/groups/"+itoa(groups[0].ID), map[string]any{"name": groups[0].Name, "security_on": true, "vulns_on": false}, nil)
	if d, adv, _ = load(); adv != 0 || d.State.VulnsOff != "group" || !d.State.Own.Vulns {
		t.Fatalf("matching of the group off: %d %+v", adv, d.State)
	}
	h.must("PATCH", "/api/groups/"+itoa(groups[0].ID), map[string]any{"name": groups[0].Name, "security_on": false, "vulns_on": false}, nil)
	if d, _, _ = load(); len(d.Security.Findings) != 0 || d.State.SecurityOff != "group" {
		t.Fatalf("check of the group off: %+v", d.State)
	}
	h.must("PATCH", "/api/groups/"+itoa(groups[0].ID), map[string]any{"name": groups[0].Name, "security_on": true, "vulns_on": true}, nil)

	// Several sites at once; "" leaves a switch as it is.
	h.must("POST", "/api/sites/bulk", map[string]any{"site_ids": []string{id}, "vulnerabilities": "off"}, nil)
	if d, _, _ = load(); d.State.Own.Vulns || !d.State.Own.Security {
		t.Fatalf("bulk: %+v", d.State)
	}
	h.must("POST", "/api/sites/bulk", map[string]any{"site_ids": []string{id}, "vulnerabilities": "on"}, nil)
	if status, _ := h.call("POST", "/api/sites/bulk", map[string]any{"site_ids": []string{id}, "security": "maybe"}, nil); status != 400 {
		t.Fatalf("bulk with an unknown value: %d", status)
	}

	// The instance off: everything off, the matching does not even fetch.
	h.must("PUT", "/api/settings/security", map[string]any{"security": false, "vulnerabilities": true}, nil)
	var session struct {
		Security app.SecuritySwitches `json:"security"`
	}
	h.must("GET", "/api/session", nil, &session)
	if d, _, _ = load(); len(d.Security.Findings) != 0 || d.State.SecurityOff != "instance" || session.Security.Security {
		t.Fatalf("instance off: %+v %+v", d.State, session)
	}
	if h.app.VulnsEnabled() {
		t.Fatal("matching runs without the check")
	}
	h.must("PUT", "/api/settings/security", map[string]any{"security": true, "vulnerabilities": true}, nil)
	if d, adv, checks = load(); adv == 0 || checks == 0 {
		t.Fatalf("instance on again: %d %d", adv, checks)
	}
	if len(h.auditActions("site.security")) < 4 || len(h.auditActions("group.security")) != 3 || len(h.auditActions("settings.security")) != 2 {
		t.Fatalf("log: %d %d %d", len(h.auditActions("site.security")), len(h.auditActions("group.security")), len(h.auditActions("settings.security")))
	}

	// Only a system administrator switches the check.
	manager := h.asOIDCUser("manager", auth.Grants{All: auth.LevelManage})
	if status, _ := manager.call("PUT", "/api/sites/"+id+"/security-switches", map[string]any{"security": false}, nil); status != 403 {
		t.Fatalf("switched by a manager of the site: %d", status)
	}
}
