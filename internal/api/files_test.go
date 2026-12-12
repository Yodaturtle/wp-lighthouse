package api_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/auth"
)

// The files of a site: listing, reading in pieces, the editor, uploads and deleting, and who
// may do so. What the site says about its folder is taken with care.
func TestSiteFiles(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.44.0"
	big := bytes.Repeat([]byte("0123456789abcdef"), 400) // several pieces
	f.files = map[string][]byte{"wp-config.php": []byte("<?php\n// settings\n"), "big.bin": big, "image.png": {0x89, 'P', 'N', 'G', 0, 1, 2}}
	f.listExtra = []map[string]any{
		{"name": "wp-content", "type": "dir", "dir": true, "perms": "0755"},
		{"name": "..", "type": "dir", "dir": true},
		{"name": "a/b", "type": "file"},
		{"name": "bad\x01name", "type": "file"},
		{"name": "odd", "type": "socket"},
	}
	id := h.addSite(f, "Alpha", 1, "stable")
	base := "/api/sites/" + id + "/files"

	// Without the right of the site nothing opens.
	if status, _ := h.call("GET", base, nil, nil); status != http.StatusConflict {
		t.Fatalf("listing without the right: %d", status)
	}
	f.mu.Lock()
	f.caps = append(f.caps, "files")
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	var list struct {
		Entries []struct {
			Name string `json:"name"`
			Type string `json:"type"`
			Size int64  `json:"size"`
		} `json:"entries"`
	}
	h.must("GET", base+"?path=", nil, &list)
	names := []string{}
	for _, e := range list.Entries {
		names = append(names, e.Name)
	}
	if got := strings.Join(names, ","); got != "wp-content,big.bin,image.png,wp-config.php" {
		t.Fatalf("listing: %s", got)
	}
	for _, bad := range []string{"../etc", "a/../b", "a//b", "a\\b", "x/.lhc-part-1"} {
		if status, _ := h.call("GET", base+"?path="+strings.ReplaceAll(bad, "\\", "%5C"), nil, nil); status != http.StatusBadRequest {
			t.Fatalf("path %q was accepted: %d", bad, status)
		}
	}

	// A download needs a ticket, which works once and only for the account that asked.
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	h.must("POST", base+"/ticket", map[string]any{"path": "big.bin"}, &ticket)
	fetch := func(hh *harness, token string) (int, []byte, http.Header) {
		res, err := hh.client.Get(hh.srv.URL + base + "/download?ticket=" + token)
		if err != nil {
			return 0, nil, nil
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body, res.Header
	}
	status, body, head := fetch(h, ticket.Ticket)
	if status != http.StatusOK || !bytes.Equal(body, big) || head.Get("Content-Type") != "application/octet-stream" || !strings.Contains(head.Get("Content-Disposition"), "big.bin") || !strings.HasPrefix(head.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %d, %d bytes, %v", status, len(body), head)
	}
	if status, _, _ := fetch(h, ticket.Ticket); status != http.StatusNotFound {
		t.Fatalf("the ticket worked twice: %d", status)
	}
	// A file that changes while it is read does not arrive as if it were complete.
	f.mu.Lock()
	f.fileDrift = 1
	f.mu.Unlock()
	h.must("POST", base+"/ticket", map[string]any{"path": "big.bin"}, &ticket)
	if status, body, _ := fetch(h, ticket.Ticket); status == http.StatusOK && len(body) == len(big) {
		t.Fatal("a file that changed while it was read arrived complete")
	}
	f.mu.Lock()
	f.fileDrift, f.fileMTime = 0, 0
	f.mu.Unlock()

	// The editor opens text only and saves only over the file it opened.
	var text struct {
		Text   string `json:"text"`
		SHA256 string `json:"sha256"`
	}
	h.must("GET", base+"/text?path=wp-config.php", nil, &text)
	if text.Text != "<?php\n// settings\n" || len(text.SHA256) != 64 {
		t.Fatalf("text: %+v", text)
	}
	if status, _ := h.call("GET", base+"/text?path=image.png", nil, nil); status != http.StatusUnprocessableEntity {
		t.Fatalf("a picture opened as text: %d", status)
	}
	opened := text.SHA256
	h.must("PUT", base+"/text", map[string]any{"path": "wp-config.php", "text": "<?php\n// changed\n", "sha256": opened}, &text)
	if string(f.files["wp-config.php"]) != "<?php\n// changed\n" || text.SHA256 == opened {
		t.Fatalf("after saving: %q", f.files["wp-config.php"])
	}
	if status, _ := h.call("PUT", base+"/text", map[string]any{"path": "wp-config.php", "text": "lost", "sha256": opened}, nil); status != http.StatusConflict {
		t.Fatalf("saving over a file that changed meanwhile: %d", status)
	}

	// An upload goes to the site in pieces; an existing file is replaced only when asked to.
	upload := func(query string, data []byte) int {
		req, _ := http.NewRequest("PUT", h.srv.URL+base+"/content?"+query, bytes.NewReader(data))
		res, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	fresh := bytes.Repeat([]byte("upload "), 200000) // more than two pieces
	if status := upload("path=wp-content/new.bin", fresh); status != http.StatusOK || !bytes.Equal(f.files["wp-content/new.bin"], fresh) {
		t.Fatalf("upload: %d, %d bytes at the site", status, len(f.files["wp-content/new.bin"]))
	}
	if status := upload("path=wp-content/new.bin", []byte("x")); status != http.StatusConflict {
		t.Fatalf("an upload replaced a file unasked: %d", status)
	}
	if status := upload("path=wp-content/new.bin&overwrite=1", []byte("x")); status != http.StatusOK || string(f.files["wp-content/new.bin"]) != "x" {
		t.Fatalf("replacing on request: %d", status)
	}

	h.must("POST", base+"/folder", map[string]any{"path": "wp-content/neu"}, nil)
	h.must("DELETE", base+"?path=wp-content/new.bin", nil, nil)
	if _, there := f.files["wp-content/new.bin"]; there {
		t.Fatal("the file was not deleted")
	}
	if status, _ := h.call("DELETE", base+"?path=", nil, nil); status != http.StatusBadRequest {
		t.Fatalf("deleting the folder of WordPress itself: %d", status)
	}
	for _, action := range []string{"files.read", "files.write", "files.delete", "files.mkdir"} {
		if len(h.auditActions(action)) == 0 {
			t.Fatalf("%s is not in the log", action)
		}
	}

	// An account that may only update the site does not get at its files.
	updater := h.asOIDCUser("updater", auth.Grants{Groups: map[int64]int{1: auth.LevelUpdate}})
	if status, _ := updater.call("GET", base, nil, nil); status != http.StatusForbidden && status != http.StatusNotFound {
		t.Fatalf("an account without the right to manage listed the files: %d", status)
	}
	if status, _ := updater.call("POST", base+"/ticket", map[string]any{"path": "wp-config.php"}, nil); status != http.StatusForbidden && status != http.StatusNotFound {
		t.Fatalf("an account without the right to manage got a ticket: %d", status)
	}
}
