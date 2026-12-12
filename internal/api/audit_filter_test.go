package api_test

import (
	"strings"
	"testing"
)

func TestAuditFilters(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.Audit("anna", "", "repo.upload", "lh-demo", "Version 1.0.0")
	h.app.Store.Audit("bernd", "", "repo.delete", "lh-alt", "")
	h.app.Store.Audit("bernd", "", "site.update", "Eins", "100%_sicher")
	h.app.Store.Audit("bernd", "", "repository", "x", "kein Bereich repo")

	type page struct {
		Entries []struct {
			Actor  string `json:"actor"`
			Action string `json:"action"`
		} `json:"entries"`
		Total  int      `json:"total"`
		Actors []string `json:"actors"`
		Areas  []string `json:"areas"`
	}
	var p page
	h.must("GET", "/api/audit?area=repo&facets=1", nil, &p)
	// The bundled connector adds entries of its own; "repository" is no part of the area "repo".
	for _, e := range p.Entries {
		if !strings.HasPrefix(e.Action, "repo.") {
			t.Fatalf("area filter: %+v", p)
		}
	}
	if p.Total != len(p.Entries) || p.Entries[0].Action != "repo.delete" || p.Entries[1].Action != "repo.upload" {
		t.Fatalf("area filter: %+v", p)
	}
	if !contains(p.Areas, "repo") || !contains(p.Areas, "site") || !contains(p.Areas, "repository") || !contains(p.Actors, "anna") || !contains(p.Actors, "bernd") {
		t.Fatalf("facets: %+v %+v", p.Areas, p.Actors)
	}
	h.must("GET", "/api/audit?area=repo&actor=bernd", nil, &p)
	if p.Total != 1 || p.Entries[0].Action != "repo.delete" {
		t.Fatalf("area and actor: %+v", p)
	}
	// Several actors or areas match any of them.
	h.must("GET", "/api/audit?actor=anna&actor=bernd&area=repo", nil, &p)
	if p.Total < 2 {
		t.Fatalf("two actors: %+v", p)
	}
	for _, e := range p.Entries {
		if (e.Actor != "anna" && e.Actor != "bernd") || !strings.HasPrefix(e.Action, "repo.") {
			t.Fatalf("entry outside the filter: %+v", e)
		}
	}
	h.must("GET", "/api/audit?area=repo&area=site&actor=bernd", nil, &p)
	if p.Total < 1 {
		t.Fatalf("two areas: %+v", p)
	}
	// The wildcards of LIKE are taken literally.
	h.must("GET", "/api/audit?q=0%25_s", nil, &p)
	if p.Total != 1 || p.Entries[0].Action != "site.update" {
		t.Fatalf("search with wildcards: %+v", p)
	}
	h.must("GET", "/api/audit?q=0__s", nil, &p)
	if p.Total != 0 {
		t.Fatalf("underscore matched any character: %+v", p)
	}
	h.must("GET", "/api/audit?days=1&actor=anna", nil, &p)
	if p.Total != 1 {
		t.Fatalf("period: %+v", p)
	}
	status, body := h.get("/api/export/audit.csv?actor=anna")
	if status != 200 || !strings.Contains(body, "repo.upload") || strings.Contains(body, "repo.delete") {
		t.Fatalf("export with filter: %d %s", status, body)
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
