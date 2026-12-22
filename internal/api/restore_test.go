package api_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/store"
)

// TestRestoreOntoAnotherSite plays a backup of one site onto another: the archives travel in
// pieces, the site unpacks them step by step, and only a site with the right and a current
// connector takes them.
func TestRestoreOntoAnotherSite(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	source := newFakeSite(t)
	source.connector = "0.52.0"
	source.caps = append(source.caps, "backup")
	source.backupParts = [][]byte{zipOf("part.sql", "CREATE TABLE a;\n"), zipOf("wp-config.php", "<?php\n", "index.php", "<?php // start\n")}
	source.backupKinds = []string{"db", "files"}
	sourceID := h.addSite(source, "Alpha", 1, "stable")
	target := newFakeSite(t)
	target.connector = "0.46.3"
	targetID := h.addSite(target, "Beta", 1, "stable")

	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{sourceID}}, &job)
	if done := h.waitJob(job.ID); done.Items[0].Status != "ok" {
		t.Fatalf("backup: %+v", done.Items[0])
	}
	var list []struct {
		ID         int64  `json:"id"`
		SitePrefix string `json:"site_prefix"`
		SiteHome   string `json:"site_home"`
		SiteRoot   string `json:"site_root"`
	}
	h.must("GET", "/api/sites/"+sourceID+"/backups", nil, &list)
	if len(list) != 1 || list[0].SitePrefix != "wp_" || list[0].SiteHome != source.srv.URL || list[0].SiteRoot != "/srv/www" {
		t.Fatalf("facts of the backed-up site: %+v", list)
	}
	backup := list[0].ID
	// restore asks for the restore and gives the status with the answer, or the error message.
	restore := func(site string) (int, map[string]any, string) {
		body, _ := json.Marshal(map[string]any{"site_id": site})
		req, _ := http.NewRequest("POST", h.srv.URL+fmt.Sprintf("/api/backups/%d/restore", backup), bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode >= 400 {
			var e apiError
			json.Unmarshal(raw, &e)
			return resp.StatusCode, nil, e.Error.Message
		}
		var out map[string]any
		json.Unmarshal(raw, &out)
		return resp.StatusCode, out, ""
	}

	// Not without the right, not with an old connector.
	if status, _, msg := restore(sourceID); status != http.StatusBadRequest || !strings.Contains(msg, "Wiederherstellen") {
		t.Fatalf("onto the source without the right: %d %s", status, msg)
	}
	if status, _, msg := restore(targetID); status != http.StatusBadRequest || !strings.Contains(msg, "Wiederherstellen") {
		t.Fatalf("without the right: %d %s", status, msg)
	}
	target.mu.Lock()
	target.caps = append(target.caps, "restore")
	target.mu.Unlock()
	h.must("POST", "/api/sites/"+targetID+"/refresh", map[string]any{}, nil)
	if status, _, msg := restore(targetID); status != http.StatusBadRequest || !strings.Contains(msg, "0.47.0") {
		t.Fatalf("with an old connector: %d %s", status, msg)
	}
	// A backup under the names of a new backup needs a connector that reads them.
	target.mu.Lock()
	target.connector = "0.47.0"
	target.mu.Unlock()
	h.must("POST", "/api/sites/"+targetID+"/refresh", map[string]any{}, nil)
	if status, _, msg := restore(targetID); status != http.StatusBadRequest || !strings.Contains(msg, "0.52.0") {
		t.Fatalf("with a connector that does not read the names: %d %s", status, msg)
	}
	target.mu.Lock()
	target.connector = "0.52.0"
	target.mu.Unlock()
	h.must("POST", "/api/sites/"+targetID+"/refresh", map[string]any{}, nil)
	// The direct way through the jobs is closed: the rights on the backed-up site are checked at the backup.
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "backup.restore", "site_ids": []string{targetID}, "backup_id": backup}, nil); status != http.StatusForbidden {
		t.Fatalf("restore through the jobs: %d", status)
	}

	status, out, msg := restore(targetID)
	if status != http.StatusOK {
		t.Fatalf("restore: %d %s", status, msg)
	}
	done := h.waitJob(int64(out["id"].(float64)))
	if done.Items[0].Status != "ok" || !strings.Contains(done.Items[0].Message, "3 Dateien, 2 Tabellen, 4 Zeilen") {
		t.Fatalf("restore: %+v", done.Items[0])
	}
	// Without "exact", the files of the target the backup does not hold stay, and the job says how many.
	if !strings.Contains(done.Items[0].Message, "unverändert geblieben: 2 Dateien der Zielseite") {
		t.Fatalf("files that stayed are not named: %s", done.Items[0].Message)
	}
	kept, _ := h.app.Store.Backups(sourceID)
	target.mu.Lock()
	start := target.restoreStart
	got := target.restoreGot
	target.mu.Unlock()
	if start["prefix"] != "wp_" || start["home"] != source.srv.URL || start["root"] != "/srv/www" {
		t.Fatalf("restore.start: %v", start)
	}
	for name, archive := range map[string]string{"database": "database.zip", "files": "files.zip"} {
		want := archiveOf(t, h, kept[0], archive)
		if string(got[name]) != string(want) {
			t.Fatalf("archive %s arrived changed: %d of %d bytes", name, len(got[name]), len(want))
		}
		facts, _ := start[name].(map[string]any)
		sum := sha256.Sum256(want)
		if int(facts["size"].(float64)) != len(want) || facts["sha256"] != hex.EncodeToString(sum[:]) {
			t.Fatalf("facts of %s: %v", name, facts)
		}
	}
	// The target reports its inventory afterwards, and both sites carry the restore in the audit log.
	if len(done.Items) < 2 || done.Items[1].Command != store.FinalReport {
		t.Fatalf("no closing report: %+v", done.Items)
	}
	var audit struct{ Entries []store.AuditEntry }
	h.must("GET", "/api/audit?q=backup.restored", nil, &audit)
	seen := map[string]bool{}
	for _, r := range audit.Entries {
		seen[r.Action+" "+r.Target] = true
	}
	if !seen["backup.restored Beta"] || !seen["backup.restored_from Alpha"] {
		t.Fatalf("audit: %v", seen)
	}

	// A site that gives up reports why; the job says so.
	target.mu.Lock()
	target.restoreFail = true
	target.mu.Unlock()
	status, out, msg = restore(targetID)
	if status != http.StatusOK {
		t.Fatalf("second restore: %d %s", status, msg)
	}
	done = h.waitJob(int64(out["id"].(float64)))
	if done.Items[0].Status != "failed" || !strings.Contains(done.Items[0].Message, "verweigert") || !strings.Contains(done.Items[0].Message, "Wartungsmodus") {
		t.Fatalf("failed restore: %+v", done.Items[0])
	}

	// Onto the backed-up site itself, with its present state backed up first.
	source.mu.Lock()
	source.caps = append(source.caps, "restore")
	source.mu.Unlock()
	h.must("POST", "/api/sites/"+sourceID+"/refresh", map[string]any{}, nil)
	before, _ := h.app.Store.Backups(sourceID)
	body, _ := json.Marshal(map[string]any{"site_id": sourceID, "safety": true})
	req, _ := http.NewRequest("POST", h.srv.URL+fmt.Sprintf("/api/backups/%d/restore", backup), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var started map[string]any
	json.NewDecoder(resp.Body).Decode(&started)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("restore onto the source: %d %v", resp.StatusCode, started)
	}
	done = h.waitJob(int64(started["id"].(float64)))
	after, _ := h.app.Store.Backups(sourceID)
	source.mu.Lock()
	gotPrefix := source.restoreStart["prefix"]
	source.mu.Unlock()
	if done.Items[0].Status != "ok" || len(after) != len(before)+1 || after[0].Status != "ok" || gotPrefix != "wp_" {
		t.Fatalf("restore onto the source: %+v, backups %d -> %d", done.Items[0], len(before), len(after))
	}

	// Without the right to back up, the safety backup cannot be made and nothing is touched.
	source.mu.Lock()
	keptCaps := []string{}
	for _, c := range source.caps {
		if c != "backup" {
			keptCaps = append(keptCaps, c)
		}
	}
	source.caps, source.restoreStart = keptCaps, nil
	source.mu.Unlock()
	h.must("POST", "/api/sites/"+sourceID+"/refresh", map[string]any{}, nil)
	resp, err = h.client.Do(func() *http.Request {
		r, _ := http.NewRequest("POST", h.srv.URL+fmt.Sprintf("/api/backups/%d/restore", backup), bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		return r
	}())
	if err != nil {
		t.Fatal(err)
	}
	var refused apiError
	json.NewDecoder(resp.Body).Decode(&refused)
	resp.Body.Close()
	source.mu.Lock()
	untouched := source.restoreStart == nil
	source.mu.Unlock()
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(refused.Error.Message, "Sichern") || !untouched {
		t.Fatalf("safety without the right: %d %+v", resp.StatusCode, refused)
	}

	// Onto another site and afterwards to a new address: the move follows the restore, and only
	// when the restore went through.
	target.mu.Lock()
	target.connector, target.restoreFail = "0.52.0", true
	target.mu.Unlock()
	h.must("POST", "/api/sites/"+targetID+"/refresh", map[string]any{}, nil)
	newHome := strings.Replace(target.srv.URL, "127.0.0.1", "localhost", 1)
	moveBody, _ := json.Marshal(map[string]any{"site_id": targetID, "new_url": newHome})
	moveReq, _ := http.NewRequest("POST", h.srv.URL+fmt.Sprintf("/api/backups/%d/restore", backup), bytes.NewReader(moveBody))
	moveReq.Header.Set("Content-Type", "application/json")
	moveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	moveResp, err := h.client.Do(moveReq)
	if err != nil {
		t.Fatal(err)
	}
	var moveStarted map[string]any
	json.NewDecoder(moveResp.Body).Decode(&moveStarted)
	moveResp.Body.Close()
	if moveResp.StatusCode != http.StatusOK {
		t.Fatalf("restore with move: %d %v", moveResp.StatusCode, moveStarted)
	}
	moved := h.waitJob(int64(moveStarted["id"].(float64)))
	target.mu.Lock()
	movedTo := target.movedTo
	target.restoreFail = false
	target.mu.Unlock()
	if moved.Items[0].Status != "failed" || moved.Items[1].Command != "site.move" || moved.Items[1].Status != "failed" || !strings.Contains(moved.Items[1].Message, "nicht geklappt") || movedTo != "" {
		t.Fatalf("move after a failed restore: %+v, moved to %q", moved.Items, movedTo)
	}
	moveReq, _ = http.NewRequest("POST", h.srv.URL+fmt.Sprintf("/api/backups/%d/restore", backup), bytes.NewReader(moveBody))
	moveReq.Header.Set("Content-Type", "application/json")
	moveReq.Header.Set("Sec-Fetch-Site", "same-origin")
	moveResp, err = h.client.Do(moveReq)
	if err != nil {
		t.Fatal(err)
	}
	moveStarted = map[string]any{}
	json.NewDecoder(moveResp.Body).Decode(&moveStarted)
	moveResp.Body.Close()
	moved = h.waitJob(int64(moveStarted["id"].(float64)))
	target.mu.Lock()
	movedTo = target.movedTo
	target.mu.Unlock()
	if moved.Items[0].Status != "ok" || moved.Items[1].Status != "ok" || movedTo != newHome {
		t.Fatalf("restore with move: %+v, moved to %q", moved.Items, movedTo)
	}
}
