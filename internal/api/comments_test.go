package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

type commentNumbers struct {
	Hold      int  `json:"hold"`
	Spam      int  `json:"spam"`
	Off       bool `json:"off"`
	OpenPosts int  `json:"open_posts"`
}

// comments gives the numbers the overview shows for a site.
func (h *harness) comments(id string) *commentNumbers {
	h.t.Helper()
	var list []struct {
		ID       string          `json:"id"`
		Comments *commentNumbers `json:"comments"`
	}
	h.must("GET", "/api/sites", nil, &list)
	for _, s := range list {
		if s.ID == id {
			return s.Comments
		}
	}
	h.t.Fatalf("site %s not listed", id)
	return nil
}

// Comments are managed live on the site; Lighthouse keeps their numbers only and logs changes
// without text or author.
func TestComments(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	old := newFakeSite(t)
	old.connector, old.caps = "1.8.1", []string{"inventory", "content"}
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(oldID, "comments.list", nil, nil); status != 409 || code != "CONNECTOR_TOO_OLD" {
		t.Fatalf("comments on an old connector: %d %s", status, code)
	}
	if c := h.comments(oldID); c != nil {
		t.Fatalf("numbers of a connector that reports none: %+v", c)
	}

	f := newFakeSite(t)
	f.connector, f.caps = "1.9.0", []string{"inventory"}
	f.comments = map[string]any{"hold": 9, "approve": 2, "spam": 5, "trash": -3, "off": false, "open_posts": 4, "default": true}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(id, "comments.list", nil, nil); status != 409 || code != "NOT_ALLOWED" {
		t.Fatalf("comments without the module: %d %s", status, code)
	}
	if c := h.comments(id); c == nil || c.Hold != 9 || c.OpenPosts != 4 {
		t.Fatalf("numbers of the site: %+v", c)
	}

	// The notice comes once when the waiting comments reach the number, and again only after they fell below it.
	waiting := func() int {
		_, body := h.get("/api/notifications?site=" + id)
		return strings.Count(body, `"event":"comments"`)
	}
	set := func(n int, off bool) {
		f.mu.Lock()
		f.comments["hold"], f.comments["off"] = n, off
		f.mu.Unlock()
		h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	}
	for _, step := range []struct {
		n    int
		off  bool
		want int
	}{{9, false, 0}, {10, false, 1}, {12, false, 1}, {3, false, 1}, {11, false, 2}, {1, false, 2}, {50, true, 2}, {50, false, 3}} {
		if set(step.n, step.off); waiting() != step.want {
			t.Fatalf("%d waiting, off %v: %d notices, want %d", step.n, step.off, waiting(), step.want)
		}
	}
	h.must("PUT", "/api/settings/notify", map[string]any{"comments": true, "comments_from": 0}, nil)
	set(1, false)
	if set(90, false); waiting() != 3 {
		t.Fatal("notice although it is switched off")
	}
	for _, n := range []int{-1, 100001} {
		if status, _ := h.call("PUT", "/api/settings/notify", map[string]any{"comments_from": n}, nil); status != 400 && status != 422 {
			t.Fatalf("number %d accepted: %d", n, status)
		}
	}

	f.caps = append(f.caps, "content")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	for _, st := range []struct {
		cmd  string
		args map[string]any
	}{
		{"comments.list", map[string]any{"status": "hold"}},
		{"comments.set", map[string]any{"ids": []int{4, 5, 6}, "to": "approve"}},
		{"comments.set", map[string]any{"ids": []int{7}, "to": "delete"}},
		{"comments.clear", map[string]any{"status": "spam"}},
		{"comments.save", map[string]any{"id": 8, "content": "geheimer Text", "author": "Max Muster", "email": "max@example.org"}},
		{"comments.reply", map[string]any{"id": 8, "content": "geheime Antwort", "user": 3}},
	} {
		if status, code := h.manage(id, st.cmd, st.args, nil); status != 200 {
			t.Fatalf("%s: %d %s", st.cmd, status, code)
		}
	}
	if c := h.comments(id); c.Hold != 86 || c.Spam != 0 {
		t.Fatalf("numbers after the changes: %+v", c)
	}
	_, audit := h.get("/api/audit")
	for _, want := range []string{"site.comments", "3 Kommentare freigegeben", "1 Kommentar endgültig gelöscht", "Spam der Kommentare geleert: 5", "Kommentar #8 bearbeitet", "Kommentar #8 als Eva beantwortet"} {
		if !strings.Contains(audit, want) {
			t.Fatalf("log misses %q:\n%s", want, audit)
		}
	}
	for _, secret := range []string{"geheime", "Max Muster", "max@example.org"} {
		if strings.Contains(audit, secret) {
			t.Fatalf("log holds %q", secret)
		}
	}

	// Comments name persons: whoever may only look at the site reads none.
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	for _, cmd := range []string{"comments.list", "comments.get", "comments.authors", "comments.set", "comments.clear", "comments.save", "comments.reply"} {
		if status, _ := reader.manage(id, cmd, map[string]any{"id": 8}, nil); status != 403 {
			t.Fatalf("reader may run %s: %d", cmd, status)
		}
	}
}

// Switching comments off refreshes the numbers of the site at once.
func TestCommentsSwitch(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector, f.caps = "1.9.0", []string{"inventory", "settings"}
	f.comments = map[string]any{"hold": 1, "open_posts": 4, "off": false}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	f.mu.Lock()
	f.comments["off"], f.comments["open_posts"] = true, 0
	f.mu.Unlock()
	h.must("PUT", "/api/sites/"+id+"/settings/lighthouse-connector", map[string]any{"values": map[string]any{"feature_comments": true}, "base_hash": "h1"}, nil)
	if c := h.comments(id); !c.Off || c.OpenPosts != 0 {
		t.Fatalf("numbers after the switch: %+v", c)
	}
}
