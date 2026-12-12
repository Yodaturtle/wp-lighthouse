package api_test

import (
	"strings"
	"testing"
)

// Signing in as the Lighthouse user is a right of its own: it brings the backend sign-in along,
// needs a connector that knows it and is named in the log of every sign-in.
func TestSignInAsLighthouseUser(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.32.0"
	id := h.addSite(f, "Bereich", 1, "stable")

	var detail struct {
		Site struct {
			Caps []string `json:"caps"`
		} `json:"site"`
	}
	h.must("PUT", "/api/sites/"+id+"/capabilities", map[string]any{"capabilities": []string{"updates", "login_tech"}}, nil)
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if got := strings.Join(detail.Site.Caps, ","); got != "inventory,updates,login,login_tech" {
		t.Fatalf("capabilities with the sign-in as the Lighthouse user: %s", got)
	}
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{}, nil)
	entries := h.auditActions("site.login")
	if len(entries) != 1 || entries[0].Detail != "Backend-Anmeldung als Lighthouse-Benutzer geöffnet" {
		t.Fatalf("log of the sign-in: %+v", entries)
	}

	// An older connector would drop the right without a word; Lighthouse refuses it.
	old := newFakeSite(t)
	old.connector = "0.31.0"
	oldID := h.addSite(old, "Alt", 1, "stable")
	status, _ := h.call("PUT", "/api/sites/"+oldID+"/capabilities", map[string]any{"capabilities": []string{"login_tech"}}, nil)
	if status != 400 {
		t.Fatalf("right on an older connector: %d", status)
	}
	h.must("PUT", "/api/sites/"+oldID+"/capabilities", map[string]any{"capabilities": []string{"login"}}, nil)
	h.must("POST", "/api/sites/"+oldID+"/login", map[string]any{}, nil)
	entries = h.auditActions("site.login")
	if len(entries) != 2 || (entries[0].Detail != "Backend-Anmeldung geöffnet" && entries[1].Detail != "Backend-Anmeldung geöffnet") {
		t.Fatalf("an ordinary sign-in keeps its text: %+v", entries)
	}
}
