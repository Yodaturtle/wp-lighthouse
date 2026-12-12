package api_test

import (
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/store"
)

// Every job that changes a site ends with one inventory in a request of its own. A site
// answers a change with the inventory of the moment, and code that was replaced during the
// request may still describe the old state.
func TestClosingInventoryAfterChanges(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.translation, f.staleResults = 1, true
	id := h.addSite(f, "Alpha", 1, "stable")
	before := f.reports

	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}}, &job)
	done := h.waitJob(job.ID)
	last := done.Items[len(done.Items)-1]
	if done.Total != 2 || done.OK != 2 || done.Failed != 0 || len(done.Items) != 3 || last.Command != store.FinalReport || last.Label != "Inventar" || last.Status != "ok" {
		t.Fatalf("job with closing inventory: %+v", done)
	}
	if f.reports != before+1 {
		t.Fatalf("expected exactly one inventory after two updates, got %d", f.reports-before)
	}
	var detail struct {
		Site    store.Site        `json:"site"`
		Themes  []store.SiteTheme `json:"themes"`
		History []struct {
			Label string `json:"label"`
		} `json:"history"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.UpdateCount != 0 || detail.Themes[0].UpdateVersion != "" {
		t.Fatalf("update still shown after the job: count=%d theme=%q", detail.Site.UpdateCount, detail.Themes[0].UpdateVersion)
	}
	for _, e := range detail.History {
		if e.Label == "Inventar" {
			t.Fatal("the closing inventory shows up in the history of the site")
		}
	}

	// Reading jobs get no closing inventory.
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{id}}, &job)
	if done = h.waitJob(job.ID); len(done.Items) != 1 {
		t.Fatalf("refresh job: %+v", done.Items)
	}

	// Several jobs for the same site in a row: the inventory runs once, after the last one.
	first := make(chan struct{})
	release := make(chan struct{})
	once := false
	f.mu.Lock()
	f.onRequest = func(r *http.Request) {
		if !once && strings.HasSuffix(r.URL.Path, "/command") {
			once = true
			close(first)
			<-release
		}
	}
	f.mu.Unlock()
	before = f.reports
	var a, b struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.deactivate", "site_ids": []string{id}, "file": "hello/hello.php"}, &a)
	<-first
	h.must("POST", "/api/jobs", map[string]any{"action": "plugin.delete", "site_ids": []string{id}, "file": "hello/hello.php"}, &b)
	close(release)
	doneA, doneB := h.waitJob(a.ID), h.waitJob(b.ID)
	if doneA.OK != 1 || doneB.OK != 1 || f.reports != before+1 {
		t.Fatalf("two jobs in a row: a=%+v b=%+v inventories=%d", doneA, doneB, f.reports-before)
	}
	if msg := doneA.Items[len(doneA.Items)-1].Message; !strings.Contains(msg, "letzten Vorgang") {
		t.Fatalf("closing inventory of the first job should have been left to the second: %q", msg)
	}
	if _, gone := f.plugins["hello"]; gone {
		t.Fatal("the second job did not run")
	}
}
