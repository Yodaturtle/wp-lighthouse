package api_test

import (
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
)

// The privacy report of a whole site comes from its inventory: makers, must-use plugins,
// drop-ins, themes and the settings that matter, without looking at the site itself.
func TestSiteGDPRReport(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.reportExtra = map[string]any{
		"name": "Verein", "home_url": "https://verein.example.org", "locale": "de_DE", "users": 7,
		"mu_plugins": []map[string]any{{"file": "cache-helper.php", "name": "Cache Helper", "version": "1.0", "author": "Host GmbH", "about": "Leert den Cache.", "uri": "javascript:alert(1)"}},
		"dropins":    []map[string]any{{"file": "object-cache.php", "name": "Object Cache"}},
		"privacy_facts": map[string]any{"registration": true, "default_role": "subscriber", "comments_open": true, "comments_count": 12, "avatars": true, "emoji_cdn": true,
			"search_engines": true, "privacy_page": "", "roles": map[string]int{"administrator": 2, "subscriber": 5}},
	}
	id := h.addSite(f, "Alpha", 1, "stable")

	var view app.SiteGDPR
	h.must("GET", "/api/sites/"+id+"/gdpr", nil, &view)
	kinds := map[string]int{}
	for _, e := range view.Extensions {
		kinds[e.Kind]++
	}
	if !view.Detailed || kinds["mu"] != 1 || kinds["dropin"] != 1 || kinds["theme"] == 0 || kinds["plugin"] == 0 {
		t.Fatalf("extensions: %+v", kinds)
	}
	// An address a site reports is shown as a link only when it is a web address.
	for _, e := range view.Extensions {
		if e.URI != "" && !strings.HasPrefix(e.URI, "https://") && !strings.HasPrefix(e.URI, "http://") {
			t.Fatalf("address of %s passed on: %q", e.Name, e.URI)
		}
	}
	var settings []string
	for _, p := range view.Settings {
		settings = append(settings, p.Label+"="+p.Value)
	}
	all := strings.Join(settings, ";")
	for _, want := range []string{"Registrierung offen=Ja, Standardrolle subscriber", "Benutzer je Rolle=administrator 2, subscriber 5", "Gespeicherte Kommentare=12", "Datenschutzseite=nicht festgelegt"} {
		if !strings.Contains(all, want) {
			t.Fatalf("settings: %s (missing %s)", all, want)
		}
	}

	resp, body := h.get("/api/sites/" + id + "/gdpr.md")
	if resp != http.StatusOK || !strings.Contains(body, "# Datenschutz-Gesamtbericht – Alpha") || !strings.Contains(body, "Must-Use-Plugins") ||
		!strings.Contains(body, "| Cache Helper | 1.0 | Host GmbH |") || !strings.Contains(body, "Plugins ohne Datenschutzbericht") {
		t.Fatalf("markdown: %d\n%s", resp, body)
	}
	status, pdf := h.get("/api/sites/" + id + "/gdpr.pdf")
	if status != http.StatusOK || !strings.HasPrefix(pdf, "%PDF") {
		t.Fatalf("pdf: %d", status)
	}
	// A reader of the site gets no report.
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	if status, _ := reader.call("GET", "/api/sites/"+id+"/gdpr", nil, nil); status != http.StatusForbidden {
		t.Fatalf("reader: %d", status)
	}
}
