package api_test

import (
	"strings"
	"testing"
)

func TestPackageTransferBetweenInstances(t *testing.T) {
	// The owning instance has a site; the central instance distributes its own plugin there.
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")

	central := newHarness(t)
	central.setupAndLogin()
	results := central.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	versionID := results[0].VersionID

	couple := func(packages int) int64 {
		var tok struct {
			Token string `json:"token"`
		}
		owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Zentrale" + itoa(int64(packages)), "level": 3, "packages": packages}, &tok)
		var remote struct {
			ID int64 `json:"id"`
		}
		central.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner" + itoa(int64(packages)), "url": owner.srv.URL, "token": tok.Token, "group_id": 1}, &remote)
		return remote.ID
	}

	// Without the permission the site of the other instance cannot receive own packages.
	remoteID := couple(0)
	var sites []listedSite
	central.must("GET", "/api/sites", nil, &sites)
	var copyID string
	for _, s := range sites {
		if s.RemoteID == remoteID {
			copyID = s.ID
		}
	}
	if copyID == "" {
		t.Fatal("site of the other instance missing")
	}
	status, _ := central.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{copyID}, "version_id": versionID}, nil)
	if status != 400 {
		t.Fatalf("distribution without package permission: %d", status)
	}
	central.must("DELETE", "/api/coupling/remotes/"+itoa(remoteID), nil, nil)

	// Accepting with release: an unreleased version is refused for a stable site already when planning.
	remoteID = couple(2)
	central.must("GET", "/api/sites", nil, &sites)
	for _, s := range sites {
		if s.RemoteID == remoteID {
			copyID = s.ID
			if s.RemotePackages != 2 {
				t.Fatalf("package permission not synchronised: %d", s.RemotePackages)
			}
		}
	}
	if status, _ := central.call("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{copyID}, "version_id": versionID}, nil); status != 400 {
		t.Fatalf("unreleased version for a stable site: %d", status)
	}
	central.must("POST", "/api/repo/versions/"+itoa(versionID)+"/release", map[string]any{}, nil)
	var job struct {
		ID int64 `json:"id"`
	}
	central.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{copyID}, "version_id": versionID, "activate": true}, &job)
	done := central.waitJob(job.ID)
	if done.OK != 1 {
		t.Fatalf("transfer failed: %+v", done.Items)
	}
	if f.plugins["tool"] != "1.0.0" || !f.active["tool"] {
		t.Fatalf("plugin not installed on the site of the other instance: %v", f.plugins)
	}
	// The owner holds the package in its repository, released and signed with its own key (the fake site checked that).
	_, body := owner.get("/api/repo/plugins")
	if !strings.Contains(body, `"slug":"tool"`) || !strings.Contains(body, `"latest_stable":"1.0.0"`) {
		t.Fatalf("package not in the repository of the owner: %s", body)
	}
	_, audit := owner.get("/api/audit")
	if !strings.Contains(audit, "coupling.package") {
		t.Fatal("transfer not logged at the owner")
	}

	// A version with the same number but other content is refused.
	central.must("DELETE", "/api/repo/versions/"+itoa(versionID), nil, nil)
	again := central.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "changed")}, false)
	central.must("POST", "/api/repo/versions/"+itoa(again[0].VersionID)+"/release", map[string]any{}, nil)
	f.mu.Lock()
	f.plugins["tool"] = "0.9.0"
	f.mu.Unlock()
	owner.must("POST", "/api/sites/"+ownID+"/refresh", map[string]any{}, nil)
	central.must("POST", "/api/coupling/remotes/"+itoa(remoteID)+"/sync", map[string]any{}, nil)
	central.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{copyID}, "version_id": again[0].VersionID}, &job)
	done = central.waitJob(job.ID)
	if done.Failed != 1 || !strings.Contains(done.Items[0].Message, "Versionsnummer") {
		t.Fatalf("conflicting version not refused: %+v", done.Items)
	}
}
