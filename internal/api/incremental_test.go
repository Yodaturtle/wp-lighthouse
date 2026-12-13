package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/store"
)

// fakeTable and fakeFile are what a site that backs up incrementally holds.
type fakeTable struct{ name, sql, check string }
type fakeFile struct {
	path, content string
	mtime         int64
	mode          int
}

// fakeIncremental answers the commands of an incremental backup the way the connector does:
// tables whose check Lighthouse knows are left out, the files are listed first and only the ones
// asked for are sent.
type fakeIncremental struct {
	tables []fakeTable
	files  []fakeFile
	// state of the backup under way
	known     map[string]any
	parts     []map[string]any
	payloads  [][]byte
	at        int
	order     []map[string]any
	listed    bool
	wanted    []int
	part      []byte
	sentFiles []string
	sentSQL   []string
}

func (x *fakeIncremental) status(f *fakeSite) map[string]any {
	st := map[string]any{"status": "done", "phase": "done", "tables": len(x.tables), "table": len(x.tables), "rows": 5, "views": 0, "files": len(x.files), "taken": len(x.wanted), "left_out": 0,
		"site": map[string]any{"home": f.srv.URL, "siteurl": f.srv.URL, "prefix": "wp_", "wp": "6.9", "php": "8.4.0", "db": "11.8.0-MariaDB", "charset": "utf8mb4", "collate": "utf8mb4_unicode_520_ci", "root": "/srv/www", "tech": []string{"lighthouse-service"}},
		"log":  []string{}, "db_order": x.order}
	switch {
	case x.at < len(x.parts):
		x.part = x.payloads[x.at]
		st["status"], st["phase"], st["part"] = "part", x.parts[x.at]["kind"], x.parts[x.at]
	case !x.listed:
		st["status"], st["phase"], st["count"] = "list", "files", len(x.files)
	}
	return st
}

func (x *fakeIncremental) command(f *fakeSite, cmd string, args map[string]any) map[string]any {
	switch cmd {
	case "backup.start":
		x.known, _ = args["known"].(map[string]any)
		x.parts, x.payloads, x.at, x.order, x.listed, x.wanted, x.sentFiles, x.sentSQL = nil, nil, 0, []map[string]any{}, false, nil, nil, nil
		for _, t := range x.tables {
			if t.check != "" && x.known[t.name] == t.check {
				x.order = append(x.order, map[string]any{"n": t.name, "c": t.check, "same": true})
				continue
			}
			x.order = append(x.order, map[string]any{"n": t.name, "c": t.check, "same": false})
			x.add("db", zipOf("part.sql", t.sql), map[string]any{"table": t.name, "end": true, "check": t.check})
			x.sentSQL = append(x.sentSQL, t.name)
		}
	case "backup.done":
		x.at++
	case "backup.list":
		from := int(args["from"].(float64))
		var entries [][]any
		end := min(from+2, len(x.files))
		for _, file := range x.files[from:end] {
			entries = append(entries, []any{file.path, len(file.content), file.mtime, file.mode})
		}
		next := end
		if end >= len(x.files) {
			next = -1
		}
		return map[string]any{"entries": entries, "next": next}
	case "backup.want":
		x.listed = true
		for _, r := range args["ranges"].([]any) {
			pair := r.([]any)
			for i := int(pair[0].(float64)); i < int(pair[1].(float64)); i++ {
				x.wanted = append(x.wanted, i)
			}
		}
		if len(x.wanted) > 0 {
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			for _, i := range x.wanted {
				file := x.files[i]
				w, _ := zw.CreateHeader(&zip.FileHeader{Name: file.path, Method: zip.Deflate, Modified: time.Unix(file.mtime, 0)})
				io.WriteString(w, file.content)
				x.sentFiles = append(x.sentFiles, file.path)
			}
			zw.Close()
			x.add("files", buf.Bytes(), nil)
		}
	}
	return x.status(f)
}

func (x *fakeIncremental) add(kind string, payload []byte, extra map[string]any) {
	sum := sha256.Sum256(payload)
	part := map[string]any{"n": len(x.parts), "kind": kind, "size": len(payload), "sha256": hex.EncodeToString(sum[:])}
	for k, v := range extra {
		part[k] = v
	}
	x.parts = append(x.parts, part)
	x.payloads = append(x.payloads, payload)
}

// TestIncrementalBackups: a site with a connector that backs up incrementally sends only what
// changed; every backup still holds everything and restores on its own; removing backups removes
// the contents only they held; a damaged object is found and brought again by the next backup.
func TestIncrementalBackups(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "1.2.0"
	f.caps = append(f.caps, "backup")
	inc := &fakeIncremental{
		tables: []fakeTable{{"#head", "-- https://alpha.example\n-- WordPress 6.9, table prefix wp_\n\nSET NAMES utf8mb4;\n\n", ""},
			{"wp_options", "-- wp_options\nDROP TABLE IF EXISTS `wp_options`;\nCREATE TABLE `wp_options` (a int);\n\nINSERT INTO `wp_options` VALUES (1);\n\n", "c1"},
			{"wp_posts", "-- wp_posts\nDROP TABLE IF EXISTS `wp_posts`;\nCREATE TABLE `wp_posts` (a int);\n\nINSERT INTO `wp_posts` VALUES (1);\n\n", "p1"},
			{"#tail", "DROP VIEW IF EXISTS `wp_view`;\nCREATE VIEW `wp_view` AS SELECT 1;\n\nSET FOREIGN_KEY_CHECKS=1;\n", ""}},
		files: []fakeFile{{"wp-config.php", "<?php // config\n", 100, 0o640}, {"index.php", "<?php // index\n", 100, 0o644},
			{"wp-content/uploads/a.txt", "A", 100, 0o644}, {"wp-content/uploads/b.txt", "B", 100, 0o644}, {"wp-content/uploads/copy.txt", "A", 100, 0o644}},
	}
	f.inc = inc
	id := h.addSite(f, "Alpha", 1, "stable")

	run := func() (string, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{id}}, &job)
		done := h.waitJob(job.ID)
		return done.Items[0].Status, done.Items[0].Message
	}
	content := func(b store.Backup) (string, map[string]string) {
		read := func(data []byte) map[string]string {
			zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, e := range zr.File {
				if e.Name == "WIEDERHERSTELLEN.txt" || e.Name == "lighthouse-backup.json" {
					continue
				}
				rc, _ := e.Open()
				body, _ := io.ReadAll(rc)
				rc.Close()
				out[e.Name] = string(body)
			}
			return out
		}
		return read(archiveOf(t, h, b, "database.zip"))["database.sql"], read(archiveOf(t, h, b, "files.zip"))
	}
	dump := func() string {
		var out strings.Builder
		for _, table := range inc.tables {
			out.WriteString(table.sql)
		}
		return out.String()
	}
	files := func() map[string]string {
		out := map[string]string{}
		for _, file := range inc.files {
			out[file.path] = file.content
		}
		return out
	}
	same := func(a, b map[string]string) bool {
		if len(a) != len(b) {
			return false
		}
		for k, v := range a {
			if b[k] != v {
				return false
			}
		}
		return true
	}

	// The first backup sends everything; the same content lies once.
	if status, message := run(); status != "ok" || !strings.Contains(message, "5 Dateien") {
		t.Fatalf("first backup: %s %s", status, message)
	}
	list, _ := h.app.Store.Backups(id)
	first := list[0]
	if len(inc.sentFiles) != 5 || len(inc.sentSQL) != 4 || first.Format != 2 || first.SentBytes == 0 || first.NewBytes == 0 {
		t.Fatalf("first backup sent %v %v, stored %+v", inc.sentFiles, inc.sentSQL, first)
	}
	if objects := len(poolFiles(h, id, "objects")); objects != 8 {
		t.Fatalf("objects after the first backup: %d", objects)
	}
	if sql, got := content(first); sql != dump() || !same(got, files()) {
		t.Fatalf("content of the first backup: %q %v", sql, got)
	}
	zr, _ := zip.NewReader(bytes.NewReader(archiveOf(t, h, first, "files.zip")), int64(len(archiveOf(t, h, first, "files.zip"))))
	for _, e := range zr.File {
		if e.Name == "wp-config.php" && (e.Mode().Perm() != 0o640 || e.Modified.Unix() != 100) {
			t.Fatalf("mode and time: %v %v", e.Mode(), e.Modified)
		}
	}

	// Its archives uploaded elsewhere hold the same pieces: the dump is cut into the same tables.
	other := newFakeSite(t)
	otherID := h.addSite(other, "Beta", 1, "stable")
	if status, up := uploadBackup(t, h, otherID, archiveOf(t, h, first, "database.zip"), archiveOf(t, h, first, "files.zip")); status != 200 || up["db_sha256"] != first.DBSHA256 || up["files_sha256"] != first.FilesSHA256 {
		t.Fatalf("upload of the archives: %d %v", status, up)
	} else {
		h.must("DELETE", "/api/backups/"+itoa(int64(up["id"].(float64))), nil, nil)
	}

	// Nothing changed: nothing but the head and the tail is sent, nothing is stored anew.
	if status, message := run(); status != "ok" {
		t.Fatalf("second backup: %s %s", status, message)
	}
	list, _ = h.app.Store.Backups(id)
	second := list[0]
	if len(inc.sentFiles) != 0 || strings.Join(inc.sentSQL, ",") != "#head,#tail" || second.NewBytes != 0 {
		t.Fatalf("second backup sent %v %v, new %d", inc.sentFiles, inc.sentSQL, second.NewBytes)
	}
	if sql, got := content(second); sql != dump() || !same(got, files()) {
		t.Fatalf("content of the second backup: %q %v", sql, got)
	}

	// One file and one table change: only those travel.
	inc.files[3] = fakeFile{"wp-content/uploads/b.txt", "B2", 200, 0o644}
	inc.tables[2] = fakeTable{"wp_posts", "-- wp_posts\nDROP TABLE IF EXISTS `wp_posts`;\nCREATE TABLE `wp_posts` (a int);\n\nINSERT INTO `wp_posts` VALUES (2);\n\n", "p2"}
	if status, message := run(); status != "ok" {
		t.Fatalf("third backup: %s %s", status, message)
	}
	list, _ = h.app.Store.Backups(id)
	third := list[0]
	if strings.Join(inc.sentFiles, ",") != "wp-content/uploads/b.txt" || strings.Join(inc.sentSQL, ",") != "#head,wp_posts,#tail" || third.NewBytes == 0 {
		t.Fatalf("third backup sent %v %v", inc.sentFiles, inc.sentSQL)
	}
	if sql, got := content(third); sql != dump() || !same(got, files()) {
		t.Fatalf("content of the third backup: %q %v", sql, got)
	}
	// The first backup is still whole.
	if _, got := content(first); got["wp-content/uploads/b.txt"] != "B" {
		t.Fatalf("first backup after the third: %v", got)
	}

	// Removing the first two removes what only they held; the third stays whole.
	before := len(poolFiles(h, id, "objects"))
	h.must("DELETE", "/api/backups/"+itoa(first.ID), nil, nil)
	h.must("DELETE", "/api/backups/"+itoa(second.ID), nil, nil)
	after := len(poolFiles(h, id, "objects"))
	if after != before-2 {
		t.Fatalf("objects before %d, after %d", before, after)
	}
	if sql, got := content(third); sql != dump() || !same(got, files()) {
		t.Fatalf("content of the third backup after removing the others: %q %v", sql, got)
	}

	// A damaged object is found; the next backup brings it again and is whole.
	h.app.Store.MarkBackupChecked(third.ID, false, 0)
	var target string
	for _, path := range poolFiles(h, id, "objects") {
		data, _ := os.ReadFile(path)
		if len(data) > 10 {
			target = path
			break
		}
	}
	data, _ := os.ReadFile(target)
	data[len(data)-3] ^= 0xff
	os.WriteFile(target, data, 0o640)
	third, _ = h.app.Store.Backup(third.ID)
	damaged, err := h.app.CheckBackup(context.Background(), third, true)
	if err != nil || !damaged {
		t.Fatalf("check: %v %v", damaged, err)
	}
	if third, _ = h.app.Store.Backup(third.ID); !third.Damaged {
		t.Fatal("not marked damaged")
	}
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	if status, _ := h.call("POST", "/api/backups/"+itoa(third.ID)+"/restore", map[string]any{"site_id": id}, nil); status == http.StatusOK {
		t.Fatal("a damaged backup was restored")
	}
	_ = ticket
	if status, message := run(); status != "ok" {
		t.Fatalf("backup after the damage: %s %s", status, message)
	}
	list, _ = h.app.Store.Backups(id)
	fourth := list[0]
	if len(inc.sentFiles)+len(inc.sentSQL) < 3 {
		t.Fatalf("the damaged content was not brought again: %v %v", inc.sentFiles, inc.sentSQL)
	}
	if sql, got := content(fourth); sql != dump() || !same(got, files()) {
		t.Fatalf("content after the repair: %q %v", sql, got)
	}
	if damaged, _ := h.app.CheckBackup(context.Background(), fourth, true); damaged {
		t.Fatal("the new backup is damaged")
	}
}
