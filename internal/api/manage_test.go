package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
)

func (h *harness) manage(siteID, command string, args map[string]any, out any) (int, string) {
	h.t.Helper()
	return h.call("POST", "/api/sites/"+siteID+"/manage", map[string]any{"command": command, "args": args}, out)
}

func (h *harness) uploadMedia(siteID string, files map[string][]byte) (int, string) {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, data := range files {
		part, _ := mw.CreateFormFile("files", name)
		part.Write(data)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/sites/"+siteID+"/media", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestStandardManagement(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	// An older connector and a site without the capability are refused before anything is sent.
	old := newFakeSite(t)
	old.connector = "0.6.0"
	old.caps = []string{"inventory", "content", "users"}
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(oldID, "content.list", map[string]any{"type": "page"}, nil); status != 409 || code != "CONNECTOR_TOO_OLD" {
		t.Fatalf("old connector: %d %s", status, code)
	}

	f := newFakeSite(t)
	f.connector = "0.23.0"
	f.caps = []string{"inventory", "login", "content"}
	id := h.addSite(f, "Neu", 1, "stable")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, code := h.manage(id, "users.list", nil, nil); status != 409 || code != "NOT_ALLOWED" {
		t.Fatalf("missing capability: %d %s", status, code)
	}
	if len(f.managed) != 0 {
		t.Fatalf("refused commands reached the site: %v", f.managed)
	}
	if status, code := h.manage(id, "plugin.delete", map[string]any{"file": "x/x.php"}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("foreign command accepted: %d %s", status, code)
	}

	var list struct {
		Total int `json:"total"`
		Items []struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if status, _ := h.manage(id, "content.list", map[string]any{"type": "page"}, &list); status != 200 || list.Total != 1 || list.Items[0].Title != "Start" {
		t.Fatalf("content list: %d %+v", status, list)
	}
	if status, _ := h.manage(id, "content.save", map[string]any{"type": "page", "title": "Über uns", "content": "<p>geheim-inhalt</p>", "status": "draft"}, nil); status != 200 {
		t.Fatalf("content save: %d", status)
	}
	last := f.managed[len(f.managed)-1]
	if last.Cmd != "content.save" || last.Args["title"] != "Über uns" || last.Actor != "admin" {
		t.Fatalf("command not passed on: %+v", last)
	}
	if status, code := h.manage(id, "content.save", map[string]any{"id": 7, "content": strings.Repeat("x", 950<<10)}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("oversized content: %d %s", status, code)
	}

	// The log names the action, never the content. Reading is not logged.
	_, audit := h.get("/api/audit")
	if !strings.Contains(audit, "site.content") || !strings.Contains(audit, "Seite „Über uns“ angelegt") || strings.Contains(audit, "geheim-inhalt") {
		t.Fatalf("audit log wrong: %s", audit)
	}

	// Users: capability granted on the site, failures are logged as such.
	f.caps = append(f.caps, "users")
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.manage(id, "users.create", map[string]any{"login": "max", "email": "max@example.org", "role": "editor", "notify": true}, nil); status != 200 {
		t.Fatalf("user create: %d", status)
	}
	if status, code := h.manage(id, "users.create", map[string]any{"login": "taken", "email": "t@example.org", "role": "editor"}, nil); status == 200 || code != "REJECTED" {
		t.Fatalf("rejected user create: %d %s", status, code)
	}
	_, audit = h.get("/api/audit")
	if !strings.Contains(audit, "Benutzer max angelegt (Rolle editor, mit E-Mail)") || !strings.Contains(audit, "site.users_failed") {
		t.Fatalf("user audit wrong: %s", audit)
	}

	// Rights: reading content needs the read level, changing it and everything about users the manage level.
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{1: auth.LevelRead}})
	if status, _ := reader.manage(id, "content.list", map[string]any{"type": "page"}, nil); status != 200 {
		t.Fatalf("reader cannot list content: %d", status)
	}
	for _, cmd := range []string{"content.save", "content.trash", "media.update", "users.list", "users.create"} {
		if status, _ := reader.manage(id, cmd, map[string]any{"id": 7}, nil); status != 403 {
			t.Fatalf("reader may run %s: %d", cmd, status)
		}
	}
	if status, _ := reader.uploadMedia(id, map[string][]byte{"a.png": []byte("x")}); status != 403 {
		t.Fatalf("reader may upload: %d", status)
	}
	stranger := h.asOIDCUser("fremd", auth.Grants{Groups: map[int64]int{99: auth.LevelManage}})
	if status, _ := stranger.manage(id, "content.list", map[string]any{"type": "page"}, nil); status != 404 {
		t.Fatalf("site visible to a stranger: %d", status)
	}

	// Media: the file waits at Lighthouse, the site fetches and checks it, nothing stays behind.
	payload := bytes.Repeat([]byte("bild"), 5000)
	status, body := h.uploadMedia(id, map[string][]byte{"logo.png": payload})
	if status != 200 || !strings.Contains(body, `"ok":true`) || !bytes.Equal(f.mediaBytes, payload) {
		t.Fatalf("media upload: %d %s", status, body)
	}
	last = f.managed[len(f.managed)-1]
	url, _ := last.Args["download_url"].(string)
	if last.Cmd != "media.upload" || last.Args["name"] != "logo.png" || !strings.Contains(url, "/connector/v1/transfer/") {
		t.Fatalf("upload command wrong: %+v", last)
	}
	if resp, err := http.Get(url); err != nil || resp.StatusCode != 404 {
		t.Fatalf("transfer still available after the upload: %v", resp.StatusCode)
	}
	left, _ := os.ReadDir(filepath.Join(h.app.Cfg.DataDir, "tmp"))
	if len(left) != 0 {
		t.Fatalf("%d temporary files left", len(left))
	}
	if status, _ := h.uploadMedia(id, map[string][]byte{}); status != 400 {
		t.Fatalf("empty upload accepted: %d", status)
	}

	// The backend can be opened on a named screen; anything else falls back to the dashboard.
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{"to": "post.php?post=7&action=edit"}, nil)
	if got := f.managed[len(f.managed)-1]; got.Cmd != "login.token" || got.Args["to"] != "post.php?post=7&action=edit" {
		t.Fatalf("login target not passed: %+v", got)
	}
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{"to": "options.php?evil=1"}, nil)
	if got := f.managed[len(f.managed)-1]; got.Args["to"] != nil {
		t.Fatalf("unlisted login target passed: %+v", got.Args)
	}
}

func TestManageSummaryNeverContainsContent(t *testing.T) {
	raw := `{"id":12,"title":"Titel","content":"GEHEIM","email":"a@example.org","role":"author","content_mode":"x"}`
	var args map[string]any
	json.Unmarshal([]byte(raw), &args)
	for cmd := range map[string]bool{"content.save": true, "users.update": true, "media.update": true, "users.delete": true} {
		if s := appSummary(cmd, args); strings.Contains(s, "GEHEIM") || strings.Contains(s, "a@example.org") || s == "" {
			t.Fatalf("%s: %q", cmd, s)
		}
	}
}

func appSummary(cmd string, args map[string]any) string { return app.ManageSummary(cmd, args) }

// Sites of a coupled instance are managed through the instance that owns them.
func TestStandardManagementThroughCoupling(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.connector = "0.7.0"
	f.caps = []string{"inventory", "content", "users"}
	ownID := owner.addSite(f, "Partnerseite", 1, "stable")
	owner.must("POST", "/api/sites/"+ownID+"/refresh", map[string]any{}, nil)
	var access struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 3}, &access)

	priv := newHarness(t)
	priv.setupAndLogin()
	priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": access.Token, "group_id": 1}, nil)
	var list []listedSite
	priv.must("GET", "/api/sites", nil, &list)
	if len(list) != 1 {
		t.Fatalf("copy missing: %+v", list)
	}
	copyID := list[0].ID

	if status, code := priv.manage(copyID, "content.save", map[string]any{"type": "post", "title": "Neuigkeit"}, nil); status != 200 {
		t.Fatalf("forwarded save: %d %s", status, code)
	}
	last := f.managed[len(f.managed)-1]
	if last.Cmd != "content.save" || last.Args["title"] != "Neuigkeit" || last.Actor != "admin über Privat" {
		t.Fatalf("forwarded command wrong: %+v", last)
	}
	payload := []byte("ein kleines bild")
	if status, body := priv.uploadMedia(copyID, map[string][]byte{"bild.png": payload}); status != 200 || !strings.Contains(body, `"ok":true`) || !bytes.Equal(f.mediaBytes, payload) {
		t.Fatalf("forwarded upload: %d %s", status, body)
	}
	// Both instances log the action.
	for name, h := range map[string]*harness{"owner": owner, "including": priv} {
		if _, audit := h.get("/api/audit"); !strings.Contains(audit, "Beitrag „Neuigkeit“ angelegt") || !strings.Contains(audit, "bild.png") {
			t.Fatalf("audit of the %s instance: %s", name, audit)
		}
	}
	// A capability withdrawn on the site is known after the next synchronisation at the latest; the owner refuses anyway.
	f.caps = []string{"inventory", "content"}
	owner.must("POST", "/api/sites/"+ownID+"/refresh", map[string]any{}, nil)
	if status, code := priv.manage(copyID, "users.list", nil, nil); status != 409 || code != "NOT_ALLOWED" {
		t.Fatalf("withdrawn capability: %d %s", status, code)
	}
}
