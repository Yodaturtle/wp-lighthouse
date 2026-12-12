package api_test

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// The folder of a plugin is fetched from a site in pieces, checked and kept for download.
// A site that cheats about size or hash leaves nothing behind.
func TestPackFetchesAnArchive(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.pack = pluginZip("tool", "1.0.0", strings.Repeat("payload ", 400))
	f.connector = "0.43.0"
	id := h.addSite(f, "Alpha", 1, "stable")
	f.mu.Lock()
	f.plugins["tool"], f.active["tool"] = "1.0.0", true
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	run := func() (int64, string, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "code.pack", "site_ids": []string{id}, "file": "tool/tool.php"}, &job)
		done := h.waitJob(job.ID)
		if len(done.Items) != 1 {
			t.Fatalf("items: %+v", done.Items)
		}
		return job.ID, done.Items[0].Status, done.Items[0].Message
	}
	fetched := func() []string {
		entries, _ := os.ReadDir(filepath.Join(h.app.Cfg.DataDir, "fetched"))
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}

	jobID, status, message := run()
	if status != "ok" || !strings.Contains(message, "Dateien: 1") {
		t.Fatalf("fetch: %s %s", status, message)
	}
	var files []struct {
		ItemID int64  `json:"item_id"`
		Name   string `json:"name"`
		Size   int64  `json:"size"`
	}
	h.must("GET", "/api/jobs/"+itoa(jobID)+"/files", nil, &files)
	if len(files) != 1 || files[0].Name != "tool.zip" || files[0].Size != int64(len(f.pack)) || len(fetched()) != 1 || f.packEnded != 1 {
		t.Fatalf("files %+v, on disk %v, ended %d", files, fetched(), f.packEnded)
	}
	res, err := h.client.Get(h.srv.URL + "/api/job-items/" + itoa(files[0].ItemID) + "/file")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !bytes.Equal(body, f.pack) || res.Header.Get("Content-Type") != "application/zip" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment") || res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d, %d bytes, %v", res.StatusCode, len(body), res.Header)
	}

	for _, lie := range []string{"hash", "size", "long"} {
		f.mu.Lock()
		f.packLie = lie
		f.mu.Unlock()
		if _, status, message := run(); status != "failed" {
			t.Fatalf("a site that cheats (%s) was believed: %s", lie, message)
		}
		if got := fetched(); len(got) != 1 {
			t.Fatalf("after %s something was left behind: %v", lie, got)
		}
	}

	// An account that only reads the site neither starts the fetch nor gets the archive.
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	if status, _ := reader.call("GET", "/api/job-items/"+itoa(files[0].ItemID)+"/file", nil, nil); status != 404 {
		t.Fatalf("a reader got the archive: %d", status)
	}
	var none []any
	reader.must("GET", "/api/jobs/"+itoa(jobID)+"/files", nil, &none)
	if len(none) != 0 {
		t.Fatalf("a reader sees the archive: %v", none)
	}
}
