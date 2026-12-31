package api_test

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// The browser hears how far its download is, and what went wrong before it saves anything.
func TestDownloadIsPreparedFirst(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.45.0"
	f.caps = append(f.caps, "backup")
	f.backupParts = [][]byte{zipOf("part.sql", strings.Repeat("INSERT INTO a VALUES (1);\n", 300)), zipOf("wp-config.php", "<?php\n", "index.php", "<?php // start\n")}
	f.backupKinds = []string{"db", "files"}
	id := h.addSite(f, "Alpha", 1, "stable")
	job := h.startJob(map[string]any{"action": "backup.create", "site_ids": []string{id}})
	if done := h.waitJob(job); done.OK != 1 {
		t.Fatalf("backup: %+v", done.Items)
	}
	list, _ := h.app.Store.Backups(id)
	b := list[0]

	type state struct {
		Ticket string `json:"ticket"`
		Ready  bool   `json:"ready"`
	}
	begin := func(archive string) state {
		var st state
		h.must("POST", "/api/backups/"+itoa(b.ID)+"/ticket", map[string]any{"archive": archive}, &st)
		if st.Ready {
			t.Fatal("an archive that has to be put together counts as ready")
		}
		return st
	}
	st := begin("database")
	stranger := h.asOIDCUser("stranger", auth.Grants{All: auth.LevelManage})
	if status, _ := stranger.call("GET", "/api/backups/tickets/"+st.Ticket, nil, nil); status != http.StatusNotFound {
		t.Fatalf("state of a foreign ticket: %d", status)
	}
	until(t, "the archive is ready", func() bool {
		h.must("GET", "/api/backups/tickets/"+st.Ticket, nil, &st)
		return st.Ready
	})
	res, err := h.client.Get(h.srv.URL + "/api/backups/download?ticket=" + st.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || len(body) == 0 || !strings.HasPrefix(string(body), "PK") {
		t.Fatalf("download: %d, %d bytes", res.StatusCode, len(body))
	}
	if status, _ := h.call("GET", "/api/backups/tickets/"+st.Ticket, nil, nil); status != http.StatusNotFound {
		t.Fatalf("a used ticket still answers: %d", status)
	}

	// Contents that are gone are told before the browser saves an empty file.
	for _, path := range poolFiles(h, b.Pool, "objects") {
		os.Remove(path)
	}
	st = begin("files")
	until(t, "the problem is told", func() bool {
		status, code := h.call("GET", "/api/backups/tickets/"+st.Ticket, nil, nil)
		return status == http.StatusConflict && code == "DAMAGED"
	})
}
