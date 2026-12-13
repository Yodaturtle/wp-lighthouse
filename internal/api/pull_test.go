package api_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// pullSite drives a fakeSite in pull mode: it asks Lighthouse for work, runs the commands
// through the same handler that answers pushed commands and sends the signed results back.
type pullSite struct {
	*fakeSite
	pushes atomic.Int32
}

func newPullSite(t *testing.T) *pullSite {
	p := &pullSite{fakeSite: newFakeSite(t)}
	p.mu.Lock()
	p.onRequest = func(r *http.Request) {
		// Commands fetched in pull mode reach the handler directly with the address of httptest.NewRequest.
		if strings.HasSuffix(r.URL.Path, "/command") && !strings.HasPrefix(r.RemoteAddr, "192.0.2.1") {
			p.pushes.Add(1)
		}
	}
	p.mu.Unlock()
	return p
}

// message sends a signed site message and returns the status and the verified answer.
func (p *pullSite) message(route, typ string, data any) (int, map[string]any) {
	p.t.Helper()
	raw, _ := json.Marshal(data)
	body, _ := json.Marshal(protocol.SiteMessage{V: 1, Site: p.pkg.Site, Type: typ, Iat: time.Now().Unix(), Nonce: keys.RandomToken(8), Data: raw})
	return p.post(route, body, p.sign(body))
}

func (p *pullSite) post(route string, body []byte, sig string) (int, map[string]any) {
	p.t.Helper()
	req, _ := http.NewRequest("POST", p.pkg.URL+"/connector/v1/"+route, bytes.NewReader(body))
	req.Header.Set(protocol.SignatureHeader, sig)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		p.t.Fatal(err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		return resp.StatusCode, nil
	}
	if !keys.Verify(p.pkg.InstanceKey, answer, resp.Header.Get(protocol.SignatureHeader)) {
		p.t.Fatalf("answer of %s is not signed by the instance key", route)
	}
	var out map[string]any
	json.Unmarshal(answer, &out)
	return 200, out
}

// run polls once and executes commands until Lighthouse has nothing more. It returns the commands seen.
func (p *pullSite) run() []string {
	p.t.Helper()
	status, answer := p.message("poll", "poll", map[string]any{"mode": "pull"})
	if status != 200 {
		p.t.Fatalf("poll failed with status %d", status)
	}
	return p.drain(answer)
}

// drain executes the command of an answer and those handed out after it.
func (p *pullSite) drain(answer map[string]any) []string {
	p.t.Helper()
	var seen []string
	var status int
	for i := 0; i < 20; i++ {
		cmd, _ := answer["command"].(map[string]any)
		if cmd == nil {
			return seen
		}
		body, sig := cmd["body"].(string), cmd["signature"].(string)
		var c protocol.Command
		json.Unmarshal([]byte(body), &c)
		seen = append(seen, c.Cmd)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/wp-json/lighthouse/v1/command", strings.NewReader(body))
		req.Header.Set(protocol.SignatureHeader, sig)
		p.fakeSite.handle(rec, req)
		if rec.Code != 200 {
			p.t.Fatalf("command %s was rejected by the site: %d", c.Cmd, rec.Code)
		}
		status, answer = p.post("result", rec.Body.Bytes(), rec.Header().Get(protocol.SignatureHeader))
		if status != 200 {
			p.t.Fatalf("result was rejected: %d", status)
		}
	}
	p.t.Fatal("too many commands")
	return nil
}

func TestPullMode(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.app.PullWait = 3 * time.Second
	p := newPullSite(t)
	p.caps = append(p.caps, "settings")

	// The pairing package tells the connector to poll.
	var created struct {
		Site struct {
			ID string `json:"id"`
		} `json:"site"`
		PairingPackage string `json:"pairing_package"`
	}
	h.must("POST", "/api/sites", map[string]any{"name": "Polling site", "url": p.srv.URL, "group_id": 1, "channel": "test", "mode": "pull",
		"capabilities": []string{"updates", "plugins", "login"}}, &created)
	id := created.Site.ID
	p.loadPackage(created.PairingPackage)
	if p.pkg.Mode != "pull" {
		t.Fatalf("pairing package mode = %q", p.pkg.Mode)
	}
	if status, _ := p.pair(); status != 200 {
		t.Fatal("pairing failed")
	}
	if cmds := p.run(); len(cmds) != 0 {
		t.Fatalf("an unconfirmed site got commands: %v", cmds)
	}
	h.must("POST", "/api/sites/"+id+"/confirm", map[string]any{}, nil)
	if cmds := p.run(); len(cmds) != 1 || cmds[0] != "report" {
		t.Fatalf("after the confirmation the site should fetch its inventory, got %v", cmds)
	}
	var detail struct {
		Site store.Site `json:"site"`
	}
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.WPVersion != "6.8" || detail.Site.Mode != "pull" || detail.Site.LastPollAt == 0 {
		t.Fatalf("inventory or poll not stored: %+v", detail.Site)
	}

	// A job waits for the next poll instead of being pushed.
	results := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": results[0].VersionID, "activate": true}, &job)
	time.Sleep(500 * time.Millisecond)
	var open store.Job
	h.must("GET", "/api/jobs/"+itoa(job.ID), nil, &open)
	if open.Open != 2 || open.Total != 1 {
		t.Fatalf("the job should wait for the site with the installation and the closing inventory, open=%d total=%d", open.Open, open.Total)
	}
	if cmds := p.run(); len(cmds) != 2 || cmds[0] != "plugin.install" || cmds[1] != "report" {
		t.Fatalf("expected the installation and the closing inventory, got %v", cmds)
	}
	done := h.waitJob(job.ID)
	if done.OK != 1 || p.plugins["tool"] != "1.0.0" {
		t.Fatalf("installation in pull mode failed: %+v", done.Items)
	}

	// Session poll: while somebody works on the site, a poll that offers to wait gets its
	// answer as soon as there is work, and learns how long the session lasts.
	go func() {
		time.Sleep(600 * time.Millisecond)
		h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{id}}, nil)
	}()
	started := time.Now()
	status, held := p.message("poll", "poll", map[string]any{"mode": "pull", "wait": 20})
	took := time.Since(started)
	session, _ := held["session"].(float64)
	if status != 200 || held["command"] == nil || took < 500*time.Millisecond || took > 5*time.Second || session < 200 {
		t.Fatalf("session poll: %d after %s, session %v, command %v", status, took, held["session"], held["command"] != nil)
	}
	if cmds := p.drain(held); len(cmds) != 1 || cmds[0] != "report" {
		t.Fatalf("the work of the session poll should run, got %v", cmds)
	}
	// Without work the poll waits the time it offered and returns empty, still in the session.
	started = time.Now()
	_, held = p.message("poll", "poll", map[string]any{"mode": "pull", "wait": 1})
	if took := time.Since(started); held["command"] != nil || took < 900*time.Millisecond || took > 4*time.Second || held["session"] == nil {
		t.Fatalf("empty session poll: after %s %v", took, held)
	}

	// An interactive request waits for the poll.
	errc := make(chan error, 1)
	var refreshed map[string]any
	go func() {
		status, code := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, &refreshed)
		if status != 200 {
			errc <- &app.Error{Code: code}
			return
		}
		errc <- nil
	}()
	time.Sleep(300 * time.Millisecond)
	if cmds := p.run(); len(cmds) != 1 || cmds[0] != "report" {
		t.Fatalf("expected an inventory request, got %v", cmds)
	}
	if err := <-errc; err != nil || refreshed["queued"] == true {
		t.Fatalf("refresh did not complete: %v %v", err, refreshed)
	}
	// Without a poll the request ends with a note and the inventory stays queued.
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, &refreshed)
	if refreshed["queued"] != true {
		t.Fatalf("refresh without poll should be queued: %v", refreshed)
	}
	if cmds := p.run(); len(cmds) != 1 || cmds[0] != "report" {
		t.Fatalf("the queued inventory request should be fetched later, got %v", cmds)
	}
	// A command that changes something is withdrawn when the site does not fetch it in time.
	status, code := h.call("GET", "/api/sites/"+id+"/settings", nil, nil)
	if status == 200 || code != "NOT_FETCHED" {
		t.Fatalf("settings without poll: %d %s", status, code)
	}
	if cmds := p.run(); len(cmds) != 0 {
		t.Fatalf("a withdrawn command was still handed out: %v", cmds)
	}

	// Saving a change does not wait for the site: it goes into a job the site fetches with its next poll.
	started = time.Now()
	var queued struct {
		Queued  bool   `json:"queued"`
		Job     int64  `json:"job"`
		Message string `json:"message"`
	}
	h.must("PUT", "/api/sites/"+id+"/settings/lh-demo", map[string]any{"values": map[string]any{"title": "Neu"}, "base_hash": "x"}, &queued)
	if !queued.Queued || queued.Job == 0 || time.Since(started) > time.Second || !strings.Contains(queued.Message, "nächsten Abruf") {
		t.Fatalf("change in pull mode: %+v after %s", queued, time.Since(started))
	}
	if cmds := p.run(); len(cmds) != 2 || cmds[0] != "settings.set" || cmds[1] != "report" {
		t.Fatalf("the change and a closing inventory should be fetched, got %v", cmds)
	}
	if done := h.waitJob(queued.Job); len(done.Items) != 2 || done.Items[0].Status != "ok" || done.Items[1].Status != "ok" {
		t.Fatalf("queued change: %+v", done.Items)
	}

	// The privacy reports of a site in pull mode are read with its next poll, as a job or by
	// the daily round.
	p.settingsForms = []map[string]any{{"slug": "demo-privacy", "title": "Demo Privacy", "hash": "hp",
		"tabs":   []any{map[string]any{"key": "privacy", "label": "DSGVO"}},
		"fields": []any{map[string]any{"key": "p_persons", "label": "Betroffene", "type": "info", "tab": "privacy", "section": "Konten", "value": "Kunden"}}}}
	var pj struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "privacyreports.fetch", "site_ids": []string{id}}, &pj)
	if cmds := p.run(); len(cmds) != 1 || cmds[0] != "settings.list" {
		t.Fatalf("the privacy reports should be read with the poll, got %v", cmds)
	}
	if done := h.waitJob(pj.ID); len(done.Items) != 1 || done.Items[0].Status != "ok" {
		t.Fatalf("privacy job in pull mode: %+v", done.Items)
	}
	if r, ok := h.app.Store.PrivacyReport(id, "demo-privacy"); !ok || r.Title != "Demo Privacy" {
		t.Fatalf("privacy report of a site in pull mode: %+v", r)
	}
	later := time.Now().Add(25 * time.Hour)
	h.app.RefreshPrivacyDue(later)
	if f, _ := h.app.Store.PrivacyFetches(); f[id].Error != "@privacy.waiting_for_poll" {
		t.Fatalf("daily round should queue the request: %+v", f[id])
	}
	h.app.RefreshPrivacyDue(later)
	if cmds := p.run(); len(cmds) != 1 || cmds[0] != "settings.list" {
		t.Fatalf("the daily request should be fetched once, got %v", cmds)
	}
	if f, _ := h.app.Store.PrivacyFetches(); f[id].Error != "" || f[id].OKAt == 0 {
		t.Fatalf("daily request in pull mode: %+v", f[id])
	}

	// The backend hand-over is a ticket signed by Lighthouse, without asking the site.
	var login struct {
		URL    string            `json:"url"`
		Fields map[string]string `json:"fields"`
	}
	h.must("POST", "/api/sites/"+id+"/login", map[string]any{}, &login)
	var ticket protocol.Command
	json.Unmarshal([]byte(login.Fields["ticket"]), &ticket)
	if !keys.Verify(p.pkg.InstanceKey, []byte(login.Fields["ticket"]), login.Fields["signature"]) || ticket.Cmd != "login" || ticket.Site != id ||
		ticket.Exp-ticket.Iat > 120 || !strings.HasSuffix(login.URL, "/login") {
		t.Fatalf("invalid login ticket: %+v %s", ticket, login.URL)
	}

	// Answers to unknown commands are accepted and ignored; forged answers are not.
	fake, _ := json.Marshal(protocol.Response{V: 1, Site: id, Nonce: "unknown", OK: true, Time: time.Now().Unix()})
	if status, _ := p.post("result", fake, p.sign(fake)); status != 200 {
		t.Fatalf("unknown answer: %d", status)
	}
	if status, _ := p.post("result", fake, p.sign([]byte("x"))); status != 403 {
		t.Fatalf("forged answer: %d", status)
	}

	// The site counts as reachable as long as it polls.
	h.app.CheckDueSites(time.Now())
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.HTTPState != "up" {
		t.Fatalf("polling site should be up: %+v", detail.Site.HTTPState)
	}
	h.app.CheckDueSites(time.Now().Add(time.Hour))
	h.must("GET", "/api/sites/"+id, nil, &detail)
	if detail.Site.HTTPState != "down" || !strings.HasPrefix(detail.Site.HTTPError, "Kein Abruf seit") {
		t.Fatalf("a site that stopped polling should be down: %s %s", detail.Site.HTTPState, detail.Site.HTTPError)
	}

	if n := p.pushes.Load(); n != 0 {
		t.Fatalf("Lighthouse pushed %d commands to a site in pull mode", n)
	}

	// Switching back to push mode: the site learns it with its next poll.
	var saved map[string]any
	h.must("PATCH", "/api/sites/"+id, map[string]any{"mode": "push"}, &saved)
	if !strings.Contains(saved["message"].(string), "nächsten Abruf") {
		t.Fatalf("unexpected note: %v", saved)
	}
	_, answer := p.message("poll", "poll", map[string]any{"mode": "pull"})
	if answer["mode"] != "push" || answer["command"] != nil {
		t.Fatalf("poll after the switch: %v", answer)
	}
	p.mu.Lock()
	p.connector = "0.1.0"
	p.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if p.pushes.Load() == 0 {
		t.Fatal("in push mode the inventory should be pushed")
	}

	// Switching to pull mode needs a connector that knows it.
	status, code = h.call("PATCH", "/api/sites/"+id, map[string]any{"mode": "pull"}, nil)
	if status != 400 || code != "INVALID" {
		t.Fatalf("switch with an old connector: %d %s", status, code)
	}
}

func TestCatalogForPluginList(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := newPullSite(t)
	h.addSite(p.fakeSite, "Seite", 1, "stable")
	results := h.upload(map[string][]byte{"hello.zip": pluginZip("hello", "2.0.0", "")}, false)

	installed := map[string]any{"plugins": []map[string]string{{"file": "hello/hello.php", "slug": "hello", "version": "1.0"}, {"file": "other/other.php", "slug": "other", "version": "1.0"}}}
	status, answer := p.message("catalog", "catalog", installed)
	if status != 200 {
		t.Fatalf("catalog: %d", status)
	}
	if list, _ := answer["plugins"].([]any); len(list) != 0 {
		t.Fatalf("a stable site must not see an unreleased version: %v", list)
	}
	stamp := answer["stamp"]
	status, _ = p.message("package", "package", map[string]string{"slug": "hello", "version": "2.0.0"})
	if status != 409 {
		t.Fatalf("unreleased package for a stable site: %d", status)
	}

	h.must("POST", "/api/repo/versions/"+itoa(results[0].VersionID)+"/release", map[string]any{}, nil)
	_, answer = p.message("catalog", "catalog", installed)
	list, _ := answer["plugins"].([]any)
	if len(list) != 1 || answer["stamp"] == stamp {
		t.Fatalf("catalog after the release: %v", answer)
	}
	entry := list[0].(map[string]any)
	if entry["file"] != "hello/hello.php" || entry["version"] != "2.0.0" {
		t.Fatalf("catalog entry: %v", entry)
	}

	status, pkg := p.message("package", "package", map[string]string{"slug": "hello", "version": "2.0.0"})
	if status != 200 {
		t.Fatalf("package: %d", status)
	}
	resp, err := http.Get(pkg["download_url"].(string))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("download: %v", err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != pkg["sha256"] || !keys.Verify(p.pkg.InstanceKey, protocol.PackageManifest("hello", "2.0.0", pkg["sha256"].(string), int64(len(data))), pkg["signature"].(string)) {
		t.Fatal("package signature invalid")
	}
	// A plugin that is not installed cannot be fetched this way.
	tool := h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(tool[0].VersionID)+"/release", map[string]any{}, nil)
	// The site asks for updates this way; it is no way to install something new.
	if status, _ := p.message("package", "package", map[string]string{"slug": "tool", "version": "1.0.0"}); status != 409 {
		t.Fatalf("package of a plugin that is not installed: %d", status)
	}
}

// Themes of the repository show in the theme updates of WordPress; a theme package is handed
// out for a theme only, and only for one that is installed.
func TestCatalogForThemeUpdates(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := newPullSite(t)
	p.themes = map[string]string{"baum": "1.0.0", "twentytwentyfive": "1.2"}
	h.addSite(p.fakeSite, "Seite", 1, "stable")
	up := h.upload(map[string][]byte{"baum.zip": themeZip("baum", "2.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(up[0].VersionID)+"/release", map[string]any{}, nil)
	plugin := h.upload(map[string][]byte{"hello.zip": pluginZip("hello", "2.0.0", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(plugin[0].VersionID)+"/release", map[string]any{}, nil)

	installed := map[string]any{
		"plugins": []map[string]string{{"file": "baum/baum.php", "slug": "baum", "version": "1.0"}, {"file": "hello/hello.php", "slug": "hello", "version": "1.0"}},
		"themes":  []map[string]string{{"stylesheet": "baum", "version": "1.0.0"}, {"stylesheet": "hello", "version": "1.0"}, {"stylesheet": "twentytwentyfive", "version": "1.2"}},
	}
	status, answer := p.message("catalog", "catalog", installed)
	if status != 200 {
		t.Fatalf("catalog: %d", status)
	}
	themes, _ := answer["themes"].([]any)
	plugins, _ := answer["plugins"].([]any)
	if len(themes) != 1 || themes[0].(map[string]any)["stylesheet"] != "baum" || themes[0].(map[string]any)["version"] != "2.0.0" {
		t.Fatalf("themes in the catalog: %v", themes)
	}
	// A plugin folder with the name of a repository theme gets no theme, and the other way round.
	if len(plugins) != 1 || plugins[0].(map[string]any)["slug"] != "hello" {
		t.Fatalf("plugins in the catalog: %v", plugins)
	}
	if status, _ := p.message("package", "package", map[string]string{"slug": "baum", "version": "2.0.0"}); status != 404 {
		t.Fatalf("theme as plugin package: %d", status)
	}
	if status, _ := p.message("package", "package", map[string]string{"slug": "hello", "version": "2.0.0", "kind": "theme"}); status != 404 {
		t.Fatalf("plugin as theme package: %d", status)
	}
	status, pkg := p.message("package", "package", map[string]string{"slug": "baum", "version": "2.0.0", "kind": "theme"})
	if status != 200 || pkg["slug"] != "baum" || pkg["download_url"] == "" {
		t.Fatalf("theme package: %d %v", status, pkg)
	}
	resp, err := http.Get(pkg["download_url"].(string))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("download: %v", err)
	}
	resp.Body.Close()
}
