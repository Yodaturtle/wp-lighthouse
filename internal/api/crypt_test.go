package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	yzip "github.com/yeka/zip"
)

// TestEncryptedBackups: a site with encrypted backups keeps them as one AES-encrypted file under
// its password. Lighthouse restores from it as from any backup; downloading it decrypted, or one
// archive of it, takes the password; an encrypted upload needs its password, finds its site by
// what it says it is of, and the same backup is not kept twice.
func TestEncryptedBackups(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.Store.SetSetting("backup_encrypt_new", "1")
	source := newFakeSite(t)
	source.connector = "0.48.0"
	source.caps = append(source.caps, "backup")
	source.backupParts = [][]byte{zipOf("part.sql", "-- WordPress 7.1, table prefix wp_, x\nCREATE TABLE a;\n"), zipOf("wp-config.php", "<?php\n", "index.php", "<?php // start\n")}
	source.backupKinds = []string{"db", "files"}
	sourceID := h.addSite(source, "Alpha", 1, "stable")

	var settings struct {
		Sites []struct {
			SiteID      string `json:"site_id"`
			Schedule    string `json:"schedule"`
			Encrypt     bool   `json:"encrypt"`
			HasPassword bool   `json:"has_password"`
		} `json:"sites"`
		EncryptNew bool `json:"encrypt_new"`
	}
	h.must("GET", "/api/backup-settings", nil, &settings)
	if len(settings.Sites) != 1 || !settings.Sites[0].Encrypt || !settings.Sites[0].HasPassword || settings.Sites[0].Schedule != "group" || !settings.EncryptNew {
		t.Fatalf("settings of a new site: %+v", settings)
	}
	var pw struct {
		Password string `json:"password"`
	}
	h.must("GET", "/api/sites/"+sourceID+"/backup-password", nil, &pw)
	if len(pw.Password) != 35 {
		t.Fatalf("generated password: %q", pw.Password)
	}

	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{sourceID}}, &job)
	if done := h.waitJob(job.ID); done.Items[0].Status != "ok" {
		t.Fatalf("backup: %+v", done.Items[0])
	}
	made, _ := h.app.Store.Backups(sourceID)
	b := made[0]
	if !b.Encrypted || b.Secret == "" || b.Format != 2 {
		t.Fatalf("stored backup: %+v", b)
	}
	// Every object and the manifest lie sealed; nothing of the content is readable.
	stored := poolFiles(h, b.Pool, "objects")
	if len(stored) != 3 {
		t.Fatalf("objects: %v", stored)
	}
	for _, path := range append(stored, poolFiles(h, b.Pool, "points")...) {
		raw, _ := os.ReadFile(path)
		if !strings.Contains(path, "/objects/sealed/") && !strings.Contains(path, "/points/") || bytes.Contains(raw, []byte("CREATE TABLE a")) || bytes.Contains(raw, []byte("wp-config.php")) {
			t.Fatalf("readable in the pool: %s", path)
		}
	}

	ticket := func(archive string, plain bool, password string) (int, string, []byte) {
		var tk struct {
			Ticket string `json:"ticket"`
		}
		status, code := h.call("POST", fmt.Sprintf("/api/backups/%d/ticket", b.ID), map[string]any{"archive": archive, "plain": plain, "password": password}, &tk)
		if status != 200 {
			return status, code, nil
		}
		res, err := h.client.Get(h.srv.URL + "/api/backups/download?ticket=" + tk.Ticket)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, res.Header.Get("Content-Disposition"), body
	}
	entries := func(data []byte, password string) (map[string]string, error) {
		zr, err := yzip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		out := map[string]string{}
		for _, f := range zr.File {
			if f.IsEncrypted() {
				f.SetPassword(password)
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			body, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return nil, err
			}
			out[f.Name] = string(body)
		}
		return out, nil
	}

	// Encrypted as it lies: the archives open only with the password, what it is of is readable.
	status, disp, enc := ticket("all", false, "")
	if status != 200 || !strings.Contains(disp, "verschluesselt") {
		t.Fatalf("encrypted download: %d %s", status, disp)
	}
	if _, err := entries(enc, "falsch-falsch-falsch"); err == nil {
		t.Fatal("opened with a wrong password")
	}
	got, err := entries(enc, pw.Password)
	if err != nil || !strings.Contains(got["lighthouse-backup.json"], b.DBSHA256) || got["WIEDERHERSTELLEN.txt"] == "" {
		t.Fatalf("encrypted bundle: %v %v", err, len(got))
	}
	plainDB := got["database.zip"]
	// Decrypted, and single archives, take the password.
	for _, archive := range []string{"all", "database"} {
		if status, code, _ := ticket(archive, true, ""); status != http.StatusBadRequest || code != "PASSWORD_REQUIRED" {
			t.Fatalf("%s without password: %d %s", archive, status, code)
		}
		if status, code, _ := ticket(archive, true, "nicht-das-passwort"); status != http.StatusBadRequest || code != "WRONG_PASSWORD" {
			t.Fatalf("%s with a wrong password: %d %s", archive, status, code)
		}
	}
	status, _, plain := ticket("all", true, pw.Password)
	if status != 200 {
		t.Fatalf("decrypted download: %d", status)
	}
	if got, err := entries(plain, ""); err != nil || got["database.zip"] != plainDB {
		t.Fatalf("decrypted bundle: %v", err)
	}
	if status, _, db := ticket("database", true, pw.Password); status != 200 || string(db) != plainDB {
		t.Fatalf("decrypted database archive: %d", status)
	}

	// A new password: the encrypted download opens with it.
	var changed struct {
		Password string `json:"password"`
	}
	if status, code := h.call("PUT", "/api/sites/"+sourceID+"/backup-password", map[string]any{"password": "kurz"}, nil); status != http.StatusBadRequest {
		t.Fatalf("short password: %d %s", status, code)
	}
	h.must("PUT", "/api/sites/"+sourceID+"/backup-password", map[string]any{"password": "ein eigenes Passwort 42"}, &changed)
	_, _, enc2 := ticket("all", false, "")
	if got, err := entries(enc2, "ein eigenes Passwort 42"); err != nil || got["database.zip"] != plainDB {
		t.Fatalf("encrypted download after the change: %v", err)
	}
	if status, _, _ := ticket("all", true, pw.Password); status != http.StatusBadRequest {
		t.Fatalf("the old password still works: %d", status)
	}

	// Restored as any backup: the archives arrive decrypted.
	target := newFakeSite(t)
	target.connector = "0.52.0"
	target.caps = append(target.caps, "restore")
	targetID := h.addSite(target, "Beta", 1, "stable")
	var res map[string]any
	h.must("POST", fmt.Sprintf("/api/backups/%d/restore", b.ID), map[string]any{"site_id": targetID}, &res)
	if done := h.waitJob(int64(res["id"].(float64))); done.Items[0].Status != "ok" {
		t.Fatalf("restore: %+v", done.Items[0])
	}
	target.mu.Lock()
	arrived := string(target.restoreGot["database"])
	target.mu.Unlock()
	if arrived != plainDB {
		t.Fatalf("restored database archive: %d of %d bytes", len(arrived), len(plainDB))
	}

	// Free upload of the encrypted download: the same backup is not stored twice.
	freeUpload := func(data []byte, password string) (int, string, map[string]any) {
		var started struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/backups/upload", map[string]any{}, &started)
		if status, out := putPiece(t, h, started.ID, "all", 0, data); status != 200 {
			t.Fatalf("piece: %d %v", status, out)
		}
		var out map[string]any
		status, code := h.call("POST", fmt.Sprintf("/api/backups/%d/upload/finish", started.ID), map[string]any{"password": password}, &out)
		if out == nil {
			out = map[string]any{}
		}
		out["upload_id"] = started.ID
		return status, code, out
	}
	if status, code, out := freeUpload(enc2, ""); status != 200 || out["duplicate"] != true || int64(out["id"].(float64)) != b.ID {
		t.Fatalf("same backup again: %d %s %v", status, code, out)
	}
	// Once it is gone, the upload asks for the password and goes to its site.
	h.must("DELETE", fmt.Sprintf("/api/backups/%d", b.ID), nil, nil)
	status, code, out := freeUpload(enc2, "")
	if status != http.StatusBadRequest || code != "PASSWORD_REQUIRED" {
		t.Fatalf("without password: %d %s", status, code)
	}
	id := out["upload_id"].(int64)
	var finished map[string]any
	if status, code := h.call("POST", fmt.Sprintf("/api/backups/%d/upload/finish", id), map[string]any{"password": "falsch-falsch-falsch"}, nil); status != http.StatusBadRequest || code != "WRONG_PASSWORD" {
		t.Fatalf("wrong password: %d %s", status, code)
	}
	h.must("POST", fmt.Sprintf("/api/backups/%d/upload/finish", id), map[string]any{"password": "ein eigenes Passwort 42"}, &finished)
	if finished["site_id"] != sourceID || finished["encrypted"] != true || finished["db_sha256"] != b.DBSHA256 {
		t.Fatalf("encrypted upload: %v", finished)
	}

	// A site of its own schedule is backed up in its slot and not by its group; it may stay plain.
	h.must("PUT", "/api/backup-settings", map[string]any{"site_ids": []string{sourceID}, "schedule": "own", "weekday": -1, "hour": 4, "keep": 2, "encrypt": false}, nil)
	if s := h.app.Store.SiteBackupSettings(sourceID); s.Schedule != "own" || s.Hour != 4 || s.Keep != 2 || s.Encrypt {
		t.Fatalf("own schedule: %+v", s)
	}
	if status, _ := h.call("PUT", "/api/backup-settings", map[string]any{"site_ids": []string{sourceID}, "schedule": "weekly"}, nil); status != http.StatusBadRequest {
		t.Fatalf("unknown schedule: %d", status)
	}
	now := time.Now()
	slot := time.Date(now.Year(), now.Month(), now.Day(), 4, 30, 0, 0, now.Location())
	if slot.After(now) {
		slot = slot.AddDate(0, 0, -1)
	}
	h.app.RunDueBackups(slot)
	h.app.RunDueBackups(slot)
	jobs, _ := h.app.Store.Jobs(20)
	scheduled := 0
	for _, j := range jobs {
		if j.Kind == "auto.backup" {
			scheduled++
			h.waitJob(j.ID)
		}
	}
	if scheduled != 1 {
		t.Fatalf("scheduled backups: %d", scheduled)
	}
	all, _ := h.app.Store.Backups(sourceID)
	if len(all) != 2 || all[0].Encrypted || !all[1].Encrypted {
		t.Fatalf("backups after the schedule: %+v", all)
	}
}
