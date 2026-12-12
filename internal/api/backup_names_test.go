package api_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	yzip "github.com/yeka/zip"
)

// A backup stored under the earlier file names stays what it was: it is handed out under those
// names and restores through a connector that knows only them.
func TestBackupsUnderEarlierNames(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(fmt.Sprintf("encrypted=%v", encrypted), func(t *testing.T) {
			h := newHarness(t)
			h.setupAndLogin()
			if encrypted {
				h.app.Store.SetSetting("backup_encrypt_new", "1")
			}
			source := newFakeSite(t)
			source.connector = "0.48.0"
			source.caps = append(source.caps, "backup")
			source.backupParts = [][]byte{zipOf("part.sql", "-- WordPress 7.1, table prefix wp_, x\nCREATE TABLE a;\n"), zipOf("wp-config.php", "<?php\n", "index.php", "<?php // start\n")}
			source.backupKinds = []string{"db", "files"}
			sourceID := h.addSite(source, "Alpha", 1, "stable")
			var job struct {
				ID int64 `json:"id"`
			}
			h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{sourceID}}, &job)
			if done := h.waitJob(job.ID); done.Items[0].Status != "ok" {
				t.Fatalf("backup: %+v", done.Items[0])
			}
			made, _ := h.app.Store.Backups(sourceID)
			b := made[0]
			if names := h.app.BackupNames(b); names.Database != "database.zip" || names.Bundle != "backup.zip" || names.Dump != "database.sql" {
				t.Fatalf("names of a new backup: %+v", names)
			}
			password := ""
			if encrypted {
				var pw struct {
					Password string `json:"password"`
				}
				h.must("GET", "/api/sites/"+sourceID+"/backup-password", nil, &pw)
				password = pw.Password
			}
			read := func(data []byte) map[string][]byte {
				zr, err := yzip.NewReader(bytes.NewReader(data), int64(len(data)))
				if err != nil {
					t.Fatal(err)
				}
				out := map[string][]byte{}
				for _, f := range zr.File {
					if f.IsEncrypted() {
						f.SetPassword(password)
					}
					rc, err := f.Open()
					if err != nil {
						t.Fatal(err)
					}
					out[f.Name], _ = io.ReadAll(rc)
					rc.Close()
				}
				return out
			}

			// The folder is put into the state it had with the earlier names.
			dir := filepath.Dir(h.app.BackupPath(b, "x"))
			earlier := map[string]string{"database.zip": "datenbank.zip", "files.zip": "dateien.zip"}
			var plainDB []byte
			if encrypted {
				raw, err := os.ReadFile(filepath.Join(dir, "backup.zip"))
				if err != nil {
					t.Fatal(err)
				}
				had := read(raw)
				plainDB = had["database.zip"]
				var buf bytes.Buffer
				zw := yzip.NewWriter(&buf)
				for _, name := range []string{"lighthouse-backup.json", "WIEDERHERSTELLEN.txt", "SHA256SUMS", "database.zip", "files.zip"} {
					as := name
					if renamed, ok := earlier[name]; ok {
						as = renamed
					}
					head := &yzip.FileHeader{Name: as, Method: yzip.Store}
					if name != "lighthouse-backup.json" && name != "WIEDERHERSTELLEN.txt" {
						head.SetPassword(password)
						head.SetEncryptionMethod(yzip.AES256Encryption)
					}
					w, err := zw.CreateHeader(head)
					if err != nil {
						t.Fatal(err)
					}
					w.Write(had[name])
				}
				zw.Close()
				if err := os.WriteFile(filepath.Join(dir, "sicherung.zip"), buf.Bytes(), 0o640); err != nil {
					t.Fatal(err)
				}
				os.Remove(filepath.Join(dir, "backup.zip"))
			} else {
				plainDB, _ = os.ReadFile(filepath.Join(dir, "database.zip"))
				for now, before := range earlier {
					if err := os.Rename(filepath.Join(dir, now), filepath.Join(dir, before)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if names := h.app.BackupNames(b); names.Database != "datenbank.zip" || names.Files != "dateien.zip" || names.Bundle != "sicherung.zip" {
				t.Fatalf("names of an earlier backup: %+v", names)
			}

			download := func(archive string) []byte {
				var tk struct {
					Ticket string `json:"ticket"`
				}
				h.must("POST", fmt.Sprintf("/api/backups/%d/ticket", b.ID), map[string]any{"archive": archive, "plain": encrypted, "password": password}, &tk)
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
			bundle := read(download("all"))
			if len(bundle) != 5 || !bytes.Equal(bundle["datenbank.zip"], plainDB) || len(bundle["dateien.zip"]) == 0 || len(bundle["WIEDERHERSTELLEN.txt"]) == 0 || len(bundle["SHA256SUMS"]) == 0 {
				t.Fatalf("one-file download of an earlier backup: %d entries", len(bundle))
			}
			if got := download("database"); !bytes.Equal(got, plainDB) {
				t.Fatalf("database archive of an earlier backup: %d of %d bytes", len(got), len(plainDB))
			}

			// A connector from before the new names takes it in.
			target := newFakeSite(t)
			target.connector = "0.47.0"
			target.caps = append(target.caps, "restore")
			targetID := h.addSite(target, "Beta", 1, "stable")
			var res map[string]any
			h.must("POST", fmt.Sprintf("/api/backups/%d/restore", b.ID), map[string]any{"site_id": targetID}, &res)
			if done := h.waitJob(int64(res["id"].(float64))); done.Items[0].Status != "ok" {
				t.Fatalf("restore: %+v", done.Items[0])
			}
			target.mu.Lock()
			arrived := target.restoreGot["database"]
			target.mu.Unlock()
			if !bytes.Equal(arrived, plainDB) {
				t.Fatalf("restored database archive: %d of %d bytes", len(arrived), len(plainDB))
			}
		})
	}
}
