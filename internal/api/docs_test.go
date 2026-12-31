package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func (h *harness) uploadDocs(pluginID int64, files map[string][]byte) (int, []map[string]any) {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, data := range files {
		w, _ := mw.CreateFormFile("files", name)
		w.Write(data)
	}
	mw.Close()
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/repo/plugins/"+strconv.FormatInt(pluginID, 10)+"/docs", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Results []map[string]any `json:"results"`
	}
	raw, _ := io.ReadAll(resp.Body)
	json.Unmarshal(raw, &out)
	return resp.StatusCode, out.Results
}

func TestPluginDocuments(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	r := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	pid := r[0].PluginID

	status, res := h.uploadDocs(pid, map[string][]byte{"Handbuch Tool.pdf": []byte("%PDF-1.4 test"), "evil.html": []byte("<script>"), "bild.svg": []byte("<svg/>"), "../../etc/notizen.md": []byte("# Notizen")})
	if status != 200 || len(res) != 4 {
		t.Fatalf("upload: %d %v", status, res)
	}
	ok := map[string]bool{}
	for _, x := range res {
		ok[x["file"].(string)] = x["ok"].(bool)
	}
	if !ok["Handbuch Tool.pdf"] || ok["evil.html"] || ok["bild.svg"] || !ok["notizen.md"] {
		t.Fatalf("wrong acceptance: %v", ok)
	}
	var detail struct {
		Docs []struct {
			ID       int64  `json:"id"`
			Filename string `json:"filename"`
			Size     int64  `json:"size"`
		} `json:"docs"`
		Versions []struct {
			Name string `json:"name"`
		} `json:"versions"`
	}
	h.must("GET", "/api/repo/plugins/"+itoa(pid), nil, &detail)
	if len(detail.Docs) != 2 || detail.Versions[0].Name == "" {
		t.Fatalf("documents or version name missing: %+v", detail)
	}
	var pdf, md int64
	for _, d := range detail.Docs {
		switch d.Filename {
		case "Handbuch Tool.pdf":
			pdf = d.ID
		case "notizen.md":
			md = d.ID
		}
	}
	if pdf == 0 || md == 0 {
		t.Fatalf("file names not cleaned: %+v", detail.Docs)
	}
	resp, err := h.client.Get(h.srv.URL + "/api/repo/docs/" + itoa(pdf) + "/download")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "%PDF-1.4 test" || resp.Header.Get("Content-Type") != "application/pdf" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	h.must("DELETE", "/api/repo/docs/"+itoa(md), nil, nil)
	h.must("GET", "/api/repo/plugins/"+itoa(pid), nil, &detail)
	if len(detail.Docs) != 1 {
		t.Fatalf("document not removed: %+v", detail.Docs)
	}
	dir := filepath.Join(h.app.Cfg.DataDir, "docs", itoa(pid))
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("files left: %d", len(entries))
	}
	h.must("POST", "/api/stepup", map[string]any{"password": "a-long-test-password"}, nil)
	h.must("DELETE", "/api/repo/plugins/"+itoa(pid), nil, nil)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("documents survive the removal of the plugin")
	}
}

// A new edition of a document takes the place of the one before, at its own plugin only.
func TestDocumentReplacesItsPredecessor(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	one := h.upload(map[string][]byte{"one.zip": pluginZip("one", "1.0.0", "")}, false)[0].PluginID
	two := h.upload(map[string][]byte{"two.zip": pluginZip("two", "1.0.0", "")}, false)[0].PluginID
	h.uploadDocs(one, map[string][]byte{"Handbuch-1.0.md": []byte("alt")})
	var match struct {
		Files []struct {
			PluginID int64 `json:"plugin_id"`
			Replaces int64 `json:"replaces"`
			Accepted bool  `json:"accepted"`
		} `json:"files"`
	}
	h.must("POST", "/api/repo/docs/match", map[string]any{"names": []string{"Handbuch-1.1.md", "Fremd.md", "x.exe"}}, &match)
	if len(match.Files) != 3 || match.Files[0].PluginID != one || match.Files[0].Replaces == 0 || match.Files[1].PluginID != 0 || match.Files[2].Accepted {
		t.Fatalf("proposal: %+v", match)
	}
	send := func(plugin int64, name string) (int, []map[string]any) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		w, _ := mw.CreateFormFile("files", name)
		w.Write([]byte("neu"))
		mw.Close()
		req, _ := http.NewRequest("POST", h.srv.URL+"/api/repo/plugins/"+itoa(plugin)+"/docs?replace="+itoa(match.Files[0].Replaces), &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			Results []map[string]any `json:"results"`
		}
		json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Results
	}
	if status, _ := send(two, "Handbuch-1.1.md"); status != http.StatusNotFound {
		t.Fatalf("replaced a document of another plugin: %d", status)
	}
	if _, res := send(one, "Handbuch-1.1.html"); res[0]["ok"] != false {
		t.Fatal("refused type accepted")
	}
	if docs, _ := h.app.Store.PluginDocs(one); len(docs) != 1 || docs[0].Filename != "Handbuch-1.0.md" {
		t.Fatalf("a refused edition removed the old one: %+v", docs)
	}
	if status, res := send(one, "Handbuch-1.1.md"); status != 200 || res[0]["ok"] != true {
		t.Fatalf("replace: %d %v", status, res)
	}
	docs, _ := h.app.Store.PluginDocs(one)
	files, _ := os.ReadDir(filepath.Join(h.app.Cfg.DataDir, "docs", itoa(one)))
	if len(docs) != 1 || docs[0].Filename != "Handbuch-1.1.md" || len(files) != 1 {
		t.Fatalf("after the replacement: %+v, %d files", docs, len(files))
	}
}
