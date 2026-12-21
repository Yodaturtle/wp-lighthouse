package api_test

import (
	"strings"
	"testing"
)

func TestSettingsOfSeveralSitesAsJob(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	a, b := newFakeSite(t), newFakeSite(t)
	for _, f := range []*fakeSite{a, b} {
		f.connector = "0.17.0"
		f.caps = []string{"inventory", "updates", "settings"}
	}
	idA := h.addSite(a, "Alpha", 1, "stable")
	idB := h.addSite(b, "Beta", 1, "stable")

	var job struct {
		ID int64 `json:"id"`
	}
	body := map[string]any{"action": "settings.apply", "site_ids": []string{idA, idB}, "settings": map[string]any{
		"slug": "lighthouse-connector", "values": map[string]any{"harden_file_editor": true, "api_key": "geheim-123"},
		"hashes": map[string]string{idA: "h1", idB: "h1"},
	}}
	h.must("POST", "/api/jobs", body, &job)
	done := h.waitJob(job.ID)
	if done.OK != 2 || done.Failed != 0 || !strings.HasPrefix(done.Items[0].Message, "Gespeichert: harden_file_editor") {
		t.Fatalf("job: %+v", done)
	}
	// The values travel to the sites, but the stored job never holds them.
	if len(a.managed) == 0 || a.managed[len(a.managed)-1].Args["values"].(map[string]any)["api_key"] != "geheim-123" {
		t.Fatalf("values at the site: %v", a.managed)
	}
	stored, _ := h.app.Store.Job(job.ID)
	raw := ""
	for _, it := range stored.Items {
		raw += it.Args + " "
	}
	if strings.Contains(raw, "geheim-123") || !strings.Contains(raw, "harden_file_editor") {
		t.Fatalf("stored arguments: %s", raw)
	}

	// Rights per site, for system administrators with a confirmed sign-in.
	body = map[string]any{"action": "settings.apply", "site_ids": []string{idA, idB}, "settings": map[string]any{
		"caps": map[string][]string{idA: {"updates", "settings", "staging"}, idB: {"updates", "settings", "staging", "login"}},
	}}
	h.must("POST", "/api/stepup", map[string]string{"password": "a-long-test-password"}, nil)
	h.must("POST", "/api/jobs", body, &job)
	done = h.waitJob(job.ID)
	if done.Failed != 0 || strings.Join(a.caps, ",") != "inventory,updates,settings,staging" || !strings.Contains(strings.Join(b.caps, ","), "login") {
		t.Fatalf("rights: %+v %v %v", done, a.caps, b.caps)
	}

	// Failed parts can be set aside.
	b.caps = []string{"inventory", "updates"}
	h.must("POST", "/api/sites/"+idB+"/refresh", map[string]any{}, nil)
	body = map[string]any{"action": "settings.apply", "site_ids": []string{idA, idB}, "settings": map[string]any{"slug": "lighthouse-connector", "values": map[string]any{"x": 1}, "hashes": map[string]string{}}}
	h.must("POST", "/api/jobs", body, &job)
	if done = h.waitJob(job.ID); done.Total != 1 {
		t.Fatalf("a site without the capability is skipped: %+v", done)
	}
	a.capsLocked = true
	body = map[string]any{"action": "settings.apply", "site_ids": []string{idA}, "settings": map[string]any{"caps": map[string][]string{idA: {"updates"}}}}
	h.must("POST", "/api/jobs", body, &job)
	if done = h.waitJob(job.ID); done.Failed != 1 {
		t.Fatalf("locked rights: %+v", done)
	}
	var res struct {
		Dismissed int `json:"dismissed"`
	}
	h.must("POST", "/api/jobs/"+itoa(job.ID)+"/dismiss", nil, &res)
	h.must("GET", "/api/jobs/"+itoa(job.ID), nil, &done)
	if res.Dismissed != 1 || done.Failed != 0 || done.Dismissed != 1 || done.Items[0].Status != "dismissed" {
		t.Fatalf("dismissed: %d %+v", res.Dismissed, done)
	}

	// Once the site has reported the lock, the job leaves it out with the reason.
	h.must("POST", "/api/sites/"+idA+"/refresh", map[string]any{}, nil)
	if status, message := h.refusal("POST", "/api/jobs", body, nil); status != 400 || !strings.Contains(message, "die Module sind auf der Seite gesperrt") {
		t.Fatalf("locked modules planned: %d %s", status, message)
	}
}
