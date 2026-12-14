package api_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"lighthouse/internal/app"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// poolFiles lists the files of one kind ("points" or "objects") in the pool of a site.
func poolFiles(h *harness, pool, kind string) []string {
	var out []string
	filepath.WalkDir(filepath.Join(h.app.Cfg.DataDir, "backup-pools", pool, kind), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, path)
		}
		return nil
	})
	return out
}

// archiveOf reads an archive of a backup as Lighthouse hands it out.
func archiveOf(t *testing.T, h *harness, b store.Backup, name string) []byte {
	t.Helper()
	rc, _, err := h.app.OpenArchive(b, name)
	if err != nil {
		t.Fatalf("archive %s: %v", name, err)
	}
	defer rc.Close()
	data, _ := io.ReadAll(rc)
	return data
}

func zipOf(entries ...string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := 0; i+1 < len(entries); i += 2 {
		w, _ := zw.Create(entries[i])
		io.WriteString(w, entries[i+1])
	}
	zw.Close()
	return buf.Bytes()
}

// A backup arrives in parts and becomes two archives: the SQL of the database in one file, the
// files of the site in the other. Entries that would land elsewhere when unpacked are dropped,
// and a site that cheats leaves nothing behind.
func TestBackupOfASite(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.45.0"
	f.backupParts = [][]byte{
		zipOf("part.sql", "CREATE TABLE a;\n"),
		zipOf("part.sql", strings.Repeat("INSERT INTO a VALUES (1);\n", 300)),
		zipOf("wp-config.php", "<?php\n", "wp-content/uploads/bild.txt", "bild"),
		zipOf("../raus.php", "x", "/etc/passwd", "x", "wp-config.php", "doppelt", "index.php", "<?php // start\n"),
	}
	f.backupKinds = []string{"db", "db", "files", "files"}
	id := h.addSite(f, "Alpha", 1, "stable")

	run := func() (string, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{id}}, &job)
		if status != http.StatusOK && status != http.StatusCreated {
			return "refused", ""
		}
		done := h.waitJob(job.ID)
		return done.Items[0].Status, done.Items[0].Message
	}
	if status, _ := run(); status != "refused" {
		t.Fatalf("a site without the right was backed up: %s", status)
	}
	f.mu.Lock()
	f.caps = append(f.caps, "backup")
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, message := run(); status != "ok" || !strings.Contains(message, "2 Tabellen") || !strings.Contains(message, "3 Dateien") {
		t.Fatalf("backup: %s %s", status, message)
	}

	var list []struct {
		ID       int64  `json:"id"`
		Status   string `json:"status"`
		DBSize   int64  `json:"db_size"`
		Files    int    `json:"files"`
		LeftOut  int    `json:"left_out"`
		Notes    string `json:"notes"`
		DBSHA256 string `json:"db_sha256"`
	}
	h.must("GET", "/api/sites/"+id+"/backups", nil, &list)
	if len(list) != 1 || list[0].Status != "ok" || list[0].Files != 3 || list[0].LeftOut != 1 || list[0].DBSize == 0 || len(list[0].DBSHA256) != 64 ||
		!strings.Contains(list[0].Notes, "x.lock") || strings.Count(list[0].Notes, "unzulässigem oder doppeltem Pfad") != 3 || !strings.Contains(list[0].Notes, "Ansichten") {
		t.Fatalf("list of backups: %+v", list)
	}
	// The list of all backups names the site and what it has; the system counts the backup.
	var all struct {
		Backups []struct {
			ID       int64  `json:"id"`
			SiteName string `json:"site_name"`
			SiteGone bool   `json:"site_gone"`
		} `json:"backups"`
		Sites []struct {
			ID      string `json:"id"`
			Allowed bool   `json:"allowed"`
			Count   int    `json:"count"`
			Size    int64  `json:"size"`
			LastAt  int64  `json:"last_at"`
		} `json:"sites"`
	}
	h.must("GET", "/api/backups", nil, &all)
	if len(all.Backups) != 1 || all.Backups[0].ID != list[0].ID || all.Backups[0].SiteName != "Alpha" || all.Backups[0].SiteGone ||
		len(all.Sites) != 1 || !all.Sites[0].Allowed || all.Sites[0].Count != 1 || all.Sites[0].Size < list[0].DBSize || all.Sites[0].LastAt == 0 {
		t.Fatalf("all backups: %+v", all)
	}
	var sys struct {
		Backups     int   `json:"backups"`
		BackupsSize int64 `json:"backups_size"`
	}
	h.must("GET", "/api/system", nil, &sys)
	if sys.Backups != 1 || sys.BackupsSize == 0 {
		t.Fatalf("system without the backup: %+v", sys)
	}
	var dash struct {
		Charts struct {
			Days []struct {
				Day    string `json:"day"`
				OK     int    `json:"ok"`
				Failed int    `json:"failed"`
			} `json:"days"`
			WordPress []struct {
				Label string `json:"label"`
				Value int64  `json:"value"`
			} `json:"wordpress"`
			Backups []struct {
				Label string `json:"label"`
				Value int64  `json:"value"`
				Ref   string `json:"ref"`
			} `json:"backups"`
			Severity map[string]int64 `json:"severity"`
			Groups   []struct {
				Value int64 `json:"value"`
			} `json:"groups"`
			Plugins []struct {
				Ref string `json:"ref"`
			} `json:"plugins"`
			Activity []struct {
				Day string `json:"day"`
			} `json:"activity"`
		} `json:"charts"`
	}
	h.must("GET", "/api/dashboard", nil, &dash)
	if len(dash.Charts.Severity) != 3 || len(dash.Charts.Groups) != 1 || dash.Charts.Groups[0].Value != 1 || len(dash.Charts.Activity) != 14 {
		t.Fatalf("further charts of the overview: %+v", dash.Charts)
	}
	for _, p := range dash.Charts.Plugins {
		if p.Ref == "lighthouse-connector" {
			t.Fatalf("the connector counts among the plugins: %+v", dash.Charts.Plugins)
		}
	}
	today := dash.Charts.Days[len(dash.Charts.Days)-1]
	if len(dash.Charts.Days) != 14 || today.OK == 0 || len(dash.Charts.WordPress) != 1 || dash.Charts.WordPress[0].Value != 1 ||
		len(dash.Charts.Backups) != 1 || dash.Charts.Backups[0].Ref != id || dash.Charts.Backups[0].Value < list[0].DBSize {
		t.Fatalf("charts of the overview: %+v", dash.Charts)
	}
	fetch := func(archive string) []byte {
		var ticket struct {
			Ticket string `json:"ticket"`
		}
		h.must("POST", "/api/backups/"+itoa(list[0].ID)+"/ticket", map[string]any{"archive": archive}, &ticket)
		res, err := h.client.Get(h.srv.URL + "/api/backups/download?ticket=" + ticket.Ticket)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != http.StatusOK || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") {
			t.Fatalf("download of %s: %d %v", archive, res.StatusCode, res.Header)
		}
		if again, _ := h.client.Get(h.srv.URL + "/api/backups/download?ticket=" + ticket.Ticket); again.StatusCode != http.StatusNotFound {
			t.Fatalf("the ticket worked twice: %d", again.StatusCode)
		}
		return body
	}
	read := func(data []byte) map[string]string {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, e := range zr.File {
			rc, _ := e.Open()
			body, _ := io.ReadAll(rc)
			rc.Close()
			out[e.Name] = string(body)
		}
		return out
	}
	db := read(fetch("database"))
	if len(db) != 3 || db["lighthouse-backup.json"] == "" || !strings.HasPrefix(db["database.sql"], "CREATE TABLE a;\nINSERT INTO a") || strings.Count(db["database.sql"], "INSERT") != 300 {
		t.Fatalf("database archive: %d entries, %d bytes", len(db), len(db["database.sql"]))
	}
	files := read(fetch("files"))
	if len(files) != 5 || files["lighthouse-backup.json"] != db["lighthouse-backup.json"] || files["wp-config.php"] != "<?php\n" || files["wp-content/uploads/bild.txt"] != "bild" || files["index.php"] != "<?php // start\n" {
		t.Fatalf("files archive: %v", files)
	}
	// The one-file download holds both archives unchanged, the checksums, the instructions and what it is of.
	bundle := read(fetch("all"))
	dbSum := sha256.Sum256([]byte(bundle["database.zip"]))
	if !strings.Contains(bundle["lighthouse-backup.json"], hex.EncodeToString(dbSum[:])) {
		t.Fatalf("the manifest of the one-file download does not name its database archive: %s", bundle["lighthouse-backup.json"])
	}
	if len(bundle) != 5 || !strings.Contains(bundle["lighthouse-backup.json"], `"db_sha256"`) || bundle["database.zip"] != string(fetch("database")) || bundle["files.zip"] != string(fetch("files")) || !strings.Contains(bundle["SHA256SUMS"], "database.zip") || bundle["WIEDERHERSTELLEN.txt"] == "" {
		t.Fatalf("one-file download: %d entries", len(bundle))
	}
	// Both archives carry the instructions for restoring without Lighthouse, with the facts of the site.
	readme := db["WIEDERHERSTELLEN.txt"]
	for _, want := range []string{"SICHERUNG VON Alpha", "Tabellenpräfix wp_", "WordPress 6.9, PHP 8.4.0, Datenbank 11.8.0-MariaDB", "unzip -o files.zip -d /srv/www", "UPDATE wp_options SET", "DELETE FROM wp_options WHERE option_name LIKE 'lhc\\_%'", "2 Tabellen, 5 Zeilen, 3 Dateien", "mysql -h HOST", "löschen (lighthouse-service)", "wp user delete lighthouse-service --yes", "meta_key = 'lhc_tech_user'"} {
		if !strings.Contains(readme, want) {
			t.Fatalf("readme misses %q:\n%s", want, readme)
		}
	}
	if files["WIEDERHERSTELLEN.txt"] != readme || strings.Contains(readme, "@backup") {
		t.Fatal("the files archive carries another readme, or a reference was not rendered")
	}
	// The backup lies as a manifest and one object per content in the pool of the site.
	kept, _ := h.app.Store.Backups(id)
	if kept[0].Format != 2 || len(poolFiles(h, id, "points")) != 1 || len(poolFiles(h, id, "objects")) != 4 || kept[0].NewBytes == 0 || kept[0].SentBytes == 0 {
		t.Fatalf("stored as: format %d, %d manifests, %d objects", kept[0].Format, len(poolFiles(h, id, "points")), len(poolFiles(h, id, "objects")))
	}
	if f.backupGone == 0 {
		t.Fatal("the site was not told to clear the backup")
	}

	// An account that only updates the site sees no backup and gets none.
	updater := h.asOIDCUser("updater", auth.Grants{Groups: map[int64]int{1: auth.LevelUpdate}})
	if status, _ := updater.call("GET", "/api/sites/"+id+"/backups", nil, nil); status != http.StatusForbidden {
		t.Fatalf("list for an account that does not manage the site: %d", status)
	}
	if status, _ := updater.call("POST", "/api/backups/"+itoa(list[0].ID)+"/ticket", map[string]any{"archive": "database"}, nil); status != http.StatusNotFound {
		t.Fatalf("ticket for an account that does not manage the site: %d", status)
	}

	// A part that is not what the site said: the backup fails and leaves nothing.
	f.mu.Lock()
	f.backupLie = true
	f.mu.Unlock()
	if status, _ := run(); status != "failed" {
		t.Fatalf("a site that cheats was believed: %s", status)
	}
	if len(poolFiles(h, id, "points")) != 1 || len(poolFiles(h, id, "objects")) != 4 {
		t.Fatalf("after a failed backup: %d manifests, %d objects", len(poolFiles(h, id, "points")), len(poolFiles(h, id, "objects")))
	}
	h.must("GET", "/api/sites/"+id+"/backups", nil, &list)
	if len(list) != 2 || list[0].Status != "failed" || list[1].Status != "ok" {
		t.Fatalf("after the failed backup: %+v", list)
	}

	// Backups go with their period, or when deleted.
	h.must("PUT", "/api/settings/retention", map[string]any{"backup_days": 30}, nil)
	h.app.SetClock(func() time.Time { return time.Now().AddDate(0, 0, 31) })
	h.app.EnforceRetention()
	h.app.SetClock(time.Now)
	h.must("GET", "/api/sites/"+id+"/backups", nil, &list)
	if _, err := os.Stat(filepath.Join(h.app.Cfg.DataDir, "backup-pools", id)); len(list) != 0 || err == nil {
		t.Fatalf("after the period: %d backups, pool left: %v", len(list), err)
	}
}

// Backups on the schedule of a site group: once per slot, for the sites that grant the right,
// and only as many per site as the group keeps.
func TestBackupsOnSchedule(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.45.0"
	f.caps = append(f.caps, "backup")
	f.backupParts = [][]byte{zipOf("part.sql", "CREATE TABLE a;\n"), zipOf("index.php", "<?php\n")}
	f.backupKinds = []string{"db", "files"}
	id := h.addSite(f, "Alpha", 1, "stable")
	plain := newFakeSite(t)
	h.addSite(plain, "Ohne Recht", 1, "stable")

	if status, _ := h.call("PATCH", "/api/groups/1", map[string]any{"backup_on": true, "backup_hour": 24}, nil); status != http.StatusBadRequest {
		t.Fatalf("an hour that does not exist: %d", status)
	}
	at := time.Now().Add(26 * time.Hour)
	h.must("PATCH", "/api/groups/1", map[string]any{"backup_on": true, "backup_weekday": -1, "backup_hour": at.Hour(), "backup_keep": 1}, nil)
	count := func() (int, int) {
		var list []struct {
			Status string `json:"status"`
		}
		h.must("GET", "/api/sites/"+id+"/backups", nil, &list)
		done := 0
		for _, b := range list {
			if b.Status == "ok" {
				done++
			}
		}
		return len(list), done
	}
	wait := func(want int) {
		for i := 0; i < 200; i++ {
			if _, done := count(); done >= want {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	// Before its time nothing runs.
	h.app.RunDueBackups(time.Now())
	if all, _ := count(); all != 0 {
		t.Fatalf("a backup ran before its time: %d", all)
	}
	h.app.RunDueBackups(at)
	wait(1)
	h.app.RunDueBackups(at.Add(10 * time.Minute))
	time.Sleep(100 * time.Millisecond)
	if all, done := count(); all != 1 || done != 1 {
		t.Fatalf("after the first slot: %d backups, %d complete", all, done)
	}
	// The next day: a new backup, and the group keeps one per site.
	h.app.RunDueBackups(at.Add(24 * time.Hour))
	for i := 0; i < 200; i++ {
		if len(h.auditActions("job.item_ok")) >= 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if all, done := count(); all != 1 || done != 1 || len(poolFiles(h, id, "points")) != 1 {
		t.Fatalf("after the second slot with one kept: %d backups, %d complete, %d manifests", all, done, len(poolFiles(h, id, "points")))
	}
	if len(h.auditActions("group.backup")) != 1 {
		t.Fatal("the schedule is not in the log")
	}
}

// A backup a coupled instance fetches is noted by the instance that owns the site.
func TestBackupThroughACouplingIsNoted(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.45.0"
	f.backupParts = [][]byte{zipOf("part.sql", "x")}
	f.backupKinds = []string{"db"}
	id := owner.addSite(f, "Alpha", 1, "stable")
	var created struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 3, "sites": true}, &created)
	if status, _ := owner.bearer("POST", "/api/remote/v1/sites/"+id+"/command", created.Token, `{"command":"backup.start","args":{}}`); status != http.StatusConflict {
		t.Fatalf("a backup of a site without the right passed: %d", status)
	}
	f.mu.Lock()
	f.caps = append(f.caps, "backup")
	f.mu.Unlock()
	owner.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, body := owner.bearer("POST", "/api/remote/v1/sites/"+id+"/command", created.Token, `{"command":"backup.start","args":{}}`); status != http.StatusOK || !strings.Contains(body, `"part"`) {
		t.Fatalf("backup through the coupling: %d %s", status, body)
	}
	entries := owner.auditActions("backup.fetch")
	if len(entries) != 1 || !strings.Contains(entries[0].Actor, "Privat") {
		t.Fatalf("the backup is not in the log of the owner: %+v", entries)
	}
}

func TestBackupWaitsForABusySite(t *testing.T) {
	app.SetBackupPatienceForTest(50*time.Millisecond, 5*time.Second)
	t.Cleanup(func() { app.SetBackupPatienceForTest(20*time.Second, 11*time.Minute) })
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.45.0"
	f.caps = append(f.caps, "backup")
	f.backupParts = [][]byte{zipOf("part.sql", "CREATE TABLE a;\n"), zipOf("wp-config.php", "<?php\n")}
	f.backupKinds = []string{"db", "files"}
	id := h.addSite(f, "Alpha", 1, "stable")
	run := func() (string, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{id}}, &job)
		done := h.waitJob(job.ID)
		return done.Items[0].Status, done.Items[0].Message
	}
	// A server in front of the site that is busy for a moment: the backup waits and goes on.
	f.mu.Lock()
	f.unavailable = 3
	f.mu.Unlock()
	if status, message := run(); status != "ok" {
		t.Fatalf("backup did not wait for the busy site: %s %s", status, message)
	}
	// WordPress that stays in maintenance mode: the backup gives up and names the cause.
	app.SetBackupPatienceForTest(20*time.Millisecond, 300*time.Millisecond)
	f.mu.Lock()
	f.unavailable, f.maintenance = 1000, true
	f.mu.Unlock()
	if status, message := run(); status != "failed" || !strings.Contains(message, "Wartungsmodus") {
		t.Fatalf("maintenance mode: %s %s", status, message)
	}
	// Any other command names the server that answered instead of the connector.
	f.mu.Lock()
	f.unavailable, f.maintenance = 1, false
	f.mu.Unlock()
	f.mu.Lock()
	f.unavailable = 5
	f.mu.Unlock()
	status, code := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if code != "UNAVAILABLE" {
		t.Fatalf("unavailable site: %d %s", status, code)
	}
}
