package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// Roles are edited through the standard management under the right to manage users; every
// change is logged with what the site reports before and after.
func TestRolesThroughTheManagement(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	old := newFakeSite(t)
	old.connector = "0.30.0"
	old.caps = []string{"inventory", "users"}
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(oldID, "roles.list", nil, nil); status != 409 || code != "CONNECTOR_TOO_OLD" {
		t.Fatalf("roles on an old connector: %d %s", status, code)
	}

	f := newFakeSite(t)
	f.connector = "0.31.0"
	f.caps = []string{"inventory", "content"}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(id, "roles.list", nil, nil); status != 409 || code != "NOT_ALLOWED" {
		t.Fatalf("roles without the right to manage users: %d %s", status, code)
	}
	f.caps = append(f.caps, "users")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.manage(id, "roles.list", nil, nil); status != 200 {
		t.Fatalf("roles list: %d", status)
	}
	steps := []struct {
		cmd  string
		args map[string]any
		want string
	}{
		{"roles.save", map[string]any{"role": "editor", "name": "Inhalte", "add": []string{"edit_users", "list_users"}, "remove": []string{"delete_pages"}}, "Rolle editor: Name „Redakteur“ → „Inhalte“, hinzugefügt: edit_users, list_users, entfernt: delete_pages"},
		{"roles.create", map[string]any{"key": "events", "name": "Veranstalter", "copy_from": "author"}, "Rolle events („Veranstalter“) als Kopie von author angelegt; Rechte: read, edit_posts"},
		{"roles.delete", map[string]any{"role": "alt", "replacement": "subscriber"}, "Rolle alt („Alt“) gelöscht, 3 Benutzer erhalten subscriber; Rechte vorher: read"},
		{"roles.cap_add", map[string]any{"cap": "manage_events"}, "Recht manage_events angelegt (Administrator)"},
		{"roles.cap_remove", map[string]any{"cap": "manage_events"}, "Recht manage_events entfernt; vorher in: administrator, editor"},
		{"roles.cap_remove", map[string]any{"caps": []string{"shop_read", "shop_write"}}, "Rechte entfernt: shop_read, shop_write; vorher in: administrator, editor"},
	}
	for _, st := range steps {
		if status, code := h.manage(id, st.cmd, st.args, nil); status != 200 {
			t.Fatalf("%s: %d %s", st.cmd, status, code)
		}
	}
	if status, code := h.manage(id, "roles.save", map[string]any{"role": "administrator", "add": []string{}, "remove": []string{"manage_options"}}, nil); status == 200 || code != "PROTECTED" {
		t.Fatalf("administrator stripped: %d %s", status, code)
	}
	_, audit := h.get("/api/audit")
	for _, st := range steps {
		if !strings.Contains(audit, st.want) {
			t.Fatalf("log misses %q:\n%s", st.want, audit)
		}
	}
	if !strings.Contains(audit, "site.roles_failed") || !strings.Contains(audit, "behält alle ihre Rechte") {
		t.Fatalf("refusal not logged: %s", audit)
	}

	// A reader of the site group sees no roles; changes need the right to manage the site.
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	for _, cmd := range []string{"roles.list", "roles.save"} {
		if status, _ := reader.manage(id, cmd, map[string]any{"role": "editor"}, nil); status != 403 {
			t.Fatalf("reader may run %s: %d", cmd, status)
		}
	}
}

// An action field runs on the site without saving; result and failure are logged.
func TestSettingsAction(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.caps = []string{"inventory", "settings"}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	var res struct {
		Message string `json:"message"`
	}
	h.must("POST", "/api/sites/"+id+"/settings/sync-demo/action", map[string]any{"field": "sync_now"}, &res)
	if res.Message != "3 Konten abgeglichen." {
		t.Fatalf("action result: %+v", res)
	}
	f.mu.Lock()
	last := f.managed[len(f.managed)-1]
	f.mu.Unlock()
	if last.Cmd != "settings.action" || last.Args["slug"] != "sync-demo" || last.Args["api"] != "2.5" {
		t.Fatalf("sent to the site: %+v", last)
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/settings/sync-demo/action", map[string]any{"field": "broken"}, nil); status != 422 {
		t.Fatalf("a failed action: %d", status)
	}
	_, audit := h.get("/api/audit")
	if !strings.Contains(audit, "site.settings_action") || !strings.Contains(audit, "sync-demo · sync_now") || !strings.Contains(audit, "3 Konten abgeglichen.") || !strings.Contains(audit, "site.settings_action_failed") {
		t.Fatalf("log of the action: %s", audit)
	}
	f.caps = []string{"inventory"}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.call("POST", "/api/sites/"+id+"/settings/sync-demo/action", map[string]any{"field": "sync_now"}, nil); status != 409 {
		t.Fatalf("action without the settings right: %d", status)
	}
}
