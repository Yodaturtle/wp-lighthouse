package api_test

import (
	"context"
	"sort"

	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"lighthouse/internal/lang"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexedwards/scs/v2"

	"lighthouse/internal/api"
	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/config"
	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
	"lighthouse/internal/wporg"
)

// ---- test harness ------------------------------------------------------------

type harness struct {
	t      *testing.T
	app    *app.App
	srv    *httptest.Server
	client *http.Client
}

func newHarness(t *testing.T) *harness { return newHarnessWith(t, nil) }

// newHarnessWith starts an instance whose configuration the caller may adjust first.
func newHarnessWith(t *testing.T, adjust func(*config.Config)) *harness {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{DataDir: dir, KeyDir: dir + "/keys", AllowInsecure: true}
	if adjust != nil {
		adjust(cfg)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := keys.LoadOrCreate(cfg.KeyDir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(cfg, st, ring, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	// The daily checks from outside would send requests to the fake sites at unpredictable times.
	st.SetSetting("security_probe", "0")
	a.WPOrg = wporg.New("http://127.0.0.1:9/") // no test asks the real plugin directory
	st.SetSetting("backup_encrypt_new", "0")   // backups stay plain unless a test turns encryption on
	st.SetSetting("advisories_enabled", "0")   // nor the real advisory service
	a.Start()
	srv := httptest.NewServer(api.New(a))
	jar, _ := cookiejar.New(nil)
	h := &harness{t: t, app: a, srv: srv, client: &http.Client{Jar: jar}}
	t.Cleanup(func() {
		srv.Close()
		a.Shutdown(t.Context())
		st.Close()
	})
	return h
}

type apiError struct {
	Error struct{ Code, Message string }
}

// call performs a JSON request and decodes the answer into out. It returns the status and error code.
func (h *harness) call(method, path string, body any, out any) (int, string) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, h.srv.URL+path, rd)
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		var e apiError
		json.Unmarshal(raw, &e)
		return resp.StatusCode, e.Error.Code
	}
	if out != nil {
		if err := json.Unmarshal(localized(raw), out); err != nil {
			h.t.Fatalf("%s %s: cannot decode %s", method, path, raw)
		}
	}
	return resp.StatusCode, ""
}

// localized renders the references of the language pack in an answer, as the interface does.
func localized(raw []byte) []byte {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(lang.RenderAll(v)) != nil {
		return raw
	}
	return bytes.TrimSpace(b.Bytes())
}

func (h *harness) must(method, path string, body any, out any) {
	h.t.Helper()
	if status, code := h.call(method, path, body, out); status >= 400 {
		h.t.Fatalf("%s %s failed: %d %s", method, path, status, code)
	}
}

func (h *harness) setupAndLogin() string {
	h.t.Helper()
	var res struct {
		RecoveryKey string `json:"recovery_key"`
	}
	h.must("POST", "/api/setup", map[string]string{"app_name": "Test", "base_url": h.srv.URL, "username": "admin", "password": "a-long-test-password"}, &res)
	if res.RecoveryKey == "" {
		h.t.Fatal("setup did not return a recovery key")
	}
	return res.RecoveryKey
}

// injectSession stores a session for the account the way a sign-in does and returns the
// cookie value. stepUpAt is the time of the last fresh authentication.
func (h *harness) injectSession(userID int64, grants auth.Grants, stepUpAt int64, extra map[string]string) string {
	h.t.Helper()
	sm := scs.New()
	sm.Store = h.app.Store.Sessions()
	sm.HashTokenInStore = true
	sm.Lifetime = time.Hour
	ctx, err := sm.Load(store.WithSessionWrite(context.Background()), "")
	if err != nil {
		h.t.Fatal(err)
	}
	raw, _ := json.Marshal(grants)
	ref := keys.RandomToken(12)
	sm.Put(ctx, "uid", userID)
	sm.Put(ctx, "grants", string(raw))
	sm.Put(ctx, "stepup", stepUpAt)
	sm.Put(ctx, "ref", ref)
	note := store.SessionWriteOf(ctx)
	note.Create, note.Ref, note.UserID = true, ref, userID
	for k, v := range extra {
		sm.Put(ctx, k, v)
		if k == "sid" {
			note.ProviderSID = v
		}
	}
	token, _, err := sm.Commit(ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return token
}

// sessionWorks reports whether the session cookie still signs in.
func (h *harness) sessionWorks(token string) bool {
	req, _ := http.NewRequest("GET", h.srv.URL+"/api/session", nil)
	req.AddCookie(&http.Cookie{Name: "lh_session", Value: token})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// useSession makes the harness send the given session cookie.
func (h *harness) useSession(token string) {
	jar, _ := cookiejar.New(nil)
	req, _ := http.NewRequest("GET", h.srv.URL, nil)
	jar.SetCookies(req.URL, []*http.Cookie{{Name: "lh_session", Value: token}})
	h.client = &http.Client{Jar: jar}
}

func (h *harness) upload(files map[string][]byte, replace bool) []app.UploadResult {
	h.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for name, data := range files {
		w, _ := mw.CreateFormFile("files", name)
		w.Write(data)
	}
	mw.Close()
	path := "/api/repo/upload"
	if replace {
		path += "?replace=1"
	}
	req, _ := http.NewRequest("POST", h.srv.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Results []app.UploadResult `json:"results"`
	}
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || json.Unmarshal(localized(raw), &out) != nil {
		h.t.Fatalf("upload failed: %d %s", resp.StatusCode, raw)
	}
	return out.Results
}

func (h *harness) waitJob(id int64) store.Job {
	h.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var job store.Job
		h.must("GET", fmt.Sprintf("/api/jobs/%d", id), nil, &job)
		if job.Open == 0 {
			return job
		}
		time.Sleep(50 * time.Millisecond)
	}
	h.t.Fatal("job did not finish")
	return store.Job{}
}

func pluginZip(slug, version, extra string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create(slug + "/" + slug + ".php")
	fmt.Fprintf(w, "<?php\n/*\nPlugin Name: %s\nVersion: %s\nDescription: Test plugin\nAuthor: Example\n*/\n// %s\n", strings.ToUpper(slug), version, extra)
	zw.Close()
	return buf.Bytes()
}

// ---- fake connector ----------------------------------------------------------

// fakeSite imitates the WordPress connector closely enough to test the server side
// of the protocol: it verifies command signatures and signs its answers.
type fakeSite struct {
	movedTo      string           // the address a move went to
	moveLeft     int              // steps a move still takes
	pings        []string         // hosts the commands arrived at
	updateWatch  map[string]any   // what the connector reports about hidden updates
	unavailable  int              // the next commands answered by the server in front of the site with 503
	maintenance  bool             // ... as WordPress in maintenance mode does, with Retry-After
	actionFile   map[string]any   // the file an action of the site hands out
	ownFields    []any            // further fields of the connector's own settings
	events       []map[string]any // what the site reports as changed without Lighthouse
	health       map[string]any   // what the site reports about its own state
	comments     map[string]any   // the comments of the site in numbers
	pack         []byte           // the archive the site hands over in pieces
	packLie      string           // "hash", "size" or "long": how the site cheats when handing it over
	packEnded    int
	files        map[string][]byte // the files of the site, by path
	fileParts    map[string][]byte // uploads that are still arriving, by id
	fileMTime    int64
	listExtra    []map[string]any  // entries the site adds to every listing
	fileDrift    int64             // makes the file look changed with every further piece
	settingsHash string            // what the site names as the state of the settings of the connector
	backupParts  [][]byte          // the parts of a backup, in order
	backupKinds  []string          // db or files, one per part
	backupAt     int               // the part that waits to be fetched
	backupLie    bool              // names a wrong hash for the parts
	backupGone   int               // how often the site was told to clear the backup
	inc          *fakeIncremental  // a site that backs up incrementally
	restoreGot   map[string][]byte // the archives of a restore as they arrived, by name
	restoreStart map[string]any    // the arguments restore.start came with
	restoreSteps int               // how often restore.apply was asked
	restoreFail  bool              // the site gives up while applying
	restoreGone  int               // how often the site was told to cancel a restore
	t            *testing.T
	srv          *httptest.Server
	mu           sync.Mutex
	priv         ed25519.PrivateKey
	pkg          protocol.PairingPackage
	plugins      map[string]string // slug -> version
	modified     map[string]int64  // slug -> time the files were written
	active       map[string]bool
	caps         []string
	// settingsForms are further plugins the site offers settings for.
	settingsForms []map[string]any
	listArgs      []map[string]any
	nonces        map[string]bool
	breakSig      bool
	lastActor     string
	loginTokens   int
	wpVersion     string
	coreUpdate    string
	themeUpdate   string
	translation   int
	security      map[string]bool
	frontStatus   int // answer of the public address, 200 by default
	frontBody     string
	// frontHeaders: headers of the public address; headers: what the connector reports about its
	// security headers (0.36), and noHeaders keeps the switches from taking effect.
	// privacyReports: what a connector from 0.37 on answers to settings.privacy.
	privacyReports []map[string]any
	frontHeaders   map[string]string
	headers        map[string]any
	commands       []string
	noHeaders      bool
	// via is the address the site seems to come from, for an instance behind a trusted proxy.
	via string
	// redirectFrontTo sends visitors of the public address elsewhere.
	redirectFrontTo string
	onRequest       func(*http.Request)
	// async imitates connector 0.6: changing commands are confirmed at once and the result is reported later.
	async bool
	// dropAfterQueue additionally breaks the connection instead of confirming.
	dropAfterQueue bool
	// hold keeps the result of a queued command back until it is closed; stall lets every command
	// request hang until it is closed or the caller gives up.
	hold, stall chan struct{}
	connector   string
	// managed records the commands of the standard management; mediaBytes the last upload.
	managed    []protocol.Command
	mediaBytes []byte
	// Security: further reported facts, the file check, the arguments of the last report
	// command and public pages by path and query for the checks from outside.
	secInfo map[string]any
	// reportExtra: further fields of the inventory report.
	reportExtra map[string]any
	// activity: the entries of the activity log of the site, oldest first; activityDiff the
	// comparisons by id; activityReads counts activity.read.
	activity      []map[string]any
	activityDiff  map[int64]any
	activityReads int
	scan          map[string]any
	reportArgs    map[string]any
	scansAsked    int // reports that asked for the file check; a later plain report must not hide one
	pages         map[string]fakePage
	// reports counts inventory commands. With staleResults a changing command answers with
	// the inventory from before the change, like a site whose old code is still loaded.
	reports      int
	staleResults bool
	phpVersion   string
	themeVersion string
	// seq records the changing plugin commands in the order they arrived ("plugin.activate newtool");
	// failNext makes the commands named this way fail.
	seq      []string
	failNext map[string]bool
	// Themes besides "base": slug -> version; activeTheme names the active one ("" = base).
	themes      map[string]string
	activeTheme string
	themeSource map[string]string // slug -> source the site reports
	asked       []string          // public addresses that were requested, in order
	// capsLocked: the capabilities can only be changed on the site itself.
	capsLocked bool
	// Several instances on one site (connector 0.13): the role of this instance, plugins another
	// instance delivered (slug -> version on offer there), the other instances as the primary one
	// sees them, and what the site was told about them.
	role    string
	foreign map[string]string
	// wporg: plugins the site got from WordPress.org, with the update on offer ("" for none).
	wporg     map[string]string
	instances []map[string]any
	updated   []string
	// backups: what the backup plugins of the site record (connector 0.15); nil leaves it out.
	backups []map[string]any
	// staging: the copy as the connector keeps it (connector 0.17); stagingSteps counts the steps,
	// stagingArgs holds the arguments of the last start, stagingFailAt fails the build at that step.
	staging       map[string]any
	stagingSteps  int
	stagingArgs   map[string]any
	stagingFailAt int
	// Shared notes (connector 0.24): the identity of the site, what the other instances left
	// there, and what this instance left with its last security.share.
	uid          string
	sharedOthers []map[string]any
	sharedArgs   map[string]any
	// recovery: hash and fingerprint of the recovery key as the connector stores them (0.33),
	// with its use on the site; recoverySets counts the deliveries.
	recovery     map[string]any
	recoverySets int
}

type fakePage struct {
	status int
	header map[string]string
	body   string
}

func newFakeSite(t *testing.T) *fakeSite {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	f := &fakeSite{t: t, priv: priv, plugins: map[string]string{"hello": "1.0"}, active: map[string]bool{"hello": true}, nonces: map[string]bool{},
		caps: []string{"inventory", "updates", "plugins", "login"}, wpVersion: "6.8", themeUpdate: "1.1"}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeSite) pubKey() string {
	return base64.StdEncoding.EncodeToString(f.priv.Public().(ed25519.PublicKey))
}

func (f *fakeSite) sign(b []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, b))
}

func (f *fakeSite) loadPackage(encoded string) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(encoded, "LHPAIR1."))
	if err != nil || json.Unmarshal(raw, &f.pkg) != nil {
		f.t.Fatalf("invalid pairing package: %v", err)
	}
}

// pair calls the pairing endpoint like the connector does and verifies the signed answer.
func (f *fakeSite) pair() (int, string) {
	body, _ := json.Marshal(protocol.PairRequest{Site: f.pkg.Site, Code: f.pkg.Code, SiteKey: f.pubKey(), SiteURL: f.srv.URL,
		Endpoint: f.srv.URL + "/wp-json/lighthouse/v1/", ConnectorVersion: "0.1.0"})
	req, _ := http.NewRequest("POST", f.pkg.URL+"/connector/v1/pair", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if f.via != "" {
		req.Header.Set("X-Forwarded-For", f.via)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return resp.StatusCode, ""
	}
	if !keys.Verify(f.pkg.InstanceKey, raw, resp.Header.Get(protocol.SignatureHeader)) {
		f.t.Fatal("pairing answer is not signed by the instance key")
	}
	var res app.PairResult
	json.Unmarshal(raw, &res)
	return 200, res.Fingerprint
}

func (f *fakeSite) report() map[string]any {
	plugins := []map[string]any{}
	for slug, version := range f.plugins {
		entry := map[string]any{"file": slug + "/" + slug + ".php", "slug": slug, "name": strings.ToUpper(slug), "version": version, "active": f.active[slug], "update": "", "source": "other"}
		if at, ok := f.modified[slug]; ok {
			entry["modified"] = at
		}
		if offer, ok := f.foreign[slug]; ok {
			entry["source"], entry["update"] = "foreign", offer
		}
		if offer, ok := f.wporg[slug]; ok {
			entry["source"], entry["update"] = "wporg", offer
		}
		plugins = append(plugins, entry)
	}
	php := f.phpVersion
	if php == "" {
		php = "8.3"
	}
	theme := f.themeVersion
	if theme == "" {
		theme = "1.0"
	}
	themes := []map[string]any{{"slug": "base", "name": "Base", "version": theme, "active": f.activeTheme == "" || f.activeTheme == "base", "update": f.themeUpdate}}
	extra := make([]string, 0, len(f.themes))
	for slug := range f.themes {
		extra = append(extra, slug)
	}
	sort.Strings(extra)
	for _, slug := range extra {
		themes = append(themes, map[string]any{"slug": slug, "name": strings.ToUpper(slug), "version": f.themes[slug], "active": f.activeTheme == slug, "update": "", "source": f.themeSource[slug]})
	}
	rep := map[string]any{"wp_version": f.wpVersion, "php_version": php, "connector_version": f.connectorVersion(), "capabilities": f.caps, "caps_locked": f.capsLocked, "plugins": plugins,
		"core_update": f.coreUpdate, "translation_updates": f.translation,
		"themes": themes}
	if f.health != nil {
		rep["health"] = f.health
	}
	if f.comments != nil {
		rep["comments"] = f.comments
	}
	if f.events != nil {
		rep["events"] = f.events
	}
	if f.role != "" {
		rep["role"], rep["shared"], rep["instances"] = f.role, true, f.instances
	}
	if f.secInfo != nil {
		rep["security_info"] = f.secInfo
	}
	for k, v := range f.reportExtra {
		rep[k] = v
	}
	if f.activity != nil {
		head, oldest := int64(0), int64(0)
		if n := len(f.activity); n > 0 {
			head, oldest = f.activity[n-1]["id"].(int64), f.activity[0]["id"].(int64)
		}
		rep["activity"] = map[string]any{"head": head, "oldest": oldest, "days": 30}
	}
	if f.scan != nil {
		rep["security_scan"] = f.scan
	}
	if f.security != nil {
		rep["security"] = f.security
	}
	if f.backups != nil {
		rep["backups"] = f.backups
	}
	if f.updateWatch != nil {
		rep["update_watch"] = f.updateWatch
	}
	if f.connector == "0.17.0" || f.connector == "1.7.0" {
		rep["staging"] = map[string]any{"root": "/srv/site", "home": "http://site.test", "current": f.staging}
	}
	if f.uid != "" {
		rep["site_uid"] = f.uid
	}
	if f.sharedOthers != nil {
		rep["shared_security"] = f.sharedOthers
	}
	if f.headers != nil {
		rep["headers"] = f.headers
	}
	if f.recovery != nil {
		rep["recovery"] = map[string]any{"fp": f.recovery["fp"], "set_at": 1, "used_at": f.recovery["used_at"], "used_by": f.recovery["used_by"]}
	}
	return rep
}

func (f *fakeSite) connectorVersion() string {
	if f.connector != "" {
		return f.connector
	}
	return "0.23.0"
}

var queueable = map[string]bool{"theme.install": true, "theme.activate": true, "theme.delete": true, "plugin.install": true, "plugin.update": true, "plugin.activate": true, "plugin.deactivate": true, "plugin.delete": true, "theme.update": true, "translations.update": true, "core.update": true}

// reportLater runs a queued command and sends the signed result to Lighthouse, like the queue of the connector.
func (f *fakeSite) reportLater(cmd protocol.Command) {
	go func() {
		time.Sleep(150 * time.Millisecond)
		f.mu.Lock()
		hold := f.hold
		f.mu.Unlock()
		if hold != nil {
			<-hold
		}
		rec := httptest.NewRecorder()
		f.mu.Lock()
		f.run(rec, cmd)
		f.mu.Unlock()
		req, _ := http.NewRequest("POST", f.pkg.URL+"/connector/v1/result", bytes.NewReader(rec.Body.Bytes()))
		req.Header.Set(protocol.SignatureHeader, rec.Header().Get(protocol.SignatureHeader))
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
}

func (f *fakeSite) answer(w http.ResponseWriter, cmd protocol.Command, ok bool, code, msg string, data any) {
	raw, _ := json.Marshal(data)
	body, _ := json.Marshal(protocol.Response{V: 1, Site: f.pkg.Site, Nonce: cmd.Nonce, OK: ok, Code: code, Error: msg, Time: time.Now().Unix(), Data: raw})
	sig := f.sign(body)
	if f.breakSig {
		sig = f.sign([]byte("something else"))
	}
	w.Header().Set(protocol.SignatureHeader, sig)
	w.Write(body)
}

func (f *fakeSite) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	if stall := f.stall; stall != nil && r.URL.Path == "/wp-json/lighthouse/v1/command" {
		f.mu.Unlock()
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		select {
		case <-stall:
		case <-r.Context().Done():
			return
		}
		f.mu.Lock()
	}
	defer f.mu.Unlock()
	if f.onRequest != nil {
		f.onRequest(r)
	}
	if r.URL.Path == "/wp-json/lighthouse/v1/command" {
		f.pings = append(f.pings, r.Host)
	}
	if f.unavailable > 0 && r.URL.Path == "/wp-json/lighthouse/v1/command" {
		f.unavailable--
		if f.maintenance {
			w.Header().Set("Retry-After", "600")
		} else {
			w.Header().Set("Server", "nginx/1.27.0")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, "<html><body>Service Unavailable</body></html>")
		return
	}
	if r.URL.Path != "/wp-json/lighthouse/v1/command" {
		f.asked = append(f.asked, r.URL.RequestURI())
	}
	if page, ok := f.pages[r.URL.RequestURI()]; ok {
		for k, v := range page.header {
			w.Header().Set(k, v)
		}
		if page.status != 0 {
			w.WriteHeader(page.status)
		}
		io.WriteString(w, page.body)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/" && r.URL.RawQuery == "" {
		if f.redirectFrontTo != "" {
			http.Redirect(w, r, f.redirectFrontTo, http.StatusFound)
			return
		}
		for k, v := range f.frontHeaders {
			w.Header().Set(k, v)
		}
		if f.frontStatus != 0 {
			w.WriteHeader(f.frontStatus)
		}
		io.WriteString(w, f.frontBody)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var cmd protocol.Command
	json.Unmarshal(body, &cmd)
	sig := r.Header.Get(protocol.SignatureHeader)
	if r.URL.Path == "/wp-json/lighthouse/v1/command" && cmd.Cmd == "rekey" && keys.Verify(f.pkg.RecoveryKey, body, sig) && cmd.Site == f.pkg.Site {
		// Like the connector: only the pinned recovery key may replace the instance key.
		f.pkg.InstanceKey = cmd.Args["instance_key"].(string)
		f.answer(w, cmd, true, "", "", map[string]any{"message": "ok"})
		return
	}
	if r.URL.Path != "/wp-json/lighthouse/v1/command" || !keys.Verify(f.pkg.InstanceKey, body, sig) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	now := time.Now().Unix()
	if cmd.Site != f.pkg.Site || cmd.Instance != f.pkg.Instance || cmd.Exp < now || f.nonces[cmd.Nonce] {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	f.nonces[cmd.Nonce] = true
	f.lastActor = cmd.Actor
	if f.async && queueable[cmd.Cmd] {
		f.reportLater(cmd)
		if f.dropAfterQueue {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
		}
		f.answer(w, cmd, true, "QUEUED", "", map[string]any{"queued": true})
		return
	}
	f.run(w, cmd)
}

// run executes a verified command and writes the signed answer.
func (f *fakeSite) run(w http.ResponseWriter, cmd protocol.Command) {
	switch cmd.Cmd {
	case "ping":
		f.answer(w, cmd, true, "", "", map[string]any{"pong": true})
	case "move.start":
		f.movedTo, f.moveLeft = cmd.Args["home"].(string), 2
		f.answer(w, cmd, true, "", "", map[string]any{"status": "working", "table": 0, "tables": 2})
	case "move.step":
		f.moveLeft--
		status := "working"
		if f.moveLeft <= 0 {
			status = "done"
		}
		f.answer(w, cmd, true, "", "", map[string]any{"status": status, "table": 2 - f.moveLeft, "tables": 2, "rewritten": 7, "home": f.movedTo})
	case "activity.read":
		f.activityReads++
		after, _ := cmd.Args["after"].(float64)
		limit, _ := cmd.Args["limit"].(float64)
		items := []map[string]any{}
		head, oldest := int64(0), int64(0)
		for _, e := range f.activity {
			id := e["id"].(int64)
			if oldest == 0 {
				oldest = id
			}
			head = id
			if id > int64(after) && len(items) < int(limit) {
				items = append(items, e)
			}
		}
		f.answer(w, cmd, true, "", "", map[string]any{"quiet": true, "head": head, "oldest": oldest, "items": items})
	case "activity.diff":
		id, _ := cmd.Args["id"].(float64)
		d, ok := f.activityDiff[int64(id)]
		if !ok {
			f.answer(w, cmd, false, "NOT_FOUND", "gone", nil)
			return
		}
		f.answer(w, cmd, true, "", "", map[string]any{"quiet": true, "diff": d})
	case "report":
		f.reports++
		f.reportArgs = cmd.Args
		if cmd.Args["scan"] == true {
			f.scansAsked++
		}
		f.answer(w, cmd, true, "", "", f.report())
	case "plugin.install":
		if cmd.Args["source"] == "repo" {
			if _, hasID := cmd.Args["version_id"]; hasID {
				f.answer(w, cmd, false, "BAD", "internal id leaked", nil)
				return
			}
			slug, version := cmd.Args["slug"].(string), cmd.Args["version"].(string)
			resp, err := http.Get(cmd.Args["download_url"].(string))
			if err != nil || resp.StatusCode != 200 {
				f.answer(w, cmd, false, "DOWNLOAD", "download failed", nil)
				return
			}
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			sum := sha256.Sum256(data)
			shaHex := hex.EncodeToString(sum[:])
			manifest := protocol.PackageManifest(slug, version, shaHex, int64(len(data)))
			if shaHex != cmd.Args["sha256"] || !keys.Verify(f.pkg.InstanceKey, manifest, cmd.Args["signature"].(string)) {
				f.answer(w, cmd, false, "SIGNATURE", "package signature invalid", nil)
				return
			}
			f.seq = append(f.seq, "plugin.install "+slug)
			if f.failNext["plugin.install "+slug] {
				f.answer(w, cmd, false, "DOWNLOAD", "download failed", nil)
				return
			}
			f.plugins[slug] = version
			if cmd.Args["activate"] == true {
				f.active[slug] = true
			}
		} else {
			// From WordPress.org: the current version, or the one the command names.
			version := "9.9"
			if named, _ := cmd.Args["version"].(string); named != "" {
				version = named
			}
			f.plugins[cmd.Args["slug"].(string)] = version
		}
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Installiert.", "report": f.report()})
	case "backup.start", "backup.step", "backup.done", "backup.cancel", "backup.list", "backup.want":
		if f.inc != nil && cmd.Cmd != "backup.cancel" {
			f.answer(w, cmd, true, "", "", f.inc.command(f, cmd.Cmd, cmd.Args))
			return
		}
		switch cmd.Cmd {
		case "backup.start":
			f.backupAt = 0
		case "backup.done":
			f.backupAt++
		case "backup.cancel":
			f.backupGone++
			f.answer(w, cmd, true, "", "", map[string]any{"removed": true})
			return
		}
		st := map[string]any{"status": "done", "phase": "done", "tables": 2, "table": 2, "rows": 5, "views": 1, "files": 3, "taken": 2, "left_out": 1, "site": map[string]any{"home": f.srv.URL, "siteurl": f.srv.URL, "prefix": "wp_", "wp": "6.9", "php": "8.4.0", "db": "11.8.0-MariaDB", "charset": "utf8mb4", "collate": "utf8mb4_unicode_520_ci", "root": "/srv/www", "tech": []string{"lighthouse-service"}}, "log": []string{"Nicht lesbar, ausgelassen: x.lock"}}
		if f.backupAt < len(f.backupParts) {
			sum := sha256.Sum256(f.backupParts[f.backupAt])
			hash := hex.EncodeToString(sum[:])
			if f.backupLie {
				hash = strings.Repeat("0", 64)
			}
			st["status"], st["phase"] = "part", f.backupKinds[f.backupAt]
			st["part"] = map[string]any{"n": f.backupAt, "kind": f.backupKinds[f.backupAt], "size": len(f.backupParts[f.backupAt]), "sha256": hash}
		}
		f.answer(w, cmd, true, "", "", st)
	case "restore.start":
		f.restoreStart, f.restoreGot, f.restoreSteps = cmd.Args, map[string][]byte{}, 0
		f.answer(w, cmd, true, "", "", map[string]any{"id": "r1", "message": "Restore prepared."})
	case "restore.put":
		name, _ := cmd.Args["archive"].(string)
		data, _ := base64.StdEncoding.DecodeString(cmd.Args["data"].(string))
		if int(cmd.Args["offset"].(float64)) != len(f.restoreGot[name]) || cmd.Args["id"] != "r1" {
			f.answer(w, cmd, false, "STATE", "Die Teile kamen nicht in Reihenfolge an.", nil)
			return
		}
		f.restoreGot[name] = append(f.restoreGot[name], data...)
		f.answer(w, cmd, true, "", "", map[string]any{"received": len(f.restoreGot[name]), "complete": cmd.Args["last"] == true && len(f.restoreGot) == 2})
	case "restore.apply":
		f.restoreSteps++
		st := map[string]any{"id": "r1", "status": "applying", "phase": "files", "text": "Dateien: 1 von 3", "files": 1, "tables": 0, "log": []string{}}
		if f.restoreFail {
			st["status"], st["phase"], st["error"] = "failed", "db", "Die Datenbank hat eine Anweisung verweigert."
		} else if f.restoreSteps >= 3 {
			st["status"], st["phase"], st["files"], st["tables"], st["rewritten"], st["log"] = "done", "done", 3, 2, 4, []string{"3 Dateien geschrieben"}
			// What the site kept although the backup does not hold it (connector 1.8.1).
			if exact, _ := f.restoreStart["exact"].(bool); !exact {
				st["extra"] = 2
			}
		}
		f.answer(w, cmd, true, "", "", st)
	case "restore.cancel":
		f.restoreGone++
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Restore cancelled."})
	case "backup.read":
		if f.inc != nil {
			part := f.inc.part
			offset := int(cmd.Args["offset"].(float64))
			end := min(offset+1000, len(part))
			f.answer(w, cmd, true, "", "", map[string]any{"offset": offset, "data": base64.StdEncoding.EncodeToString(part[offset:end]), "eof": end >= len(part)})
			return
		}
		part := f.backupParts[int(cmd.Args["n"].(float64))]
		offset := int(cmd.Args["offset"].(float64))
		end := min(offset+1000, len(part))
		f.answer(w, cmd, true, "", "", map[string]any{"offset": offset, "data": base64.StdEncoding.EncodeToString(part[offset:end]), "eof": end >= len(part)})
	case "files.list":
		entries := append([]map[string]any{}, f.listExtra...)
		for name, data := range f.files {
			entries = append(entries, map[string]any{"name": name, "type": "file", "size": len(data), "mtime": 1795000000, "perms": "0644", "writable": true})
		}
		f.answer(w, cmd, true, "", "", map[string]any{"path": cmd.Args["path"], "entries": entries, "writable": true})
	case "files.read":
		name, _ := cmd.Args["path"].(string)
		data, ok := f.files[name]
		if !ok {
			f.answer(w, cmd, false, "MISSING", "Die Datei ist nicht mehr vorhanden.", nil)
			return
		}
		offset := int(cmd.Args["offset"].(float64))
		end := min(offset+1000, len(data))
		if offset > 0 {
			f.fileMTime += f.fileDrift
		}
		f.answer(w, cmd, true, "", "", map[string]any{"size": len(data), "mtime": 1795000000 + f.fileMTime, "offset": offset, "data": base64.StdEncoding.EncodeToString(data[offset:end]), "eof": end >= len(data)})
	case "files.write":
		name, _ := cmd.Args["path"].(string)
		id, _ := cmd.Args["id"].(string)
		piece, _ := base64.StdEncoding.DecodeString(cmd.Args["data"].(string))
		if int(cmd.Args["offset"].(float64)) != len(f.fileParts[id]) {
			f.answer(w, cmd, false, "STATE", "Die Stücke der Datei sind nicht der Reihe nach angekommen.", nil)
			return
		}
		if f.fileParts == nil {
			f.fileParts = map[string][]byte{}
		}
		f.fileParts[id] = append(f.fileParts[id], piece...)
		if cmd.Args["last"] != true {
			f.answer(w, cmd, true, "", "", map[string]any{"received": len(f.fileParts[id])})
			return
		}
		whole := f.fileParts[id]
		delete(f.fileParts, id)
		sum := sha256.Sum256(whole)
		old, exists := f.files[name]
		oldSum := sha256.Sum256(old)
		switch {
		case hex.EncodeToString(sum[:]) != cmd.Args["sha256"] || int(cmd.Args["size"].(float64)) != len(whole):
			f.answer(w, cmd, false, "SIGNATURE", "Die Datei ist nicht unverändert angekommen.", nil)
		case exists && cmd.Args["overwrite"] != true:
			f.answer(w, cmd, false, "CONFLICT", "Es gibt bereits eine Datei mit diesem Namen.", nil)
		case cmd.Args["expect"] != nil && (!exists || hex.EncodeToString(oldSum[:]) != cmd.Args["expect"]):
			f.answer(w, cmd, false, "CONFLICT", "Die Datei wurde inzwischen geändert.", nil)
		default:
			f.files[name] = whole
			f.answer(w, cmd, true, "", "", map[string]any{"size": len(whole)})
		}
	case "files.delete":
		name, _ := cmd.Args["path"].(string)
		if _, ok := f.files[name]; !ok {
			f.answer(w, cmd, false, "MISSING", "Die Datei ist nicht mehr vorhanden.", nil)
			return
		}
		delete(f.files, name)
		f.answer(w, cmd, true, "", "", map[string]any{"removed": 1})
	case "files.mkdir":
		f.seq = append(f.seq, "mkdir "+cmd.Args["path"].(string))
		f.answer(w, cmd, true, "", "", map[string]any{"message": "ok"})
	case "pack.start":
		sum := sha256.Sum256(f.pack)
		head := map[string]any{"id": strings.Repeat("a", 32), "name": "x.zip", "size": len(f.pack), "sha256": hex.EncodeToString(sum[:]), "files": 1, "chunk": 1000}
		if f.packLie == "hash" {
			head["sha256"] = strings.Repeat("0", 64)
		}
		if f.packLie == "size" {
			head["size"] = int64(700) << 20
		}
		f.answer(w, cmd, true, "", "", head)
	case "pack.read":
		offset := int(cmd.Args["offset"].(float64))
		end := min(offset+1000, len(f.pack))
		data := f.pack[offset:end]
		if f.packLie == "long" {
			data = append(append([]byte{}, data...), bytes.Repeat([]byte("x"), 5000)...)
		}
		f.answer(w, cmd, true, "", "", map[string]any{"offset": offset, "data": base64.StdEncoding.EncodeToString(data), "eof": end >= len(f.pack)})
	case "pack.end":
		f.packEnded++
		f.answer(w, cmd, true, "", "", map[string]any{"removed": true})
	case "plugin.activate", "plugin.deactivate", "plugin.delete":
		file, _ := cmd.Args["file"].(string)
		slug := strings.Split(file, "/")[0]
		step := cmd.Cmd + " " + slug
		f.seq = append(f.seq, step)
		if _, leaked := cmd.Args["_chain"]; leaked {
			f.answer(w, cmd, false, "BAD", "internal note leaked", nil)
			return
		}
		if _, ok := f.plugins[slug]; !ok || f.failNext[step] {
			f.answer(w, cmd, false, "FAILED", "Das Plugin hat einen Fehler gemeldet.", nil)
			return
		}
		switch cmd.Cmd {
		case "plugin.activate":
			f.active[slug] = true
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Aktiviert.", "report": f.report()})
		case "plugin.deactivate":
			f.active[slug] = false
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Deaktiviert.", "report": f.report()})
		default:
			delete(f.plugins, slug)
			delete(f.active, slug)
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Gelöscht.", "report": f.report()})
		}
	case "settings.list":
		fields := []any{}
		if f.headers != nil {
			fields = append(fields, map[string]any{"key": "headers_nosniff", "type": "bool", "value": false})
		}
		fields = append(fields, f.ownFields...)
		hash := "h1"
		if f.settingsHash != "" {
			hash = f.settingsHash
		}
		providers := []map[string]any{{"slug": "lighthouse-connector", "title": "Lighthouse Connector", "hash": hash, "fields": fields}}
		providers = append(providers, f.settingsForms...)
		f.listArgs = append(f.listArgs, cmd.Args)
		if only, _ := cmd.Args["only"].(string); only != "" {
			kept := []map[string]any{}
			for _, p := range providers {
				if p["slug"] == only {
					kept = append(kept, p)
				}
			}
			providers = kept
		}
		if cmd.Args["index"] == true {
			named := []map[string]any{}
			for _, p := range providers {
				named = append(named, map[string]any{"slug": p["slug"], "title": p["title"], "partial": true})
			}
			providers = named
		}
		f.answer(w, cmd, true, "", "", map[string]any{"providers": providers})
	case "settings.privacy":
		reports := append([]map[string]any{}, f.privacyReports...)
		forms := []map[string]any{}
		forms = append(forms, f.settingsForms...)
		f.commands = append(f.commands, cmd.Cmd)
		f.answer(w, cmd, true, "", "", map[string]any{"interface": "2.4", "reports": reports, "providers": forms})
	case "settings.set":
		f.managed = append(f.managed, cmd)
		values, _ := cmd.Args["values"].(map[string]any)
		if values["harden_file_editor"] == true && f.security != nil {
			f.security["file_editor"] = false
		}
		f.setHeaders(values)
		f.answer(w, cmd, true, "", "", map[string]any{"changed": []string{"harden_file_editor"}})
	case "theme.install", "theme.activate", "theme.delete":
		slug, _ := cmd.Args["slug"].(string)
		f.seq = append(f.seq, cmd.Cmd+" "+slug)
		_, installed := f.themes[slug]
		if cmd.Cmd == "theme.install" && cmd.Args["source"] == "repo" {
			// A theme of the repository: fetched and checked against the signature of a theme package.
			version, _ := cmd.Args["version"].(string)
			resp, err := http.Get(cmd.Args["download_url"].(string))
			if err != nil || resp.StatusCode != 200 {
				f.answer(w, cmd, false, "DOWNLOAD", "download failed", nil)
				return
			}
			data, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			sum := sha256.Sum256(data)
			shaHex := hex.EncodeToString(sum[:])
			if shaHex != cmd.Args["sha256"] || !keys.Verify(f.pkg.InstanceKey, protocol.ThemeManifest(slug, version, shaHex, int64(len(data))), cmd.Args["signature"].(string)) {
				f.answer(w, cmd, false, "SIGNATURE", "package signature invalid", nil)
				return
			}
			if _, leaked := cmd.Args["version_id"]; leaked || cmd.Args["activate"] == true {
				f.answer(w, cmd, false, "BAD", "unexpected argument", nil)
				return
			}
			if f.themes == nil {
				f.themes = map[string]string{}
			}
			f.themes[slug] = version
			if f.themeSource == nil {
				f.themeSource = map[string]string{}
			}
			f.themeSource[slug] = "repository"
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Version " + version + " installiert.", "report": f.report()})
			return
		}
		switch {
		case cmd.Cmd == "theme.install" && !installed:
			if f.themes == nil {
				f.themes = map[string]string{}
			}
			f.themes[slug] = "1.0"
			if cmd.Args["activate"] == true {
				f.activeTheme = slug
			}
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Version 1.0 installiert.", "report": f.report()})
		case cmd.Cmd == "theme.activate" && (installed || slug == "base"):
			f.activeTheme = slug
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Theme aktiviert.", "report": f.report()})
		case cmd.Cmd == "theme.delete" && installed && f.activeTheme != slug:
			delete(f.themes, slug)
			f.answer(w, cmd, true, "", "", map[string]any{"message": "Theme gelöscht.", "report": f.report()})
		default:
			f.answer(w, cmd, false, "FAILED", "Das geht mit diesem Theme nicht.", nil)
		}
	case "theme.update":
		before := f.report()
		f.themeUpdate = ""
		after := f.report()
		if f.staleResults {
			after = before
		}
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Theme aktualisiert.", "report": after})
	case "translations.update":
		f.translation = 0
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Übersetzungen aktualisiert.", "report": f.report()})
	case "core.update":
		f.wpVersion, f.coreUpdate = f.coreUpdate, ""
		f.answer(w, cmd, true, "", "", map[string]any{"message": "WordPress aktualisiert.", "refresh": true})
	case "login.token":
		f.loginTokens++
		f.managed = append(f.managed, cmd)
		f.answer(w, cmd, true, "", "", map[string]any{"token": "one-time-token"})
	case "plugin.update":
		// The site fetches the package where the plugin comes from; here only the result counts.
		slug := strings.Split(cmd.Args["file"].(string), "/")[0]
		if offer, ok := f.foreign[slug]; ok && offer != "" {
			f.plugins[slug], f.foreign[slug] = offer, ""
		}
		f.updated = append(f.updated, slug)
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Aktualisiert.", "report": f.report()})
	case "instances.caps":
		f.managed = append(f.managed, cmd)
		if f.role != "primary" {
			f.answer(w, cmd, false, "PRIMARY_ONLY", "Das darf auf dieser Seite nur die Hauptinstanz.", nil)
			return
		}
		for _, in := range f.instances {
			if in["id"] == int(cmd.Args["id"].(float64)) {
				in["capabilities"], in["locked"] = cmd.Args["capabilities"], cmd.Args["locked"]
				f.answer(w, cmd, true, "", "", map[string]any{"message": "Fähigkeiten festgelegt.", "report": f.report()})
				return
			}
		}
		f.answer(w, cmd, false, "MISSING", "Diese Verbindung gibt es auf der Seite nicht.", nil)
	case "instances.approve", "instances.remove":
		f.managed = append(f.managed, cmd)
		if f.role != "primary" {
			f.answer(w, cmd, false, "PRIMARY_ONLY", "Das darf auf dieser Seite nur die Hauptinstanz.", nil)
			return
		}
		id := int(cmd.Args["id"].(float64))
		kept := []map[string]any{}
		found := false
		for _, in := range f.instances {
			if in["id"] == id {
				found = true
				if cmd.Cmd == "instances.remove" {
					continue
				}
				in["approved"] = true
			}
			kept = append(kept, in)
		}
		if !found {
			f.answer(w, cmd, false, "MISSING", "Diese Verbindung gibt es auf der Seite nicht.", nil)
			return
		}
		f.instances = kept
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Erledigt.", "report": f.report()})
	case "caps.set":
		f.managed = append(f.managed, cmd)
		if f.capsLocked {
			f.answer(w, cmd, false, "LHC_LOCKED", "Die Fähigkeiten sind auf der Seite gesperrt und lassen sich nur dort ändern.", nil)
			return
		}
		f.caps = []string{}
		for _, c := range cmd.Args["capabilities"].([]any) {
			f.caps = append(f.caps, c.(string))
		}
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Fähigkeiten geändert.", "report": f.report()})
	case "content.list", "content.get", "content.save", "content.trash", "media.list", "media.update", "media.usage", "users.list", "users.create", "users.update", "users.delete", "users.reset", "users.logout":
		f.managed = append(f.managed, cmd)
		if cmd.Cmd == "users.create" && cmd.Args["login"] == "taken" {
			f.answer(w, cmd, false, "REJECTED", "Der Benutzername ist vergeben.", nil)
			return
		}
		f.answer(w, cmd, true, "", "", map[string]any{"message": "ok", "items": []map[string]any{{"id": 7, "title": "Start"}}, "total": 1})
	case "comments.list", "comments.get", "comments.authors", "comments.set", "comments.clear", "comments.save", "comments.reply":
		f.managed = append(f.managed, cmd)
		out := map[string]any{"items": []any{}, "total": 0, "done": 0, "failed": 0}
		if f.comments != nil {
			switch cmd.Cmd {
			case "comments.set":
				n := len(cmd.Args["ids"].([]any))
				f.comments["hold"] = f.comments["hold"].(int) - n
				out["done"] = n
			case "comments.clear":
				out["done"], f.comments["spam"] = f.comments["spam"], 0
			case "comments.reply":
				out["by"] = "Eva"
			}
			if cmd.Cmd != "comments.save" && cmd.Cmd != "comments.authors" {
				out["summary"] = f.comments
			}
		}
		f.answer(w, cmd, true, "", "", out)
	case "menus.list", "menus.get", "menus.save", "menus.delete", "menus.locations", "menus.search":
		f.managed = append(f.managed, cmd)
		f.answer(w, cmd, true, "", "", map[string]any{"message": "ok", "kind": "classic", "id": 4, "name": cmd.Args["name"], "items": []any{}, "hash": "m1"})
	case "roles.list", "roles.save", "roles.create", "roles.delete", "roles.cap_add", "roles.cap_remove":
		f.managed = append(f.managed, cmd)
		role, _ := cmd.Args["role"].(string)
		changes := map[string]any{"role": role}
		switch cmd.Cmd {
		case "roles.save":
			if role == "administrator" && len(cmd.Args["remove"].([]any)) > 0 {
				f.answer(w, cmd, false, "PROTECTED", "Die Rolle „Administrator“ behält alle ihre Rechte.", nil)
				return
			}
			changes["name_before"], changes["name_after"] = "Redakteur", cmd.Args["name"]
			changes["added"], changes["removed"] = cmd.Args["add"], cmd.Args["remove"]
		case "roles.create":
			changes["role"], changes["name_after"], changes["copy_from"], changes["added"] = cmd.Args["key"], cmd.Args["name"], cmd.Args["copy_from"], []string{"read", "edit_posts"}
		case "roles.delete":
			changes["name_before"], changes["removed"], changes["users"], changes["replacement"] = "Alt", []string{"read"}, 3, cmd.Args["replacement"]
		case "roles.cap_add", "roles.cap_remove":
			changes["cap"], changes["caps"], changes["roles"] = cmd.Args["cap"], cmd.Args["caps"], []string{"administrator", "editor"}
		}
		f.answer(w, cmd, true, "", "", map[string]any{"message": "ok", "changes": changes, "data": map[string]any{"roles": []any{}, "caps": []any{}, "groups": []any{}}})
	case "settings.action":
		f.managed = append(f.managed, cmd)
		if cmd.Args["field"] == "broken" {
			f.answer(w, cmd, false, "ACTION", "Der Abgleich ist fehlgeschlagen.", nil)
			return
		}
		out := map[string]any{"message": "3 Konten abgeglichen.", "action": cmd.Args["field"], "slug": cmd.Args["slug"], "fields": []any{}}
		if f.actionFile != nil {
			out["file"] = f.actionFile
		}
		f.answer(w, cmd, true, "", "", out)
	case "media.upload":
		f.managed = append(f.managed, cmd)
		resp, err := http.Get(cmd.Args["download_url"].(string))
		if err != nil || resp.StatusCode != 200 {
			f.answer(w, cmd, false, "DOWNLOAD", "download failed", nil)
			return
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != cmd.Args["sha256"] || float64(len(data)) != cmd.Args["size"] {
			f.answer(w, cmd, false, "SIGNATURE", "file changed", nil)
			return
		}
		f.mediaBytes = data
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Hochgeladen.", "id": 11})
	case "unpair":
		f.answer(w, cmd, true, "", "", map[string]any{})
	case "protect.set":
		f.answer(w, cmd, true, "", "", map[string]any{"message": "ok"})
	case "recovery.set":
		f.recovery = map[string]any{"hash": cmd.Args["hash"], "fp": cmd.Args["fp"], "used_at": 0, "used_by": ""}
		f.recoverySets++
		f.answer(w, cmd, true, "", "", map[string]any{"message": "stored"})
	case "uninstall":
		f.answer(w, cmd, true, "", "", map[string]any{"message": "entfernt", "steps": []string{"Benutzer", "Daten", "Plugin"}})
	case "staging.start", "staging.step", "staging.delete", "staging.publish":
		f.answer(w, cmd, true, "", "", f.stagingStep(cmd))
	case "security.share":
		f.sharedArgs = cmd.Args
		f.answer(w, cmd, true, "", "", map[string]any{"message": "Gespeichert."})
	default:
		f.answer(w, cmd, false, "UNKNOWN", "unknown command", nil)
	}
}

// stagingStep imitates the staging commands of connector 0.17: a copy needs three steps.
func (f *fakeSite) stagingStep(cmd protocol.Command) map[string]any {
	progress := func(status, message string) map[string]any {
		return map[string]any{"status": status, "percent": 50, "message": message}
	}
	switch cmd.Cmd {
	case "staging.start":
		if f.staging != nil {
			return progress("failed", "Es gibt bereits eine Staging-Kopie.")
		}
		f.stagingArgs = cmd.Args
		f.staging = map[string]any{"status": "building", "url": "http://site.test/" + fmt.Sprint(cmd.Args["name"]), "step": 0}
		return progress("building", "Datenbank")
	case "staging.delete":
		if f.staging == nil {
			return progress("none", "Keine Kopie.")
		}
		f.staging["status"] = "deleting"
		return progress("deleting", "Tabellen")
	case "staging.publish":
		if f.staging == nil || f.staging["status"] != "ready" {
			return progress("failed", "Es gibt keine fertige Staging-Kopie.")
		}
		f.stagingArgs = cmd.Args
		f.staging["status"], f.staging["step"] = "publishing", 0
		return progress("publishing", "Dateien")
	}
	f.stagingSteps++
	if f.staging == nil {
		return progress("none", "Keine Kopie.")
	}
	if f.staging["status"] == "deleting" {
		f.staging = nil
		return progress("none", "Keine Kopie.")
	}
	n := f.staging["step"].(int) + 1
	f.staging["step"] = n
	if f.staging["status"] == "publishing" {
		if n >= 2 {
			f.staging["status"], f.staging["published_scope"] = "ready", f.stagingArgs["scope"]
			return progress("ready", "Die Kopie wurde auf die Seite übertragen.")
		}
		return progress("publishing", "Datenbank")
	}
	if f.stagingFailAt > 0 && n >= f.stagingFailAt {
		f.staging["status"] = "failed"
		return progress("failed", "Die Datei x ließ sich nicht kopieren.")
	}
	if n >= 3 {
		f.staging["status"] = "ready"
		return progress("ready", "Staging-Kopie bereit")
	}
	return progress("building", fmt.Sprintf("Schritt %d", n))
}

// heartbeat sends a signed site message to Lighthouse.
func (f *fakeSite) heartbeat(nonce string, tamper bool) int {
	data, _ := json.Marshal(f.report())
	body, _ := json.Marshal(protocol.SiteMessage{V: 1, Site: f.pkg.Site, Type: "report", Iat: time.Now().Unix(), Nonce: nonce, Data: data})
	sig := f.sign(body)
	if tamper {
		body = bytes.Replace(body, []byte(`"6.8"`), []byte(`"9.9"`), 1)
	}
	req, _ := http.NewRequest("POST", f.pkg.URL+"/connector/v1/heartbeat", bytes.NewReader(body))
	req.Header.Set(protocol.SignatureHeader, sig)
	if f.via != "" {
		req.Header.Set("X-Forwarded-For", f.via)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == 200 && !keys.Verify(f.pkg.InstanceKey, raw, resp.Header.Get(protocol.SignatureHeader)) {
		f.t.Fatal("heartbeat answer is not signed")
	}
	return resp.StatusCode
}

// addSite registers a site in Lighthouse and pairs the fake connector with it.
func (h *harness) addSite(f *fakeSite, name string, groupID int64, channel string) string {
	h.t.Helper()
	var created struct {
		Site struct {
			ID string `json:"id"`
		} `json:"site"`
		PairingPackage string `json:"pairing_package"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": name, "url": f.srv.URL, "group_id": groupID, "channel": channel,
		"capabilities": []string{"updates", "plugins", "login"}}, &created)
	f.loadPackage(created.PairingPackage)
	if status, _ := f.pair(); status != 200 {
		h.t.Fatalf("pairing failed with status %d", status)
	}
	h.must("POST", "/api/sites/"+created.Site.ID+"/confirm", map[string]any{}, nil)
	return created.Site.ID
}

// ---- tests -------------------------------------------------------------------

func TestSetupSessionAndCSRF(t *testing.T) {
	h := newHarness(t)
	var state struct {
		Initialized bool `json:"initialized"`
	}
	h.must("GET", "/api/state", nil, &state)
	if state.Initialized {
		t.Fatal("fresh instance must not be initialised")
	}
	if status, _ := h.call("GET", "/api/sites", nil, nil); status != 401 {
		t.Fatalf("anonymous access must be rejected, got %d", status)
	}
	if status, _ := h.call("POST", "/api/setup", map[string]string{"base_url": h.srv.URL, "username": "admin", "password": "short"}, nil); status != 400 {
		t.Fatalf("weak password must be rejected, got %d", status)
	}
	h.setupAndLogin()
	if status, code := h.call("POST", "/api/setup", map[string]string{"base_url": h.srv.URL, "username": "evil", "password": "another-long-password"}, nil); status != 409 {
		t.Fatalf("second setup must be rejected, got %d %s", status, code)
	}

	// A browser on another site cannot change anything, with or without knowledge of the page.
	for _, headers := range []map[string]string{
		{"Sec-Fetch-Site": "cross-site"},
		{"Sec-Fetch-Site": "same-site"},
		{"Origin": "https://attacker.example"},
	} {
		req, _ := http.NewRequest("POST", h.srv.URL+"/api/groups", strings.NewReader(`{"name":"X"}`))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := h.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 403 || !strings.Contains(string(body), `"CSRF"`) {
			t.Fatalf("cross-site request %v must be rejected, got %d %s", headers, resp.StatusCode, body)
		}
	}
	var groups []struct{ Name string }
	h.must("GET", "/api/groups", nil, &groups)
	for _, g := range groups {
		if g.Name == "X" {
			t.Fatal("a rejected cross-site request created a group")
		}
	}
	// The page itself and its own origin pass.
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/groups", strings.NewReader(`{"name":"Crew"}`))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Origin", h.srv.URL)
	if resp, err := h.client.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("same-origin request must pass: %v %v", err, resp)
	}

	h.must("POST", "/api/logout", map[string]any{}, nil)
	if status, _ := h.call("GET", "/api/session", nil, nil); status != 401 {
		t.Fatal("session must end at logout")
	}
	if status, code := h.call("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong-password"}, nil); status != 401 || code != "LOGIN_FAILED" {
		t.Fatalf("wrong password must be rejected, got %d %s", status, code)
	}
	if status, _ := h.call("POST", "/api/login", map[string]string{"username": "nobody", "password": "wrong-password"}, nil); status != 401 {
		t.Fatal("unknown user must be rejected")
	}
	h.must("POST", "/api/login", map[string]string{"username": "ADMIN", "password": "a-long-test-password"}, nil)
}

func TestLoginRateLimit(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	limited := false
	for i := 0; i < 15; i++ {
		if status, _ := h.call("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong-password"}, nil); status == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("repeated failed logins must be rate limited")
	}
}

func TestPairingInventoryAndBackendLogin(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)

	var created struct {
		Site           store.Site `json:"site"`
		PairingPackage string     `json:"pairing_package"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Alpha", "url": f.srv.URL, "group_id": 1, "capabilities": []string{"updates", "plugins", "login"}}, &created)
	f.loadPackage(created.PairingPackage)
	if f.pkg.InstanceKey == "" || f.pkg.RecoveryKey == "" || f.pkg.Code == "" || f.pkg.URL != h.srv.URL {
		t.Fatalf("pairing package incomplete: %+v", f.pkg)
	}
	id := created.Site.ID

	// A wrong code must not pair, and must not burn the real code.
	good := f.pkg.Code
	f.pkg.Code = "wrong"
	if status, _ := f.pair(); status != 403 {
		t.Fatalf("wrong code accepted: %d", status)
	}
	f.pkg.Code = good
	status, fingerprint := f.pair()
	if status != 200 || fingerprint == "" {
		t.Fatalf("pairing failed: %d", status)
	}
	if status, _ := f.pair(); status != 403 {
		t.Fatal("a pairing code must work only once")
	}

	var detail struct {
		Site        store.Site         `json:"site"`
		Fingerprint string             `json:"fingerprint"`
		Plugins     []store.SitePlugin `json:"plugins"`
		Themes      []store.SiteTheme  `json:"themes"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.Status != "unconfirmed" || detail.Fingerprint != fingerprint {
		t.Fatalf("unexpected state after pairing: %s %s/%s", detail.Site.Status, detail.Fingerprint, fingerprint)
	}
	// No command may be sent before the administrator confirmed the fingerprint.
	if status, code := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil); status != 502 || code != "NOT_PAIRED" {
		t.Fatalf("command before confirmation: %d %s", status, code)
	}
	h.must("POST", "/api/sites/"+id+"/confirm", map[string]any{}, nil)
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.Status != "paired" || detail.Site.WPVersion != "6.8" || len(detail.Plugins) != 1 || len(detail.Themes) != 1 {
		t.Fatalf("inventory missing after confirmation: %+v", detail)
	}
	if detail.Site.UpdateCount != 1 {
		t.Fatalf("theme update not counted: %d", detail.Site.UpdateCount)
	}

	var login struct{ URL, Token string }
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{}, &login)
	if login.Token != "one-time-token" || login.URL != f.srv.URL+"/wp-json/lighthouse/v1/login" || f.lastActor != "admin" {
		t.Fatalf("backend login wrong: %+v actor=%s", login, f.lastActor)
	}

	// A site that answers with a wrong signature must not be trusted.
	f.breakSig = true
	if status, code := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil); status != 502 || code != "BAD_SIGNATURE" {
		t.Fatalf("bad signature accepted: %d %s", status, code)
	}
	f.breakSig = false

	// Heartbeat: signed, fresh nonce, no replay, no tampering.
	if status := f.heartbeat("n-1", false); status != 200 {
		t.Fatalf("heartbeat rejected: %d", status)
	}
	if status := f.heartbeat("n-1", false); status != 403 {
		t.Fatalf("replayed heartbeat accepted: %d", status)
	}
	if status := f.heartbeat("n-2", true); status != 403 {
		t.Fatalf("tampered heartbeat accepted: %d", status)
	}

	// Pausing stops every command.
	h.must("PUT", "/api/settings/paused", map[string]bool{"paused": true}, nil)
	if status, code := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil); status != 502 || code != "PAUSED" {
		t.Fatalf("command sent while paused: %d %s", status, code)
	}
	h.must("PUT", "/api/settings/paused", map[string]bool{"paused": false}, nil)

	h.must("DELETE", "/api/sites/"+id, nil, nil)
	if status, _ := h.call("GET", "/api/sites/"+id, nil, nil); status != 404 {
		t.Fatal("site still present after deletion")
	}
}

func TestPairingRejectsForeignEndpoint(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	var created struct {
		PairingPackage string `json:"pairing_package"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Alpha", "url": "http://other-host.example", "group_id": 1}, &created)
	f.loadPackage(created.PairingPackage)
	if status, _ := f.pair(); status != 403 {
		t.Fatalf("endpoint on a different host must be rejected, got %d", status)
	}
}

func TestRepositoryChannelsAndDistribution(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	testSite, stableSite := newFakeSite(t), newFakeSite(t)
	testID := h.addSite(testSite, "Test site", 1, "test")
	stableID := h.addSite(stableSite, "Stable site", 1, "stable")

	res := h.upload(map[string][]byte{"tool-1.0.0.zip": pluginZip("tool", "1.0.0", "a"), "broken.zip": []byte("nope")}, false)
	var ok, failed int
	var versionID, pluginID int64
	for _, r := range res {
		if r.OK {
			ok++
			versionID, pluginID = r.VersionID, r.PluginID
			if !r.NewPlugin || r.Slug != "tool" {
				t.Fatalf("unexpected upload result: %+v", r)
			}
		} else {
			failed++
		}
	}
	if ok != 1 || failed != 1 {
		t.Fatalf("upload results wrong: %+v", res)
	}
	if r := h.upload(map[string][]byte{"again.zip": pluginZip("tool", "1.0.0", "a")}, false)[0]; !r.OK || !strings.Contains(r.Message, "bereits vorhanden") {
		t.Fatalf("identical upload: %+v", r)
	}
	if r := h.upload(map[string][]byte{"changed.zip": pluginZip("tool", "1.0.0", "b")}, false)[0]; r.OK || !r.Conflict {
		t.Fatalf("changed content without replace must conflict: %+v", r)
	}
	if r := h.upload(map[string][]byte{"changed.zip": pluginZip("tool", "1.0.0", "b")}, true)[0]; !r.OK {
		t.Fatalf("replace of unreleased version failed: %+v", r)
	}

	// Unreleased versions only reach the test channel.
	var job struct {
		ID      int64    `json:"id"`
		Skipped []string `json:"skipped"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{testID, stableID}, "version_id": versionID, "activate": true}, &job)
	if len(job.Skipped) != 1 || !strings.Contains(job.Skipped[0], "Stable site") {
		t.Fatalf("stable site must be skipped: %+v", job.Skipped)
	}
	done := h.waitJob(job.ID)
	if done.OK != 1 || done.Failed != 0 {
		t.Fatalf("job result: %+v", done)
	}
	if testSite.plugins["tool"] != "1.0.0" || !testSite.active["tool"] || stableSite.plugins["tool"] != "" {
		t.Fatalf("distribution wrong: test=%v stable=%v", testSite.plugins, stableSite.plugins)
	}

	// Releasing requires a fresh authentication.
	h.must("POST", fmt.Sprintf("/api/repo/versions/%d/release", versionID), map[string]any{}, nil)
	if r := h.upload(map[string][]byte{"changed.zip": pluginZip("tool", "1.0.0", "c")}, true)[0]; r.OK {
		t.Fatalf("released version must be immutable: %+v", r)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{stableID}, "slug": "tool"}, &job)
	if h.waitJob(job.ID).OK != 1 || stableSite.plugins["tool"] != "1.0.0" {
		t.Fatal("released version not installed on stable site")
	}

	// A newer upload shows up as an update, on the test channel first.
	h.upload(map[string][]byte{"tool-1.1.0.zip": pluginZip("tool", "1.1.0", "a")}, false)
	var sites []store.Site
	h.must("GET", "/api/sites", nil, &sites)
	counts := map[string]int{}
	for _, s := range sites {
		counts[s.ID] = s.UpdateCount
	}
	if counts[testID] != 2 || counts[stableID] != 1 { // one theme update each, plus the plugin on the test site
		t.Fatalf("update counters wrong: %+v", counts)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{testID, stableID}}, &job)
	h.waitJob(job.ID)
	if testSite.plugins["tool"] != "1.1.0" || stableSite.plugins["tool"] != "1.0.0" {
		t.Fatalf("update.all crossed channels: test=%v stable=%v", testSite.plugins, stableSite.plugins)
	}

	// The plugin view lists where the plugin is installed.
	var detail struct {
		Versions []store.PluginVersion `json:"versions"`
		Installs []map[string]any      `json:"installs"`
	}
	h.must("GET", fmt.Sprintf("/api/repo/plugins/%d", pluginID), nil, &detail)
	if len(detail.Versions) != 2 || detail.Versions[0].Version != "1.1.0" || len(detail.Installs) != 2 {
		t.Fatalf("plugin detail wrong: %+v", detail)
	}

	// The download token of a package cannot be guessed and old ones do not work.
	resp, _ := http.Get(h.srv.URL + "/connector/v1/download/guess")
	if resp.StatusCode != 404 {
		t.Fatalf("download without valid token: %d", resp.StatusCode)
	}
	resp.Body.Close()

	// A failing site is reported per item and can be retried.
	stableSite.srv.Close()
	h.must("POST", fmt.Sprintf("/api/repo/versions/%d/release", detail.Versions[0].ID), map[string]any{}, nil)
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{stableID}, "slug": "tool"}, &job)
	if failedJob := h.waitJob(job.ID); failedJob.Failed != 1 || failedJob.Items[0].Message == "" {
		t.Fatalf("unreachable site must fail the item: %+v", failedJob)
	}
	h.must("GET", "/api/sites", nil, &sites)
	for _, s := range sites {
		if s.ID == stableID && s.LastError == "" {
			t.Fatal("communication error not recorded on the site")
		}
	}
}

func TestCoreThemeTranslationUpdatesAndOverview(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.coreUpdate, f.translation = "6.9", 2
	f.security = map[string]bool{"https": false, "xmlrpc": true, "file_editor": true, "app_passwords": false}
	id := h.addSite(f, "Alpha", 1, "stable")

	var detail struct {
		Site store.Site `json:"site"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.CoreUpdate != "6.9" || detail.Site.Translations != 2 || detail.Site.UpdateCount != 2 {
		t.Fatalf("report facts not stored: %+v", detail.Site)
	}
	if keys := h.findingKeys(id); keys != "no_https,updates_pending,file_editor,xmlrpc" || detail.Site.SecurityFindings != 4 {
		t.Fatalf("findings wrong: %s (%d)", keys, detail.Site.SecurityFindings)
	}

	// "All updates" covers themes and translations but never WordPress itself.
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "update.all", "site_ids": []string{id}}, &job)
	done := h.waitJob(job.ID)
	if done.OK != 2 || f.themeUpdate != "" || f.translation != 0 || f.wpVersion != "6.8" {
		t.Fatalf("update.all wrong: job=%+v theme=%q translations=%d wp=%s", done, f.themeUpdate, f.translation, f.wpVersion)
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "core.update", "site_ids": []string{id}}, &job)
	if h.waitJob(job.ID).OK != 1 || f.wpVersion != "6.9" {
		t.Fatal("core update not executed")
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.WPVersion != "6.9" || detail.Site.CoreUpdate != "" || detail.Site.UpdateCount != 0 {
		t.Fatalf("inventory not refreshed after the core update: %+v", detail.Site)
	}
	if status, _ := h.call("POST", "/api/jobs", map[string]any{"action": "core.update", "site_ids": []string{id}}, nil); status != 400 {
		t.Fatalf("core update without an offer must not be planned: %d", status)
	}

	var matrix []struct {
		Slug     string   `json:"slug"`
		Sites    int      `json:"sites"`
		Versions []string `json:"versions"`
	}
	h.must("GET", "/api/plugins", nil, &matrix)
	if len(matrix) != 1 || matrix[0].Slug != "hello" || matrix[0].Sites != 1 || matrix[0].Versions[0] != "1.0" {
		t.Fatalf("plugin overview wrong: %+v", matrix)
	}

	// Store: results come from the directory adapter; accounts below the manage level may not browse it.
	dir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"info":{"page":1,"pages":1,"results":1},"plugins":[{"name":"Example","slug":"example","version":"1.0"}]}`))
	}))
	defer dir.Close()
	h.app.WPOrg = wporg.New(dir.URL + "/")
	var found struct {
		Plugins []struct {
			Slug string `json:"slug"`
		} `json:"plugins"`
	}
	h.must("GET", "/api/store/search?q=example", nil, &found)
	if len(found.Plugins) != 1 || found.Plugins[0].Slug != "example" {
		t.Fatalf("store search wrong: %+v", found)
	}
	g1 := int64(1)
	op := h.asOIDCUser("updater", auth.ComputeGrants(auth.Names("ops"), []store.RoleMapping{{ClaimValue: "ops", Right: "update", GroupID: &g1}}))
	if status, _ := op.call("GET", "/api/store/search?q=example", nil, nil); status != 403 {
		t.Fatalf("store must need the manage level, got %d", status)
	}
	if status, _ := op.call("POST", "/api/jobs", map[string]any{"action": "core.update", "site_ids": []string{id}}, nil); status != 403 && status != 400 {
		t.Fatalf("core update must need the manage level, got %d", status)
	}
}

func TestKeyRotationWithRecoveryKey(t *testing.T) {
	h := newHarness(t)
	recovery := h.setupAndLogin()
	f := newFakeSite(t)
	id := h.addSite(f, "Alpha", 1, "stable")
	up := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "a")}, false)[0]
	h.must("POST", fmt.Sprintf("/api/repo/versions/%d/release", up.VersionID), map[string]any{}, nil)
	oldKey := f.pkg.InstanceKey

	// A wrong recovery key must change nothing.
	wrong, _, _ := keys.NewRecoveryKey()
	if status, _ := h.call("POST", "/api/settings/rekey", map[string]any{"recovery_key": wrong, "rotate": true}, nil); status != 400 {
		t.Fatalf("foreign recovery key accepted: %d", status)
	}
	if h.app.Keys.PublicKey() != oldKey {
		t.Fatal("instance key rotated although the recovery key was wrong")
	}

	var res struct {
		Results []app.RekeyResult `json:"results"`
	}
	h.must("POST", "/api/settings/rekey", map[string]any{"recovery_key": recovery, "rotate": true}, &res)
	if len(res.Results) != 1 || !res.Results[0].OK {
		t.Fatalf("rekey failed: %+v", res.Results)
	}
	newKey := h.app.Keys.PublicKey()
	if newKey == oldKey || f.pkg.InstanceKey != newKey {
		t.Fatalf("site was not moved to the new key")
	}
	// Commands and packages work with the new key.
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "slug": "tool"}, &job)
	if done := h.waitJob(job.ID); done.OK != 1 || f.plugins["tool"] != "1.0.0" {
		t.Fatalf("package signed with the old key was not signed again: %+v", done)
	}
	// The recovery key never ends up in the log.
	entries, _, _ := h.app.Store.AuditEntries("", 500, 0)
	for _, e := range entries {
		if strings.Contains(e.Detail, recovery) {
			t.Fatal("recovery key leaked into the log")
		}
	}
}

func TestStepUpForSensitiveActions(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	r := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "a")}, false)[0]

	// Replace the session by one whose last authentication is old.
	user, _ := h.app.Store.LocalUserByName("admin")
	h.useSession(h.injectSession(user.ID, auth.AdminGrants(), time.Now().Unix()-3600, nil))

	path := fmt.Sprintf("/api/repo/versions/%d/release", r.VersionID)
	if status, code := h.call("POST", path, map[string]any{}, nil); status != 403 || code != "STEPUP_REQUIRED" {
		t.Fatalf("release without fresh authentication: %d %s", status, code)
	}
	if status, _ := h.call("POST", "/api/stepup", map[string]string{"password": "wrong"}, nil); status != 401 {
		t.Fatal("step-up with wrong password accepted")
	}
	h.must("POST", "/api/stepup", map[string]string{"password": "a-long-test-password"}, nil)
	h.must("POST", path, map[string]any{}, nil)
}

func TestPermissionsOfMappedAccounts(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	var g struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/groups", map[string]string{"name": "Private"}, &g)
	crewSite, privateSite := newFakeSite(t), newFakeSite(t)
	crewID := h.addSite(crewSite, "Crew site", 1, "stable")
	privateID := h.addSite(privateSite, "Private site", g.ID, "stable")
	h.must("POST", "/api/mappings", map[string]any{"claim_value": "crew-ops", "right": "update", "group_id": 1}, nil)

	// Sign in an account whose token carried "crew-ops" (the grants are computed like in the callback).
	mappings, _ := h.app.Store.RoleMappings()
	grants := auth.ComputeGrants(auth.Names("crew-ops"), mappings)
	op := h.asOIDCUser("operator", grants)

	var sites []store.Site
	op.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 1 || sites[0].ID != crewID {
		t.Fatalf("operator must only see the crew site: %+v", sites)
	}
	if status, _ := op.call("GET", "/api/sites/"+privateID, nil, nil); status != 404 {
		t.Fatalf("foreign site must be invisible, got %d", status)
	}
	for _, probe := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/sites", map[string]any{"name": "x", "url": "http://x.example", "group_id": 1}},
		{"DELETE", "/api/sites/" + crewID, nil},
		{"GET", "/api/settings", nil},
		{"GET", "/api/audit", nil},
		{"GET", "/api/users", nil},
		{"POST", "/api/mappings", map[string]any{"claim_value": "crew-ops", "right": "sysadmin"}},
		{"POST", "/api/sites/" + crewID + "/login", map[string]any{}},
		{"PUT", "/api/settings/paused", map[string]bool{"paused": true}},
	} {
		if status, _ := op.call(probe.method, probe.path, probe.body, nil); status != 403 {
			t.Errorf("%s %s must be forbidden for an operator, got %d", probe.method, probe.path, status)
		}
	}
	// Update level does not allow removing or installing plugins.
	if status, _ := op.call("POST", "/api/jobs", map[string]any{"action": "plugin.deactivate", "site_ids": []string{crewID}, "file": "hello/hello.php"}, nil); status != 403 {
		t.Fatalf("operator must not deactivate plugins, got %d", status)
	}
	if status, _ := op.call("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{privateID}}, nil); status != 403 && status != 400 {
		t.Fatalf("operator must not act on a foreign site, got %d", status)
	}
	var job struct {
		ID int64 `json:"id"`
	}
	op.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{crewID}}, &job)

	// An account without any mapping has no access at all.
	nobody := h.asOIDCUser("nobody", auth.ComputeGrants(auth.Names("something-else"), mappings))
	var sess struct {
		HasAccess bool `json:"has_access"`
	}
	nobody.must("GET", "/api/session", nil, &sess)
	if sess.HasAccess {
		t.Fatal("unmapped account must have no access")
	}
	nobody.must("GET", "/api/sites", nil, &sites)
	if len(sites) != 0 {
		t.Fatal("unmapped account sees sites")
	}
	if status, _ := nobody.call("GET", "/api/repo/plugins", nil, nil); status != 403 {
		t.Fatalf("unmapped account reads the repository: %d", status)
	}

	// A blocked account loses its session immediately.
	users, _ := h.app.Store.Users()
	for _, u := range users {
		if u.Username == "operator" {
			h.must("PATCH", fmt.Sprintf("/api/users/%d", u.ID), map[string]bool{"disabled": true}, nil)
		}
	}
	if status, _ := op.call("GET", "/api/sites", nil, nil); status != 401 {
		t.Fatalf("blocked account still has a session: %d", status)
	}
}

// asOIDCUser returns a harness that is signed in as a centrally managed account with the given grants.
func (h *harness) asOIDCUser(name string, grants auth.Grants) *harness {
	h.t.Helper()
	user, err := h.app.Store.UpsertOIDCUser("https://idp.example|"+name, name, name, name+"@example.com")
	if err != nil {
		h.t.Fatal(err)
	}
	other := &harness{t: h.t, app: h.app, srv: h.srv}
	other.useSession(h.injectSession(user.ID, grants, time.Now().Unix(), nil))
	return other
}

func TestSecurityHeadersAndHealth(t *testing.T) {
	h := newHarness(t)
	resp, err := http.Get(h.srv.URL + "/healthz")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health check failed: %v", err)
	}
	for _, header := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if resp.Header.Get(header) == "" {
			t.Errorf("missing header %s", header)
		}
	}
	resp.Body.Close()
	if status, _ := h.call("GET", "/api/does-not-exist", nil, nil); status != 404 {
		t.Fatalf("unknown API path: %d", status)
	}
}

// setHeaders switches on the security headers named in values like the connector 0.36 does:
// they arrive through the .htaccess, or with noHeaders not at all. Called with f.mu held.
func (f *fakeSite) setHeaders(values map[string]any) {
	names := map[string][2]string{"hsts": {"Strict-Transport-Security", "max-age=31536000"}, "nosniff": {"X-Content-Type-Options", "nosniff"},
		"frame": {"X-Frame-Options", "SAMEORIGIN"}, "referrer": {"Referrer-Policy", "strict-origin-when-cross-origin"}, "permissions": {"Permissions-Policy", "camera=()"}}
	if f.headers == nil {
		return
	}
	on, _ := f.headers["on"].(map[string]any)
	sources, _ := f.headers["sources"].(map[string]any)
	for key, h := range names {
		if values["headers_"+key] != true {
			continue
		}
		on[key] = true
		if f.noHeaders {
			sources[key] = "missing"
			continue
		}
		sources[key] = "htaccess"
		if f.frontHeaders == nil {
			f.frontHeaders = map[string]string{}
		}
		f.frontHeaders[h[0]] = h[1]
	}
}

// lastCommand is the last command of the kinds the fake site records by name.
func (f *fakeSite) lastCommand() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) == 0 {
		return ""
	}
	return f.commands[len(f.commands)-1]
}
