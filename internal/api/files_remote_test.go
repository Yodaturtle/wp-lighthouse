package api_test

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The files of a site of a coupled instance: the instance that works with them passes every
// piece through the instance that owns the site, as far as its access manages the site.
func TestSiteFilesThroughACoupledInstance(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.44.0"
	f.caps = append(f.caps, "files")
	big := bytes.Repeat([]byte("0123456789abcdef"), 400)
	f.files = map[string][]byte{"wp-config.php": []byte("<?php\n"), "big.bin": big}
	f.pack = pluginZip("tool", "1.0.0", strings.Repeat("payload ", 400))
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")
	f.mu.Lock()
	f.plugins["tool"], f.active["tool"] = "1.0.0", true
	f.mu.Unlock()
	owner.must("POST", "/api/sites/"+ownID+"/refresh", map[string]any{}, nil)

	couple := func(level int) (*harness, string, int64) {
		var created struct {
			ID    int64  `json:"id"`
			Token string `json:"token"`
		}
		owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Zugang " + itoa(int64(level)), "level": level, "sites": true}, &created)
		priv := newHarness(t)
		priv.setupAndLogin()
		priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": created.Token, "group_id": 1}, nil)
		var list []struct {
			ID string `json:"id"`
		}
		priv.must("GET", "/api/sites", nil, &list)
		if len(list) != 1 {
			t.Fatalf("copies of the remote sites: %+v", list)
		}
		return priv, "/api/sites/" + list[0].ID + "/files", created.ID
	}

	// An access that may only update the sites does not reach their files.
	low, lowBase, _ := couple(2)
	if status, _ := low.call("GET", lowBase, nil, nil); status != http.StatusConflict && status != http.StatusForbidden {
		t.Fatalf("an access below managing listed the files: %d", status)
	}

	priv, base, _ := couple(3)
	var list struct {
		Entries []struct {
			Name string `json:"name"`
		} `json:"entries"`
	}
	priv.must("GET", base, nil, &list)
	if len(list.Entries) != 2 {
		t.Fatalf("listing through the owner: %+v", list)
	}
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	priv.must("POST", base+"/ticket", map[string]any{"path": "big.bin"}, &ticket)
	res, err := priv.client.Get(priv.srv.URL + base + "/download?ticket=" + ticket.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !bytes.Equal(body, big) {
		t.Fatalf("download through the owner: %d, %d bytes", res.StatusCode, len(body))
	}
	fresh := bytes.Repeat([]byte("upload "), 200000)
	req, _ := http.NewRequest("PUT", priv.srv.URL+base+"/content?path=wp-content/new.bin", bytes.NewReader(fresh))
	if res, err = priv.client.Do(req); err != nil || res.StatusCode != http.StatusOK || !bytes.Equal(f.files["wp-content/new.bin"], fresh) {
		t.Fatalf("upload through the owner: %v, %d bytes at the site", err, len(f.files["wp-content/new.bin"]))
	}
	res.Body.Close()
	var text struct {
		SHA256 string `json:"sha256"`
	}
	priv.must("GET", base+"/text?path=wp-config.php", nil, &text)
	priv.must("PUT", base+"/text", map[string]any{"path": "wp-config.php", "text": "<?php // neu\n", "sha256": text.SHA256}, nil)
	if string(f.files["wp-config.php"]) != "<?php // neu\n" {
		t.Fatalf("saved through the owner: %q", f.files["wp-config.php"])
	}
	if status, _ := priv.call("PUT", base+"/text", map[string]any{"path": "wp-config.php", "text": "x", "sha256": text.SHA256}, nil); status != http.StatusConflict {
		t.Fatalf("the refusal of the site did not come through: %d", status)
	}
	priv.must("DELETE", base+"?path=wp-content/new.bin", nil, nil)
	if _, there := f.files["wp-content/new.bin"]; there {
		t.Fatal("not deleted through the owner")
	}
	if status, _ := priv.call("GET", base+"?path=../x", nil, nil); status != http.StatusBadRequest {
		t.Fatalf("a step upwards: %d", status)
	}

	// The owning instance notes who did what, named with the instance it came through.
	for _, action := range []string{"files.read", "files.write", "files.delete"} {
		entries := owner.auditActions(action)
		if len(entries) == 0 || !strings.Contains(entries[0].Actor, "admin") || !strings.Contains(entries[0].Actor, "Zugang 3") {
			t.Fatalf("%s in the log of the owner: %+v", action, entries)
		}
	}

	// The folder of a plugin arrives at the instance that asked for it.
	var job struct {
		ID int64 `json:"id"`
	}
	priv.must("POST", "/api/jobs", map[string]any{"action": "code.pack", "site_ids": []string{strings.Split(base, "/")[3]}, "file": "tool/tool.php"}, &job)
	done := priv.waitJob(job.ID)
	if len(done.Items) != 1 || done.Items[0].Status != "ok" {
		t.Fatalf("fetching through the owner: %+v", done.Items)
	}
	var files []struct {
		ItemID int64 `json:"item_id"`
		Size   int64 `json:"size"`
	}
	priv.must("GET", "/api/jobs/"+itoa(job.ID)+"/files", nil, &files)
	if len(files) != 1 || files[0].Size != int64(len(f.pack)) {
		t.Fatalf("the archive at the asking instance: %+v", files)
	}

	// A command outside the files does not pass this way.
	var created struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Direkt", "level": 3, "sites": true}, &created)
	if status, _ := owner.bearer("POST", "/api/remote/v1/sites/"+ownID+"/command", created.Token, `{"command":"plugin.delete","args":{"file":"tool/tool.php"}}`); status != http.StatusBadRequest {
		t.Fatalf("another command passed: %d", status)
	}
	if status, _ := owner.bearer("POST", "/api/remote/v1/sites/"+ownID+"/command", created.Token, `{"command":"files.read","args":{"path":"../etc/passwd"}}`); status != http.StatusBadRequest {
		t.Fatalf("a step upwards passed at the owner: %d", status)
	}
}
