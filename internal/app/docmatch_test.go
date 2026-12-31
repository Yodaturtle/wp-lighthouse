package app

import (
	"testing"

	"lighthouse/internal/store"
)

func TestDocPattern(t *testing.T) {
	for _, same := range [][2]string{
		{"Handbuch-1.2.md", "Handbuch-1.3.md"},
		{"Handbuch-1.2.md", "Handbuch.md"},
		{"Handbuch v2.10.0.md", "handbuch-v3.0.md"},
		{"2026-01-31 Bericht.pdf", "2027-02-28 Bericht.pdf"},
		{"01_Konzept Räume.docx", "02_Konzept Räume.docx"},
		{"Janus-API2.md", "Janus-API3.md"},
		{"tool-0.3.1-audit-intern.md", "tool-0.4.0-audit-intern.md"},
		{"Liste (1).csv", "Liste.csv"},
		{"notes.markdown", "notes-2.md"},
	} {
		if a, b := docPattern(same[0]), docPattern(same[1]); a != b || a == "" {
			t.Errorf("%q and %q: %q, %q", same[0], same[1], a, b)
		}
	}
	for _, other := range [][2]string{{"Handbuch-1.md", "Anleitung-1.md"}, {"Handbuch-1.md", "Handbuch-1.pdf"}, {"tool-1-audit.md", "tool-1-report.md"}} {
		if docPattern(other[0]) == docPattern(other[1]) {
			t.Errorf("%q and %q count as the same", other[0], other[1])
		}
	}
	if p := docPattern("2026-12-31.md"); p != "" {
		t.Errorf("a bare date has the pattern %q", p)
	}
}

func TestProposeDoc(t *testing.T) {
	docs := []store.PluginDoc{ // newest first
		{ID: 6, PluginID: 1, Filename: "Handbuch-1.2.md"}, {ID: 5, PluginID: 1, Filename: "Handbuch-1.1.md"},
		{ID: 4, PluginID: 1, Filename: "README.md"}, {ID: 3, PluginID: 2, Filename: "readme.md"}, {ID: 2, PluginID: 2, Filename: "API-1.md"}, {ID: 1, PluginID: 9, Filename: "Alt-1.md"},
	}
	plugins := map[int64]string{1: "Eins", 2: "Zwei"} // 9 lies in the archive
	for _, c := range []struct {
		name            string
		limit           int64
		plugin, replace int64
		matches         int
	}{
		{"Handbuch-1.3.md", 0, 1, 6, 2},
		{"Handbuch-1.1.md", 0, 1, 5, 2}, // the very name goes before the pattern
		{"README.md", 0, 0, 0, 2},       // two plugins have one: somebody chooses
		{"API-2.md", 0, 2, 2, 1},
		{"Alt-2.md", 0, 0, 0, 0},
		{"Neu.md", 0, 0, 0, 0},
		{"Neu.md", 2, 2, 0, 0},
	} {
		if p := proposeDoc(c.name, true, docs, plugins, c.limit); p.PluginID != c.plugin || p.Replaces != c.replace || len(p.Matches) != c.matches {
			t.Errorf("%s: %+v", c.name, p)
		}
	}
	if p := proposeDoc("seite.html", false, docs, plugins, 0); p.Accepted || p.PluginID != 0 {
		t.Errorf("refused type: %+v", p)
	}
}
