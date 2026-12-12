package api_test

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
)

// provisioned asks for the connector archive of a site and returns the pairing package inside.
func (h *harness) provisioned(siteID string, days int) (string, []string) {
	h.t.Helper()
	return h.provisionedFrom(siteID, days, "")
}

// provisionedFrom is provisioned with the settings of the connector of another site as presets.
func (h *harness) provisionedFrom(siteID string, days int, from string) (string, []string) {
	h.t.Helper()
	body := strings.NewReader(`{"days":` + itoa(int64(days)) + `,"presets_from":"` + from + `"}`)
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/sites/"+siteID+"/provision", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", h.srv.URL)
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "application/zip" {
		h.t.Fatalf("provision: %d %s %s", resp.StatusCode, resp.Header.Get("Content-Type"), data)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		h.t.Fatal(err)
	}
	var names []string
	pkg := ""
	for _, f := range zr.File {
		names = append(names, f.Name)
		if f.Name == "lighthouse-connector/lhc-provision.php" {
			r, _ := f.Open()
			raw, _ := io.ReadAll(r)
			r.Close()
			if !bytes.HasPrefix(raw, []byte("<?php\n")) || !bytes.Contains(raw, []byte("defined( 'ABSPATH' ) || exit;")) {
				h.t.Fatalf("the package file answers the web server: %s", raw)
			}
			if m := regexp.MustCompile(`return '(LHPAIR1\.[A-Za-z0-9_-]+)';`).FindSubmatch(raw); m != nil {
				pkg = string(m[1])
			}
		}
	}
	return pkg, names
}

// The connector can be handed out with a pairing package inside. The site pairs itself with it,
// and Lighthouse confirms the pairing once the site answers at its own address.
func TestProvisionedConnector(t *testing.T) {
	old := app.ProvisionWaits
	app.ProvisionWaits = []time.Duration{50 * time.Millisecond, 100 * time.Millisecond}
	defer func() { app.ProvisionWaits = old }()
	h := newHarness(t)
	h.setupAndLogin()
	site := newFakeSite(t)
	var created struct {
		Site struct {
			ID string `json:"id"`
		} `json:"site"`
		PairingPackage string `json:"pairing_package"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Alpha", "url": site.srv.URL, "group_id": 1, "channel": "stable", "capabilities": []string{"updates", "plugins"}}, &created)
	id := created.Site.ID
	for _, days := range []int{0, 31} {
		if status, _ := h.call("POST", "/api/sites/"+id+"/provision", map[string]any{"days": days}, nil); status != http.StatusBadRequest {
			t.Fatalf("days %d: %d", days, status)
		}
	}
	first, names := h.provisioned(id, 7)
	hasMain := false
	for _, n := range names {
		hasMain = hasMain || n == "lighthouse-connector/lighthouse-connector.php"
	}
	if first == "" || !hasMain {
		t.Fatalf("archive: package=%q files=%v", first, names)
	}
	// The package shown before and an earlier archive end with a new one.
	second, _ := h.provisioned(id, 14)
	for name, pkg := range map[string]string{"shown package": created.PairingPackage, "earlier archive": first} {
		site.loadPackage(pkg)
		if status, _ := site.pair(); status == 200 {
			t.Fatalf("%s still pairs", name)
		}
	}
	site.loadPackage(second)
	if site.pkg.Exp < time.Now().Add(13*24*time.Hour).Unix() || site.pkg.Exp > time.Now().Add(15*24*time.Hour).Unix() {
		t.Fatalf("validity: %d", site.pkg.Exp)
	}
	if status, _ := site.pair(); status != 200 {
		t.Fatalf("pairing with the archive failed: %d", status)
	}
	// It works once.
	if status, _ := site.pair(); status == 200 {
		t.Fatal("the package pairs twice")
	}
	state := func() string {
		var out struct {
			Site struct {
				Status string `json:"status"`
			} `json:"site"`
		}
		h.must("GET", "/api/sites/"+id, nil, &out)
		return out.Site.Status
	}
	for i := 0; i < 100 && state() != "paired"; i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if state() != "paired" || site.reports == 0 {
		t.Fatalf("not confirmed by itself: %s reports=%d", state(), site.reports)
	}
	var audit struct {
		Entries []struct {
			Action string `json:"action"`
			Detail string `json:"detail"`
		} `json:"entries"`
	}
	// The entry of the confirmation follows the new state by a moment.
	seen := map[string]bool{}
	for i := 0; i < 100 && !seen["site.confirm"]; i++ {
		h.must("GET", "/api/audit?limit=50", nil, &audit)
		for _, e := range audit.Entries {
			seen[e.Action] = true
		}
		if !seen["site.confirm"] {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !seen["site.provision"] || !seen["site.confirm"] {
		t.Fatalf("audit: %+v", audit.Entries)
	}

	// A site that only polls cannot show that it answers at its address: it waits for the administrator.
	polling := newFakeSite(t)
	h.must("POST", "/api/sites", map[string]any{"name": "Beta", "url": polling.srv.URL, "group_id": 1, "channel": "stable", "mode": "pull", "capabilities": []string{"updates"}}, &created)
	pkg, _ := h.provisioned(created.Site.ID, 1)
	polling.loadPackage(pkg)
	if status, _ := polling.pair(); status != 200 {
		t.Fatalf("pairing of the polling site: %d", status)
	}
	time.Sleep(400 * time.Millisecond)
	var out struct {
		Site struct {
			Status string `json:"status"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+created.Site.ID, nil, &out)
	if out.Site.Status != "unconfirmed" {
		t.Fatalf("polling site: %s", out.Site.Status)
	}
}

// The connector archive can carry the settings of the connector of a connected site as presets:
// what can be changed there and does not belong to that one site.
func TestProvisionPresets(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	source := newFakeSite(t)
	source.caps = []string{"inventory", "settings"}
	source.ownFields = []any{
		map[string]any{"key": "harden_xmlrpc", "type": "bool", "value": true},
		map[string]any{"key": "feature_comments", "type": "bool", "value": true},
		map[string]any{"key": "log_days", "type": "number", "value": 30},
		map[string]any{"key": "overview_roles", "type": "multiselect", "value": []any{"editor", "author"}},
		map[string]any{"key": "headers_frame_value", "type": "select", "value": "sameorigin"},
		map[string]any{"key": "hide_tech_user", "type": "bool", "value": true},
		map[string]any{"key": "trusted_proxies", "type": "list", "value": []any{"192.0.2.1"}},
		map[string]any{"key": "reassign_to", "type": "select", "value": "7"},
		map[string]any{"key": "__caps", "type": "checkboxes", "value": []any{"updates"}},
		map[string]any{"key": "headers_status", "type": "info", "value": "ok"},
		map[string]any{"key": "headers_recheck", "type": "action"},
		map[string]any{"key": "locked", "type": "bool", "value": true, "readonly": true},
	}
	sourceID := h.addSite(source, "Vorlage", 1, "stable")
	target := newFakeSite(t)
	var created struct {
		Site struct {
			ID string `json:"id"`
		} `json:"site"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Neu", "url": target.srv.URL, "group_id": 1, "channel": "stable", "capabilities": []string{"updates"}}, &created)
	id := created.Site.ID

	plain, _ := h.provisioned(id, 7)
	target.loadPackage(plain)
	if target.pkg.Presets != nil {
		t.Fatalf("presets without a source: %+v", target.pkg.Presets)
	}
	pkg, _ := h.provisionedFrom(id, 7, sourceID)
	target.loadPackage(pkg)
	got := target.pkg.Presets
	roles, _ := got["overview_roles"].([]any)
	if len(got) != 5 || got["harden_xmlrpc"] != true || got["feature_comments"] != true || got["log_days"] != float64(30) || got["headers_frame_value"] != "sameorigin" || len(roles) != 2 {
		t.Fatalf("presets: %+v", got)
	}
	for _, key := range []string{"hide_tech_user", "trusted_proxies", "reassign_to", "__caps", "headers_status", "headers_recheck", "locked"} {
		if _, has := got[key]; has {
			t.Fatalf("%s went along as a preset", key)
		}
	}
	_, audit := h.get("/api/audit")
	if !strings.Contains(audit, "5 Voreinstellungen von Vorlage") {
		t.Fatalf("log: %s", audit)
	}

	// A source that cannot give presets leaves the pairing of the site as it is.
	before := pkg
	for name, from := range map[string]string{"the site itself": id, "an unknown site": "nope"} {
		if status, body := h.call("POST", "/api/sites/"+id+"/provision", map[string]any{"days": 7, "presets_from": from}, nil); status != http.StatusBadRequest {
			t.Fatalf("%s as source: %d %s", name, status, body)
		}
	}
	target.loadPackage(before)
	if status, _ := target.pair(); status != 200 {
		t.Fatalf("the earlier archive no longer pairs after a refused one: %d", status)
	}
}
