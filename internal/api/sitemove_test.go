package api_test

import (
	"net/http"
	"strings"
	"testing"
)

// A site moves to a new address only after it answered there signed with its own key; then
// Lighthouse reaches it at the new address.
func TestSiteMovesToANewAddress(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.49.0"
	id := h.addSite(f, "Alpha", 1, "stable")
	newHome := strings.Replace(f.srv.URL, "127.0.0.1", "localhost", 1)
	move := func(to string) (int, string, int64) {
		var res struct {
			ID int64 `json:"id"`
		}
		status, message := h.refusal("POST", "/api/jobs", map[string]any{"action": "site.move", "site_ids": []string{id}, "new_url": to}, &res)
		return status, message, res.ID
	}
	// Without the right to restore, nothing happens.
	if status, message, _ := move(newHome); status != http.StatusBadRequest || !strings.Contains(message, "erlaubt") {
		t.Fatalf("move without the right: %d %s", status, message)
	}
	f.mu.Lock()
	f.caps = append(f.caps, "backup", "restore")
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, message, _ := move("ftp://example.org"); status != http.StatusBadRequest || !strings.Contains(message, "ungültig") {
		t.Fatalf("invalid address: %d %s", status, message)
	}
	// An address where nobody answers: the site stays untouched.
	if status, _, job := move("http://127.0.0.1:1"); status != http.StatusOK {
		t.Fatalf("unreachable address refused at planning: %d", status)
	} else if done := h.waitJob(job); done.Failed != 1 || !strings.Contains(done.Items[0].Message, "nichts geändert") {
		t.Fatalf("unreachable address: %+v", done.Items[0])
	}
	f.mu.Lock()
	untouched := f.movedTo == ""
	f.mu.Unlock()
	if !untouched {
		t.Fatal("the site was moved although the new address did not answer")
	}
	status, _, job := move(newHome)
	if status != http.StatusOK {
		t.Fatalf("move: %d", status)
	}
	done := h.waitJob(job)
	var site struct {
		Site struct {
			URL string `json:"url"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+id, nil, &site)
	f.mu.Lock()
	movedTo, hosts := f.movedTo, strings.Join(f.pings, " ")
	f.mu.Unlock()
	if done.OK != 1 || movedTo != newHome || site.Site.URL != newHome || !strings.Contains(done.Items[0].Message, "7 Zeilen") {
		t.Fatalf("move: %+v, moved to %q, url %q", done.Items[0], movedTo, site.Site.URL)
	}
	// The refresh afterwards goes to the new address.
	if !strings.HasSuffix(hosts, "localhost"+strings.TrimPrefix(newHome, "http://localhost")) {
		t.Fatalf("last commands went to: %s", hosts)
	}
}
