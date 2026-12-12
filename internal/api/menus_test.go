package api_test

import (
	"strings"
	"testing"
)

// Menus go through the standard management with the right to manage content, from connector 0.46 on.
func TestMenusThroughTheManagement(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	old := newFakeSite(t)
	old.connector = "0.45.0"
	old.caps = []string{"inventory", "content"}
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(oldID, "menus.list", nil, nil); status != 409 || code != "CONNECTOR_TOO_OLD" {
		t.Fatalf("menus on an old connector: %d %s", status, code)
	}

	f := newFakeSite(t)
	f.connector = "0.46.0"
	f.caps = []string{"inventory"}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(id, "menus.list", nil, nil); status != 409 || code != "NOT_ALLOWED" {
		t.Fatalf("menus without the right to manage content: %d %s", status, code)
	}
	f.caps = append(f.caps, "content")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	steps := []struct {
		cmd  string
		args map[string]any
		want string
	}{
		{"menus.list", nil, ""},
		{"menus.get", map[string]any{"kind": "classic", "id": 4}, ""},
		{"menus.search", map[string]any{"kind": "post_type", "object": "page", "query": "Start"}, ""},
		{"menus.save", map[string]any{"kind": "classic", "id": 0, "name": "Hauptmenü", "items": []any{}}, "Menü „Hauptmenü“ angelegt"},
		{"menus.save", map[string]any{"kind": "classic", "id": 4, "name": "Oben", "items": []any{}, "hash": "m1"}, "Menü #4 „Oben“ gespeichert"},
		{"menus.locations", map[string]any{"locations": map[string]any{"primary": 4}}, "Menüpositionen geändert"},
		{"menus.delete", map[string]any{"kind": "navigation", "id": 4}, "Menü #4 gelöscht"},
	}
	for _, st := range steps {
		if status, code := h.manage(id, st.cmd, st.args, nil); status != 200 {
			t.Fatalf("%s: %d %s", st.cmd, status, code)
		}
	}
	_, audit := h.get("/api/audit")
	for _, st := range steps {
		if st.want != "" && !strings.Contains(audit, st.want) {
			t.Fatalf("log misses %q:\n%s", st.want, audit)
		}
	}
	if strings.Contains(audit, "menus.list") || strings.Contains(audit, "menus.search") {
		t.Fatal("reading menus is logged")
	}
}
