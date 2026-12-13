package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/gateway"
	"lighthouse/internal/storage"
	"lighthouse/internal/store"
)

// davServer is a WebDAV storage in memory; down makes it refuse every request.
type davServer struct {
	srv  *httptest.Server
	fs   webdav.FileSystem
	down atomic.Bool
}

func newDAV(t *testing.T) *davServer {
	d := &davServer{fs: webdav.NewMemFS()}
	h := &webdav.Handler{FileSystem: d.fs, LockSystem: webdav.NewMemLS()}
	d.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if d.down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "lh" || p != "dav-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(d.srv.Close)
	return d
}

// files lists what lies on the storage below a folder.
func (d *davServer) files(t *testing.T, dir string) []string {
	var out []string
	var walk func(string)
	walk = func(p string) {
		f, err := d.fs.OpenFile(context.Background(), p, os.O_RDONLY, 0)
		if err != nil {
			return
		}
		infos, _ := f.Readdir(-1)
		f.Close()
		for _, info := range infos {
			child := strings.TrimSuffix(p, "/") + "/" + info.Name()
			if info.IsDir() {
				walk(child)
			} else {
				out = append(out, child)
			}
		}
	}
	walk(dir)
	return out
}

func TestBackupsOnAStorage(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	dav := newDAV(t)
	f := newFakeSite(t)
	f.connector = "1.2.0"
	f.caps = append(f.caps, "backup")
	inc := &fakeIncremental{
		tables: []fakeTable{{"#head", "-- head\n\nSET NAMES utf8mb4;\n\n", ""},
			{"wp_options", "-- wp_options\nDROP TABLE IF EXISTS `wp_options`;\nCREATE TABLE `wp_options` (a int);\n\nINSERT INTO `wp_options` VALUES (1);\n\n", "c1"},
			{"#tail", "SET FOREIGN_KEY_CHECKS=1;\n", ""}},
		files: []fakeFile{{"wp-config.php", "<?php // config\n", 100, 0o640}, {"index.php", "<?php // index\n", 100, 0o644}, {"wp-content/uploads/a.txt", "A", 100, 0o644}},
	}
	f.inc = inc
	id := h.addSite(f, "Alpha", 1, "stable")

	// A central storage; the group sends its backups there.
	var created struct {
		Storage app.StorageView `json:"storage"`
	}
	h.must("POST", "/api/storages", map[string]any{"name": "Nextcloud", "kind": "webdav", "group_id": 0,
		"config": map[string]any{"url": dav.srv.URL, "vendor": "other", "user": "lh", "folder": "backups"}, "secrets": map[string]any{"password": "dav-secret"}}, &created)
	st := created.Storage
	if st.ID == "" || !st.HasPassword || st.Config.URL != dav.srv.URL {
		t.Fatalf("storage: %+v", st)
	}
	var checked struct {
		Storage app.StorageView `json:"storage"`
	}
	h.must("POST", "/api/storages/"+st.ID+"/check", nil, &checked)
	if checked.Storage.CheckError != "" || checked.Storage.CheckedAt == 0 {
		t.Fatalf("check: %+v", checked.Storage)
	}
	// The password never comes back.
	_, body := h.get("/api/storages")
	if strings.Contains(body, "dav-secret") {
		t.Fatal("password in the list")
	}
	h.must("PATCH", "/api/groups/1", map[string]any{"backup_storage": st.ID}, nil)

	run := func() (string, string) {
		var job struct {
			ID int64 `json:"id"`
		}
		h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{id}}, &job)
		done := h.waitJob(job.ID)
		return done.Items[0].Status, done.Items[0].Message
	}
	if status, message := run(); status != "ok" || strings.Contains(message, "steht aus") {
		t.Fatalf("backup: %s %s", status, message)
	}
	list, _ := h.app.Store.Backups(id)
	first := list[0]
	pool := id + "-" + st.ID
	if first.Pool != pool || first.Place != "remote" {
		t.Fatalf("backup on the storage: %+v", first)
	}
	// Here only the manifest stays; the objects lie on the storage.
	if n := len(poolFiles(h, pool, "objects")); n != 0 {
		t.Fatalf("objects left here: %d", n)
	}
	if n := len(poolFiles(h, pool, "points")); n != 1 {
		t.Fatalf("manifests here: %d", n)
	}
	folder := "/backups/wp-lighthouse/" + h.app.InstanceID() + "/backups/" + id
	remote := dav.files(t, folder)
	objects := 0
	for _, name := range remote {
		if strings.Contains(name, "/objects/") {
			objects++
			// One folder level below the area: objects/plain/ab/<hash>.
			if rest := name[strings.Index(name, "/objects/")+len("/objects/"):]; strings.Count(rest, "/") != 2 {
				t.Fatalf("object path %s", name)
			}
		}
	}
	if objects != 6 || !strings.Contains(strings.Join(remote, ","), "/points/") {
		t.Fatalf("on the storage: %v", remote)
	}
	if sql := string(archiveOf(t, h, first, "database.zip")); !strings.Contains(sql, "database.sql") {
		t.Fatal("database archive from the storage")
	}

	// The next backup is incremental across the storage.
	if status, _ := run(); status != "ok" {
		t.Fatal("second backup")
	}
	list, _ = h.app.Store.Backups(id)
	second := list[0]
	if second.NewBytes != 0 || len(inc.sentFiles) != 0 || second.Place != "remote" {
		t.Fatalf("second backup: %+v sent %v", second, inc.sentFiles)
	}

	// The regular check looks at the storage; a missing object makes the backup damaged.
	if damaged, err := h.app.CheckBackup(context.Background(), second, false); damaged || err != nil {
		t.Fatalf("quick check: %v %v", damaged, err)
	}
	for _, name := range dav.files(t, folder+"/objects") {
		dav.fs.RemoveAll(context.Background(), name)
		break
	}
	if damaged, err := h.app.CheckBackup(context.Background(), second, false); !damaged || err != nil {
		t.Fatalf("quick check after loss: %v %v", damaged, err)
	}
	// A storage that does not answer says nothing about a backup.
	dav.down.Store(true)
	h.app.CheckStorage(context.Background(), st.ID)
	if damaged, err := h.app.CheckBackup(context.Background(), first, false); damaged || err == nil {
		t.Fatalf("check without the storage: %v %v", damaged, err)
	}

	// While the storage is away the backup waits here and is handed over later.
	status, message := run()
	if status != "ok" || !strings.Contains(message, "steht aus") {
		t.Fatalf("backup without the storage: %s %s", status, message)
	}
	list, _ = h.app.Store.Backups(id)
	waiting := list[0]
	if waiting.Place != "pending" || waiting.PlaceError == "" || len(poolFiles(h, pool, "objects")) == 0 {
		t.Fatalf("waiting backup: %+v", waiting)
	}
	dav.down.Store(false)
	h.must("POST", "/api/storages/"+st.ID+"/check", nil, nil)
	deadline := time.Now().Add(20 * time.Second)
	for {
		b, _ := h.app.Store.Backup(waiting.ID)
		if b.Place == "remote" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not handed over: %+v", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if n := len(poolFiles(h, pool, "objects")); n != 0 {
		t.Fatalf("objects left after the transfer: %d", n)
	}

	// A storage in use stays.
	if status, _ := h.call("DELETE", "/api/storages/"+st.ID, nil, nil); status != http.StatusConflict {
		t.Fatalf("delete in use: %d", status)
	}
	// Without backups the pool goes from the storage as well.
	for _, b := range []store.Backup{first, second, waiting} {
		h.must("DELETE", "/api/backups/"+itoa(b.ID), nil, nil)
	}
	list, _ = h.app.Store.Backups(id)
	for _, b := range list {
		h.must("DELETE", "/api/backups/"+itoa(b.ID), nil, nil)
	}
	if left := dav.files(t, folder); len(left) != 0 {
		t.Fatalf("left on the storage: %v", left)
	}
	if _, ok := h.app.Store.PoolPlaceOf(pool); ok {
		t.Fatal("pool still known")
	}
	h.must("PATCH", "/api/groups/1", map[string]any{"backup_storage": ""}, nil)
	h.must("DELETE", "/api/storages/"+st.ID, nil, nil)
}

func TestStorageRights(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var g struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/groups", map[string]string{"name": "Kunden"}, &g)
	manager := h.asOIDCUser("leitung", auth.Grants{Groups: map[int64]int{g.ID: auth.LevelManage}})
	reader := h.asOIDCUser("leser", auth.Grants{Groups: map[int64]int{g.ID: auth.LevelRead}})
	central := map[string]any{"name": "NAS", "kind": "sftp", "group_id": 0, "config": map[string]any{"host": "127.0.0.1", "port": 1, "user": "u"}, "secrets": map[string]any{"password": "p"}}
	if status, _ := manager.call("POST", "/api/storages", central, nil); status != http.StatusForbidden {
		t.Fatalf("central storage by a group manager: %d", status)
	}
	// A group storage reaches public addresses only.
	own := map[string]any{"name": "Eigene", "kind": "webdav", "group_id": g.ID, "config": map[string]any{"url": "https://127.0.0.1/dav", "vendor": "other", "user": "u"}, "secrets": map[string]any{"password": "p"}}
	if status, code := manager.call("POST", "/api/storages", own, nil); status != http.StatusBadRequest || code != "INVALID" {
		t.Fatalf("private address: %d %s", status, code)
	}
	_, err := h.app.CreateStorage(context.Background(), app.StorageInput{Name: "x", Kind: "webdav", GroupID: g.ID,
		Config: storage.Config{URL: "http://10.0.0.5/dav", Vendor: "other"}}, "admin", "")
	if err == nil || !strings.Contains(err.Error(), "zentralen") {
		t.Fatalf("private address message: %v", err)
	}
	// An account at a provider is not checked against addresses.
	var made struct {
		Storage app.StorageView `json:"storage"`
	}
	box := map[string]any{"name": "Box", "kind": "dropbox", "group_id": g.ID, "config": map[string]any{"client_id": "cid"}, "secrets": map[string]any{"client_secret": "cs"}}
	if status, code := manager.call("POST", "/api/storages", box, &made); status != 200 {
		t.Fatalf("group storage: %d %s", status, code)
	}
	if status, _ := reader.call("GET", "/api/storages", nil, nil); status != http.StatusForbidden {
		t.Fatalf("list for a reader: %d", status)
	}
	if status, _ := reader.call("PUT", "/api/storages/"+made.Storage.ID, box, nil); status != http.StatusForbidden && status != http.StatusNotFound {
		t.Fatalf("change by a reader: %d", status)
	}
	// The manager sees the central storages by name only.
	h.must("POST", "/api/storages", map[string]any{"name": "Zentral-S3", "kind": "s3", "group_id": 0, "config": map[string]any{"provider": "AWS", "bucket": "b", "access_key": "AKIA"}, "secrets": map[string]any{"secret_key": "very-secret"}}, nil)
	_, body := manager.get("/api/storages")
	if !strings.Contains(body, "Zentral-S3") || strings.Contains(body, "AKIA") || !strings.Contains(body, `"read_only":true`) {
		t.Fatalf("manager's list: %s", body)
	}
	// A group with storages stays.
	if status, _ := h.call("DELETE", fmt.Sprintf("/api/groups/%d", g.ID), nil, nil); status != http.StatusConflict {
		t.Fatalf("delete group with storages: %d", status)
	}

	// The sign-in at the provider: the token is kept, only for the account that began it.
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code") != "good" || r.Form.Get("code_verifier") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt", "token_type": "bearer", "expires_in": 3600})
	}))
	defer tokens.Close()
	oldToken := storage.DropboxTokenURL
	storage.DropboxTokenURL = tokens.URL
	defer func() { storage.DropboxTokenURL = oldToken }()
	var started struct {
		URL string `json:"url"`
	}
	manager.must("POST", "/api/storages/"+made.Storage.ID+"/connect", map[string]any{"back": "backups/storages"}, &started)
	u, _ := url.Parse(started.URL)
	state := u.Query().Get("state")
	if state == "" || u.Query().Get("code_challenge") == "" || !strings.Contains(started.URL, "token_access_type=offline") {
		t.Fatalf("sign-in address: %s", started.URL)
	}
	// Somebody else's session cannot complete it.
	reader.get("/auth/storage/callback?state=" + state + "&code=good")
	if v := viewOf(t, h, made.Storage.ID); v.Connected {
		t.Fatal("connected through another session")
	}
	manager.must("POST", "/api/storages/"+made.Storage.ID+"/connect", map[string]any{"back": "backups/storages"}, &started)
	u, _ = url.Parse(started.URL)
	manager.get("/auth/storage/callback?state=" + u.Query().Get("state") + "&code=good")
	if v := viewOf(t, h, made.Storage.ID); !v.Connected {
		t.Fatal("not connected")
	}
	// A used state is gone.
	manager.get("/auth/storage/callback?state=" + u.Query().Get("state") + "&code=good")
	if n := len(h.auditActions("storage.connect")); n != 1 {
		t.Fatalf("connections noted: %d", n)
	}
	// The secrets are sealed in the database.
	raw, _ := os.ReadFile(filepath.Join(h.app.Cfg.DataDir, "lighthouse.db"))
	wal, _ := os.ReadFile(filepath.Join(h.app.Cfg.DataDir, "lighthouse.db-wal"))
	raw = append(raw, wal...)
	if strings.Contains(string(raw), "very-secret") || strings.Contains(string(raw), `"refresh_token":"rt"`) {
		t.Fatal("secret in the database in clear")
	}
}

func viewOf(t *testing.T, h *harness, id string) app.StorageView {
	st, err := h.app.Store.Storage(id)
	if err != nil {
		t.Fatal(err)
	}
	return h.app.ViewStorage(st)
}

func TestBackupsOnAGateway(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var gwHandler http.Handler = http.NotFoundHandler()
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { gwHandler.ServeHTTP(w, r) }))
	defer gw.Close()
	g, token, err := h.app.CreateGateway("Zuhause", gw.URL, "admin", "")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	handler := gateway.NewHandlerLocal(token, nil, "t", slog.New(slog.NewTextHandler(io.Discard, nil)), true)
	gwHandler = handler

	// A gateway serves central storages only.
	if _, err := h.app.CreateStorage(context.Background(), app.StorageInput{Name: "x", Kind: "gateway", GroupID: 1, Config: storage.Config{GatewayID: g.ID}}, "admin", ""); err == nil {
		t.Fatal("gateway storage of a group")
	}
	var made struct {
		Storage app.StorageView `json:"storage"`
	}
	h.must("POST", "/api/storages", map[string]any{"name": "NAS daheim", "kind": "gateway", "group_id": 0, "config": map[string]any{"gateway_id": g.ID, "folder": "lighthouse"}}, &made)
	st := made.Storage
	// Without a folder the gateway keeps nothing, and says so.
	var checked struct {
		Storage app.StorageView `json:"storage"`
	}
	h.must("POST", "/api/storages/"+st.ID+"/check", nil, &checked)
	if !strings.Contains(checked.Storage.CheckError, "LIGHTHOUSE_GATEWAY_STORAGE") {
		t.Fatalf("check without folder: %q", checked.Storage.CheckError)
	}
	handler.Store = root
	h.must("POST", "/api/storages/"+st.ID+"/check", nil, &checked)
	if checked.Storage.CheckError != "" {
		t.Fatalf("check: %q", checked.Storage.CheckError)
	}

	f := newFakeSite(t)
	f.connector = "1.2.0"
	f.caps = append(f.caps, "backup")
	f.inc = &fakeIncremental{
		tables: []fakeTable{{"#head", "-- head\n\n", ""}, {"wp_options", "-- wp_options\nDROP TABLE IF EXISTS `wp_options`;\nCREATE TABLE `wp_options` (a int);\n\n", "c1"}, {"#tail", "SET FOREIGN_KEY_CHECKS=1;\n", ""}},
		files:  []fakeFile{{"index.php", "<?php // index\n", 100, 0o644}},
	}
	id := h.addSite(f, "Alpha", 1, "stable")
	h.must("PUT", "/api/backup-settings", map[string]any{"site_ids": []string{id}, "storage": st.ID}, nil)
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "backup.create", "site_ids": []string{id}}, &job)
	if done := h.waitJob(job.ID); done.Items[0].Status != "ok" {
		t.Fatalf("backup: %+v", done.Items[0])
	}
	list, _ := h.app.Store.Backups(id)
	if list[0].Place != "remote" {
		t.Fatalf("place: %+v", list[0])
	}
	var files int
	filepath.WalkDir(filepath.Join(dir, "lighthouse"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(p, "/objects/") {
			files++
		}
		return nil
	})
	if files == 0 {
		t.Fatal("no objects on the gateway")
	}
	if sql := string(archiveOf(t, h, list[0], "database.zip")); !strings.Contains(sql, "database.sql") {
		t.Fatal("archive from the gateway")
	}
	if status, _ := h.call("DELETE", "/api/gateways/"+g.ID, nil, nil); status != http.StatusConflict {
		t.Fatalf("delete gateway with a storage: %d", status)
	}
}
