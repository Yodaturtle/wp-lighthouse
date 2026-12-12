package api_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"lighthouse/internal/store"
	"net/http"
	"os"
	"strings"
	"testing"
)

// putPiece sends one piece of an archive of an uploaded backup.
func putPiece(t *testing.T, h *harness, id int64, archive string, offset int, data []byte) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest("PUT", h.srv.URL+fmt.Sprintf("/api/backups/%d/upload/%s?offset=%d", id, archive, offset), bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// uploadBackup uploads two archives in two pieces each and finishes the upload.
func uploadBackup(t *testing.T, h *harness, siteID string, db, files []byte) (int, map[string]any) {
	t.Helper()
	var started struct {
		ID    int64 `json:"id"`
		Piece int   `json:"piece"`
	}
	h.must("POST", "/api/sites/"+siteID+"/backups/upload", map[string]any{}, &started)
	if started.Piece < 1<<20 {
		t.Fatalf("piece size %d", started.Piece)
	}
	for name, data := range map[string][]byte{"database": db, "files": files} {
		half := len(data) / 2
		if status, out := putPiece(t, h, started.ID, name, 0, data[:half]); status != 200 || int(out["size"].(float64)) != half {
			t.Fatalf("first piece of %s: %d %v", name, status, out)
		}
		// A piece in the wrong place is refused and leaves the archive as it was.
		if status, _ := putPiece(t, h, started.ID, name, half+5, data[half:]); status != http.StatusConflict {
			t.Fatalf("piece out of order: %d", status)
		}
		if status, out := putPiece(t, h, started.ID, name, half, data[half:]); status != 200 || int(out["size"].(float64)) != len(data) {
			t.Fatalf("second piece of %s: %d %v", name, status, out)
		}
	}
	var finished map[string]any
	status, code := h.call("POST", fmt.Sprintf("/api/backups/%d/upload/finish", started.ID), map[string]any{}, &finished)
	if status != 200 {
		return status, map[string]any{"code": code, "id": started.ID}
	}
	return status, finished
}

// TestUploadBackupFromElsewhere: a backup made by another instance is uploaded into the backups
// of a site here and can be restored; what it is of comes from its manifest, or for older
// backups from the head and the options of the dump.
func TestUploadBackupFromElsewhere(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	source := newFakeSite(t)
	source.connector = "0.48.0"
	source.caps = append(source.caps, "backup")
	source.backupParts = [][]byte{zipOf("part.sql", "-- WordPress 7.1, table prefix wp_, x\nCREATE TABLE a;\n"), zipOf("wp-config.php", "<?php\n", "index.php", "<?php // start\n")}
	source.backupKinds = []string{"db", "files"}
	sourceID := h.addSite(source, "Alpha", 1, "stable")
	target := newFakeSite(t)
	target.connector = "0.52.0"
	target.caps = append(target.caps, "restore")
	targetID := h.addSite(target, "Beta", 1, "stable")

	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{sourceID}}, &job)
	h.waitJob(job.ID)
	made, _ := h.app.Store.Backups(sourceID)
	db, _ := os.ReadFile(h.app.BackupPath(made[0], "database.zip"))
	files, _ := os.ReadFile(h.app.BackupPath(made[0], "files.zip"))
	// Both archives carry the manifest.
	for _, data := range [][]byte{db, files} {
		zr, _ := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		found := false
		for _, f := range zr.File {
			if f.Name == "lighthouse-backup.json" {
				rc, _ := f.Open()
				raw, _ := io.ReadAll(rc)
				rc.Close()
				found = strings.Contains(string(raw), `"prefix": "wp_"`) && strings.Contains(string(raw), `"name": "Alpha"`)
			}
		}
		if !found {
			t.Fatal("archive without manifest")
		}
	}

	status, up := uploadBackup(t, h, targetID, db, files)
	if status != 200 || up["origin"] != "upload" || up["site_name"] != "Alpha" || up["site_prefix"] != "wp_" || up["status"] != "ok" || up["db_sha256"] != made[0].DBSHA256 {
		t.Fatalf("upload: %d %v", status, up)
	}
	// The one-file download goes up again as it is, in pieces, and is taken apart here. The same
	// backup is not kept twice: the first time it joins the upload before.
	var bundle bytes.Buffer
	if err := h.app.SendBundle(&bundle, made[0], false); err != nil {
		t.Fatal(err)
	}
	data := bundle.Bytes()
	sendBundle := func() (int, string, map[string]any, int64) {
		var one struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/sites/"+targetID+"/backups/upload", map[string]any{}, &one)
		if status, out := putPiece(t, h, one.ID, "all", 0, data[:len(data)/2]); status != 200 {
			t.Fatalf("first piece of the bundle: %d %v", status, out)
		}
		if status, out := putPiece(t, h, one.ID, "all", len(data)/2, data[len(data)/2:]); status != 200 {
			t.Fatalf("second piece of the bundle: %d %v", status, out)
		}
		var out map[string]any
		status, code := h.call("POST", fmt.Sprintf("/api/backups/%d/upload/finish", one.ID), map[string]any{}, &out)
		return status, code, out, one.ID
	}
	status, code, again, againID := sendBundle()
	if status != 200 || again["duplicate"] != true || int64(again["id"].(float64)) != int64(up["id"].(float64)) {
		t.Fatalf("same backup again: %d %s %v", status, code, again)
	}
	if _, err := h.app.Store.Backup(againID); err == nil {
		t.Fatal("the duplicate stayed")
	}
	h.must("DELETE", fmt.Sprintf("/api/backups/%d", int64(up["id"].(float64))), nil, nil)
	status, code, fromBundle, oneID := sendBundle()
	if status != 200 || fromBundle["duplicate"] == true || fromBundle["db_sha256"] != made[0].DBSHA256 || fromBundle["files_sha256"] != made[0].FilesSHA256 || fromBundle["site_prefix"] != "wp_" {
		t.Fatalf("upload of the bundle: %d %s %v", status, code, fromBundle)
	}
	if _, err := os.Stat(h.app.BackupPath(store.Backup{Folder: fromBundleFolder(h, oneID)}, "backup.zip")); err == nil {
		t.Fatal("the bundle stayed after taking it apart")
	}
	list, _ := h.app.Store.Backups(targetID)
	if len(list) != 1 || list[0].Origin != "upload" {
		t.Fatalf("backups of the target: %+v", list)
	}
	// It is restored onto the site it was uploaded to, as a test copy and exactly.
	var res map[string]any
	if status, code := h.call("POST", fmt.Sprintf("/api/backups/%d/restore", list[0].ID), map[string]any{"site_id": targetID, "exact": true, "test_copy": true}, &res); status != http.StatusBadRequest {
		t.Fatalf("exact without safety: %d %s", status, code)
	}
	target.mu.Lock()
	target.caps = append(target.caps, "backup")
	target.backupParts = [][]byte{zipOf("part.sql", "-- WordPress 7.1, table prefix wp_, x\n"), zipOf("index.php", "<?php\n")}
	target.backupKinds = []string{"db", "files"}
	target.mu.Unlock()
	h.must("POST", "/api/sites/"+targetID+"/refresh", map[string]any{}, nil)
	h.must("POST", fmt.Sprintf("/api/backups/%d/restore", list[0].ID), map[string]any{"site_id": targetID, "safety": true, "exact": true, "test_copy": true}, &res)
	done := h.waitJob(int64(res["id"].(float64)))
	target.mu.Lock()
	start := target.restoreStart
	target.mu.Unlock()
	if done.Items[0].Status != "ok" || start["exact"] != true || start["testcopy"] != true || start["home"] != source.srv.URL || !strings.Contains(done.Items[0].Message, "Testkopie") {
		t.Fatalf("restore of the upload: %+v %v", done.Items[0], start)
	}

	// An older backup without manifest: the facts come from the dump.
	dump := "-- https://old.example\n-- 2026-01-01\n-- WordPress 6.9, table prefix old_, x\nINSERT INTO `old_posts` VALUES\n(1,'home','https://wrong.example','on');\nINSERT INTO `old_options` (`option_id`,`option_name`,`option_value`,`autoload`) VALUES\n(1,'siteurl','https:\\/\\/old.example','on'),\n(2,'home','https:\\/\\/old.example','on');\n"
	status, up = uploadBackup(t, h, targetID, zipOf("datenbank.sql", dump), zipOf("index.php", "<?php\n"))
	if status != 200 || up["site_prefix"] != "old_" || up["site_home"] != "https://old.example" || up["site_wp"] != "6.9" {
		t.Fatalf("upload without manifest: %d %v", status, up)
	}
	// Archives that are no backup are refused, and the upload can be dropped.
	status, up = uploadBackup(t, h, targetID, zipOf("readme.txt", "x"), zipOf("index.php", "<?php\n"))
	if status != http.StatusBadRequest {
		t.Fatalf("archive without dump: %d %v", status, up)
	}
	if status, code := h.call("DELETE", fmt.Sprintf("/api/backups/%d", up["id"].(int64)), nil, nil); status != 200 {
		t.Fatalf("drop the upload: %d %s", status, code)
	}
	status, up = uploadBackup(t, h, targetID, []byte("kein zip"), zipOf("index.php", "<?php\n"))
	if status != http.StatusBadRequest {
		t.Fatalf("no zip: %d %v", status, up)
	}
}

// fromBundleFolder names the folder of a backup.
func fromBundleFolder(h *harness, id int64) string {
	b, _ := h.app.Store.Backup(id)
	return b.Folder
}
