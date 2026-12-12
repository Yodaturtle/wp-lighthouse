package api_test

import (
	"strings"
	"testing"
)

// What a site reports about its state is kept bounded: known results only, plain text of
// limited length, the worst first.
func TestSiteHealthInReport(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	tests := []any{
		map[string]any{"id": "php_version", "label": "PHP ist aktuell", "status": "good", "badge": "Leistung", "text": "ok"},
		map[string]any{"id": "background_updates", "label": "Hintergrund-Updates\x00 funktionieren nicht", "status": "critical", "badge": "Sicherheit", "text": strings.Repeat("x", 900)},
		map[string]any{"id": "plugin_version", "label": "Inaktive Plugins entfernen", "status": "recommended", "badge": "Sicherheit"},
		map[string]any{"id": "odd", "label": "Unbekanntes Ergebnis", "status": "<script>"},
		map[string]any{"id": "Bad Id", "label": "Schlüssel mit Leerzeichen", "status": "good"},
		map[string]any{"id": "empty", "label": "  ", "status": "good"},
	}
	for i := 0; i < 80; i++ {
		tests = append(tests, map[string]any{"id": "extra_" + itoa(int64(i)), "label": "Weitere Prüfung", "status": "good"})
	}
	f.health = map[string]any{"at": 1795000000, "tests": tests, "more": "ignored"}
	id := h.addSite(f, "Alpha", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	var detail struct {
		Report struct {
			Health struct {
				At    int64 `json:"at"`
				Tests []struct {
					ID, Label, Status, Badge, Text string
				} `json:"tests"`
			} `json:"health"`
		} `json:"report"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	got := detail.Report.Health
	if got.At != 1795000000 || len(got.Tests) != 60 {
		t.Fatalf("at %d, %d tests", got.At, len(got.Tests))
	}
	if got.Tests[0].ID != "background_updates" || got.Tests[0].Label != "Hintergrund-Updates funktionieren nicht" || len(got.Tests[0].Text) > 610 || got.Tests[1].ID != "plugin_version" || got.Tests[2].ID != "php_version" {
		t.Fatalf("order or cleaning wrong: %+v", got.Tests[:3])
	}
	for _, x := range got.Tests {
		if x.ID == "odd" || x.ID == "Bad Id" || x.ID == "empty" {
			t.Fatalf("a result that should have been dropped: %+v", x)
		}
	}
}
