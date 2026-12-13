package api_test

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	yzip "github.com/yeka/zip"

	"lighthouse/internal/store"
)

// A backup that still lies as archives, also under the earlier file names and as one encrypted
// file, is handed out as it is until it is converted; afterwards it lies as objects of its pool,
// holds the same content and restores as before.
func TestEarlierBackupsAreConverted(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("encrypted=%v", encrypted), func(t *testing.T) {
			h := newHarness(t)
			h.setupAndLogin()
			source := newFakeSite(t)
			sourceID := h.addSite(source, "Alpha", 1, "stable")
			password := "ein altes Passwort 4711"

			dump := "-- WordPress 7.1, table prefix wp_, x\nCREATE TABLE a;\n"
			manifest := `{"format":1,"site":{"home":"https://alpha.example","prefix":"wp_","root":"/srv/www","wp":"7.1"},"name":"Alpha","url":"https://alpha.example","created_at":1,"tables":1,"files":2}`
			mkzip := func(entries ...string) []byte {
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				for i := 0; i+1 < len(entries); i += 2 {
					head := &zip.FileHeader{Name: entries[i], Method: zip.Deflate, Modified: time.Unix(1700000000, 0)}
					head.SetMode(0o600)
					w, _ := zw.CreateHeader(head)
					io.WriteString(w, entries[i+1])
				}
				zw.Close()
				return buf.Bytes()
			}
			db := mkzip("datenbank.sql", dump, "WIEDERHERSTELLEN.txt", "x", "lighthouse-backup.json", manifest)
			files := mkzip("wp-config.php", "<?php\n", "wp-content/uploads/bild.txt", "bild", "WIEDERHERSTELLEN.txt", "x", "lighthouse-backup.json", manifest)
			sum := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

			folder := "earlierBackup1"
			dir := filepath.Join(h.app.Cfg.DataDir, "backups", folder)
			os.MkdirAll(dir, 0o750)
			b := store.Backup{SiteID: sourceID, SiteName: "Alpha", SiteURL: source.srv.URL, Folder: folder, CreatedBy: "admin", CreatedAt: time.Now().Unix()}
			id, err := h.app.Store.CreateBackup(b)
			if err != nil {
				t.Fatal(err)
			}
			b.ID, b.Status, b.Tables, b.Files, b.FinishedAt = id, "ok", 1, 2, time.Now().Unix()
			b.SitePrefix, b.SiteHome, b.SiteRoot, b.SiteWP = "wp_", "https://alpha.example", "/srv/www", "7.1"
			b.DBSize, b.DBSHA256, b.FilesSize, b.FilesSHA256 = int64(len(db)), sum(db), int64(len(files)), sum(files)
			if err := h.app.Store.FinishBackup(b); err != nil {
				t.Fatal(err)
			}
			if encrypted {
				var buf bytes.Buffer
				zw := yzip.NewWriter(&buf)
				for _, e := range []struct {
					name string
					data []byte
				}{{"lighthouse-backup.json", []byte(manifest)}, {"SHA256SUMS", []byte("x")}, {"datenbank.zip", db}, {"dateien.zip", files}} {
					head := &yzip.FileHeader{Name: e.name, Method: yzip.Store}
					if e.name != "lighthouse-backup.json" {
						head.SetPassword(password)
						head.SetEncryptionMethod(yzip.AES256Encryption)
					}
					w, _ := zw.CreateHeader(head)
					w.Write(e.data)
				}
				zw.Close()
				os.WriteFile(filepath.Join(dir, "sicherung.zip"), buf.Bytes(), 0o640)
				secret, _ := h.app.Keys.Encrypt(password)
				h.app.Store.SealBackup(id, secret, int64(buf.Len()), sum(buf.Bytes()))
				// The site has a password of its own by now; the backup opens with that one.
				h.must("PUT", "/api/sites/"+sourceID+"/backup-password", map[string]any{"password": password}, nil)
			} else {
				os.WriteFile(filepath.Join(dir, "datenbank.zip"), db, 0o640)
				os.WriteFile(filepath.Join(dir, "dateien.zip"), files, 0o640)
			}
			b, _ = h.app.Store.Backup(id)
			if names := h.app.BackupNames(b); names.Database != "datenbank.zip" || names.Files != "dateien.zip" || names.Bundle != "sicherung.zip" {
				t.Fatalf("names of an earlier backup: %+v", names)
			}

			download := func(archive string) []byte {
				var tk struct {
					Ticket string `json:"ticket"`
				}
				h.must("POST", fmt.Sprintf("/api/backups/%d/ticket", id), map[string]any{"archive": archive, "plain": encrypted, "password": password}, &tk)
				res, err := h.client.Get(h.srv.URL + "/api/backups/download?ticket=" + tk.Ticket)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				body, _ := io.ReadAll(res.Body)
				if res.StatusCode != http.StatusOK {
					t.Fatalf("download %s: %d %s", archive, res.StatusCode, body)
				}
				return body
			}
			entries := func(data []byte) map[string]string {
				zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
				if err != nil {
					t.Fatal(err)
				}
				out := map[string]string{}
				for _, f := range zr.File {
					rc, _ := f.Open()
					body, _ := io.ReadAll(rc)
					rc.Close()
					out[f.Name] = string(body)
				}
				return out
			}
			// Before: handed out as it lies.
			if got := download("database"); !bytes.Equal(got, db) {
				t.Fatalf("database archive before converting: %d of %d bytes", len(got), len(db))
			}

			h.app.ConvertBackups()
			b, _ = h.app.Store.Backup(id)
			if b.Format != 2 || b.Encrypted != encrypted || b.Files != 2 {
				t.Fatalf("after converting: %+v", b)
			}
			if _, err := os.Stat(dir); err == nil {
				t.Fatal("the folder of archives stayed")
			}
			gotDB := entries(download("database"))
			gotFiles := entries(download("files"))
			if gotDB["database.sql"] != dump || gotFiles["wp-config.php"] != "<?php\n" || gotFiles["wp-content/uploads/bild.txt"] != "bild" || gotDB["WIEDERHERSTELLEN.txt"] == "" {
				t.Fatalf("content after converting: %v %v", gotDB, gotFiles)
			}
			zr, _ := zip.NewReader(bytes.NewReader([]byte(download("files"))), int64(len(download("files"))))
			for _, f := range zr.File {
				if f.Name == "wp-config.php" && (f.Mode().Perm() != 0o600 || f.Modified.Unix() != 1700000000) {
					t.Fatalf("mode and time of a file: %v %v", f.Mode(), f.Modified)
				}
			}

			// It restores like any backup.
			target := newFakeSite(t)
			target.connector = "0.52.0"
			target.caps = append(target.caps, "restore")
			targetID := h.addSite(target, "Beta", 1, "stable")
			var res map[string]any
			h.must("POST", fmt.Sprintf("/api/backups/%d/restore", id), map[string]any{"site_id": targetID}, &res)
			if done := h.waitJob(int64(res["id"].(float64))); done.Items[0].Status != "ok" {
				t.Fatalf("restore: %+v", done.Items[0])
			}
			target.mu.Lock()
			arrived := target.restoreGot["database"]
			target.mu.Unlock()
			if got := entries(arrived); got["database.sql"] != dump {
				t.Fatalf("restored database archive: %v", got)
			}
		})
	}
}
