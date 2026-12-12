package api_test

import (
	"strings"
	"testing"

	"lighthouse/internal/bundle"
)

func TestBundledConnectorIsOffered(t *testing.T) {
	data, version, ok := bundle.Connector()
	if !ok {
		t.Skip("this build carries no connector")
	}
	again, _, _ := bundle.Connector()
	if string(again) != string(data) {
		t.Fatal("the shipped archive is not built the same way every time")
	}
	h := newHarness(t)
	h.setupAndLogin()
	h.app.ImportBundledConnector() // a second start must not add anything
	var plugins []struct {
		Slug         string `json:"slug"`
		LatestStable string `json:"latest_stable"`
		VersionCount int    `json:"version_count"`
	}
	h.must("GET", "/api/repo/plugins", nil, &plugins)
	found := false
	for _, p := range plugins {
		if p.Slug == bundle.Slug {
			found = p.LatestStable == version && p.VersionCount == 1
		}
	}
	if !found {
		t.Fatalf("shipped connector %s not offered: %+v", version, plugins)
	}
	_, audit := h.get("/api/audit?limit=100")
	if strings.Count(audit, "repo.bundled") != 1 {
		t.Fatal("import not logged exactly once")
	}
}
