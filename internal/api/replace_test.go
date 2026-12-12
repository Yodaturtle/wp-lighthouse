package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// A plugin can name its successor. On a site the successor then takes its place in steps:
// installed, the old plugin switched off, the successor switched on, the old one deleted if
// asked for. A step that fails ends the sequence, and the old plugin is switched on again.
func TestPluginSuccessorReplacesOnSites(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	newSite := func(name string, active bool) (*fakeSite, string) {
		f := newFakeSite(t)
		f.connector, f.themeUpdate = "0.29.0", ""
		f.plugins, f.active = map[string]string{"oldtool": "1.0.0"}, map[string]bool{"oldtool": active}
		f.failNext = map[string]bool{}
		return f, h.addSite(f, name, 1, "stable")
	}
	alpha, alphaID := newSite("Alpha", true)
	ids := map[string]int64{}
	for _, r := range h.upload(map[string][]byte{"old.zip": pluginZip("oldtool", "1.0.0", ""), "new.zip": pluginZip("newtool", "2.0.0", ""), "third.zip": pluginZip("thirdtool", "1.0.0", "")}, false) {
		ids[r.Slug] = r.PluginID
		h.must("POST", "/api/repo/versions/"+itoa(r.VersionID)+"/release", map[string]any{}, nil)
	}
	successor := func(who *harness, slug string, next int64) (int, string) {
		return who.call("PUT", "/api/repo/plugins/"+itoa(ids[slug])+"/successor", map[string]any{"successor_id": next}, nil)
	}
	replace := func(siteID string, deleteOld bool) (int, string, int64) {
		var res struct {
			ID int64 `json:"id"`
		}
		status, body := h.refusal("POST", "/api/jobs", map[string]any{"action": "plugin.replace", "slug": "oldtool", "site_ids": []string{siteID}, "delete_old": deleteOld}, &res)
		return status, body, res.ID
	}
	seq := func(f *fakeSite) string {
		f.mu.Lock()
		defer f.mu.Unlock()
		out := strings.Join(f.seq, ", ")
		f.seq = nil
		return out
	}
	state := func(f *fakeSite, slug string) string {
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.plugins[slug]; !ok {
			return "gone"
		}
		if f.active[slug] {
			return "active"
		}
		return "inactive"
	}
	items := func(job store.Job) string {
		var out []string
		for _, it := range job.Items {
			if it.Command != store.FinalReport {
				out = append(out, it.Command+"="+it.Status)
			}
		}
		return strings.Join(out, ", ")
	}

	// Without a successor there is nothing to replace.
	if status, body, _ := replace(alphaID, false); status == 200 || !strings.Contains(body, "kein Nachfolger") {
		t.Fatalf("replaced without a successor: %d %s", status, body)
	}

	// The rules of the note itself.
	reader := h.asOIDCUser("reader", auth.Grants{All: auth.LevelManage})
	if status, _ := successor(reader, "oldtool", ids["newtool"]); status != 403 {
		t.Fatalf("successor set without the right for the repository: %d", status)
	}
	if status, _ := successor(h, "oldtool", ids["oldtool"]); status != 400 {
		t.Fatalf("a plugin became its own successor: %d", status)
	}
	if status, _ := successor(h, "oldtool", 999999); status != 404 {
		t.Fatalf("unknown successor: %d", status)
	}
	if conn := h.repoPlugins().find("lighthouse-connector"); conn != nil {
		if status, _ := successor(h, "oldtool", conn.ID); status != 400 {
			t.Fatalf("the connector became a successor: %d", status)
		}
		if status, _ := h.call("PUT", "/api/repo/plugins/"+itoa(conn.ID)+"/successor", map[string]any{"successor_id": ids["newtool"]}, nil); status != 400 {
			t.Fatalf("the connector got a successor: %d", status)
		}
	}
	if status, body := successor(h, "oldtool", ids["newtool"]); status != 200 {
		t.Fatalf("set successor: %d %s", status, body)
	}
	if status, _ := successor(h, "newtool", ids["thirdtool"]); status != 200 {
		t.Fatal("a successor can have a successor of its own")
	}
	if status, _ := successor(h, "thirdtool", ids["oldtool"]); status != 400 {
		t.Fatalf("successors in a circle: %d", status)
	}
	h.must("PUT", "/api/repo/plugins/"+itoa(ids["newtool"])+"/successor", map[string]any{"successor_id": 0}, nil)
	list := h.repoPlugins()
	if p := list.find("oldtool"); p == nil || p.SuccessorID != ids["newtool"] || p.SuccessorSlug != "newtool" || p.SuccessorBy != "admin" || p.SuccessorAt == 0 {
		t.Fatalf("replaced plugin in the list: %+v", p)
	}
	if p := list.find("newtool"); p == nil || p.SuccessorID != 0 || len(p.Replaces) != 1 || p.Replaces[0].Slug != "oldtool" {
		t.Fatalf("successor in the list: %+v", p)
	}
	if len(h.auditActions("repo.successor_set")) != 2 || len(h.auditActions("repo.successor_clear")) != 1 {
		t.Fatal("the successor is not in the log")
	}

	// A replaced plugin is not installed on further sites.
	empty := newFakeSite(t)
	emptyID := h.addSite(empty, "Leer", 1, "stable")
	if status, body := h.refusal("POST", "/api/jobs", map[string]any{"action": "repo.install", "site_ids": []string{emptyID}, "slug": "oldtool", "activate": true}, nil); status == 200 || !strings.Contains(body, "abgelöst") {
		t.Fatalf("a replaced plugin was installed anew: %d %s", status, body)
	}

	// An older connector could load both plugins in one request; such a site is left out.
	old, oldID := newSite("Altconnector", true)
	old.mu.Lock()
	old.connector = "0.28.0"
	old.mu.Unlock()
	h.must("POST", "/api/sites/"+oldID+"/refresh", map[string]any{}, nil)
	if status, body, _ := replace(oldID, false); status == 200 || !strings.Contains(body, "0.29.0") {
		t.Fatalf("replaced on a site with an old connector: %d %s", status, body)
	}

	// The steps in their order; the old plugin stays, switched off.
	status, body, jobID := replace(alphaID, false)
	if status != 200 {
		t.Fatalf("replace: %d %s", status, body)
	}
	job := h.waitJob(jobID)
	if got := seq(alpha); got != "plugin.install newtool, plugin.deactivate oldtool, plugin.activate newtool" {
		t.Fatalf("steps: %s", got)
	}
	if got := items(job); got != "plugin.install=ok, plugin.deactivate=ok, plugin.activate=ok" || job.Failed != 0 || !strings.Contains(job.Title, "Plugin ablösen: oldtool") {
		t.Fatalf("job: %s %+v", got, job)
	}
	if state(alpha, "oldtool") != "inactive" || state(alpha, "newtool") != "active" {
		t.Fatalf("after replacing: old %s, new %s", state(alpha, "oldtool"), state(alpha, "newtool"))
	}
	// Nothing left to do without deleting; with it, only the old plugin goes.
	if status, body, _ := replace(alphaID, false); status == 200 || !strings.Contains(body, "bereits abgelöst") {
		t.Fatalf("replaced twice: %d %s", status, body)
	}
	_, _, jobID = replace(alphaID, true)
	job = h.waitJob(jobID)
	if got := seq(alpha); got != "plugin.delete oldtool" || items(job) != "plugin.delete=ok" || state(alpha, "oldtool") != "gone" || state(alpha, "newtool") != "active" {
		t.Fatalf("deleting the replaced plugin: %s / %s", got, items(job))
	}

	// The successor does not start: the old plugin is switched on again, nothing is deleted.
	beta, betaID := newSite("Beta", true)
	beta.failNext["plugin.activate newtool"] = true
	_, _, jobID = replace(betaID, true)
	job = h.waitJob(jobID)
	if got := seq(beta); got != "plugin.install newtool, plugin.deactivate oldtool, plugin.activate newtool, plugin.activate oldtool" {
		t.Fatalf("steps after a failed start: %s", got)
	}
	if got := items(job); got != "plugin.install=ok, plugin.deactivate=ok, plugin.activate=failed, plugin.delete=skipped, plugin.activate=ok" || job.Failed != 1 {
		t.Fatalf("job after a failed start: %s", got)
	}
	if state(beta, "oldtool") != "active" || state(beta, "newtool") != "inactive" {
		t.Fatalf("after a failed start: old %s, new %s", state(beta, "oldtool"), state(beta, "newtool"))
	}
	for _, it := range job.Items {
		if it.Status == "skipped" && it.Message != "Nicht ausgeführt, weil ein Schritt davor fehlgeschlagen ist." {
			t.Fatalf("message of the skipped step: %q", it.Message)
		}
		if it.Command != store.FinalReport && it.Status != "ok" && !it.Chained {
			t.Fatalf("step is not marked as part of a sequence: %+v", it)
		}
	}
	// A failed step is not repeated on its own; the job is started again and plans what is left.
	if status, message := h.refusal("POST", "/api/jobs/"+itoa(jobID)+"/retry", map[string]any{}, nil); status != 400 || !strings.Contains(message, "neu starten") || seq(beta) != "" {
		t.Fatalf("a step of a sequence was repeated on its own: %d %s", status, message)
	}
	if again := h.waitJob(jobID); again.Open != 0 || again.Failed != 1 {
		t.Fatalf("the refused repetition changed the job: %+v", again)
	}
	beta.mu.Lock()
	beta.failNext = map[string]bool{}
	beta.mu.Unlock()
	_, _, jobID = replace(betaID, true)
	job = h.waitJob(jobID)
	if got := seq(beta); got != "plugin.deactivate oldtool, plugin.activate newtool, plugin.delete oldtool" || job.Failed != 0 || state(beta, "oldtool") != "gone" || state(beta, "newtool") != "active" {
		t.Fatalf("second attempt: %s (failed %d)", got, job.Failed)
	}

	// The name of a sequence is random; whatever characters it has, the later steps are skipped.
	random, randomID := newSite("Zufall", true)
	random.failNext["plugin.install newtool"] = true
	for i := 0; i < 12; i++ {
		_, _, again := replace(randomID, true)
		if got := items(h.waitJob(again)); got != "plugin.install=failed, plugin.deactivate=skipped, plugin.activate=skipped, plugin.delete=skipped" {
			t.Fatalf("run %d: %s", i, got)
		}
	}

	// The successor cannot be installed: the old plugin is not touched.
	gamma, gammaID := newSite("Gamma", true)
	gamma.failNext["plugin.install newtool"] = true
	_, _, jobID = replace(gammaID, true)
	job = h.waitJob(jobID)
	if got := seq(gamma); got != "plugin.install newtool" || items(job) != "plugin.install=failed, plugin.deactivate=skipped, plugin.activate=skipped, plugin.delete=skipped" || state(gamma, "oldtool") != "active" {
		t.Fatalf("failed installation: %s / %s", got, items(job))
	}

	// Where the old plugin was switched off, the successor stays switched off too.
	delta, deltaID := newSite("Delta", false)
	_, _, jobID = replace(deltaID, false)
	h.waitJob(jobID)
	if got := seq(delta); got != "plugin.install newtool" || state(delta, "newtool") != "inactive" || state(delta, "oldtool") != "inactive" {
		t.Fatalf("inactive plugin: %s, new %s", got, state(delta, "newtool"))
	}

	// Somebody who may only update sites does not replace plugins.
	updater := h.asOIDCUser("updater", auth.Grants{All: auth.LevelUpdate})
	if status, _ := updater.call("POST", "/api/jobs", map[string]any{"action": "plugin.replace", "slug": "oldtool", "site_ids": []string{deltaID}, "delete_old": true}, nil); status != 403 {
		t.Fatalf("replaced without the right to manage the site: %d", status)
	}

	// A plugin that is deleted from the repository is nobody's successor any more.
	h.must("DELETE", "/api/repo/plugins/"+itoa(ids["newtool"]), nil, nil)
	if p := h.repoPlugins().find("oldtool"); p == nil || p.SuccessorID != 0 {
		t.Fatalf("successor after its deletion: %+v", p)
	}
}

// refusal performs a request and returns the status with the text of a refusal, as the interface shows it.
func (h *harness) refusal(method, path string, body any, out any) (int, string) {
	h.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, h.srv.URL+path, bytes.NewReader(raw))
	resp, err := h.client.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	data = localized(data)
	if resp.StatusCode >= 400 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		json.Unmarshal(data, &e)
		return resp.StatusCode, e.Error.Message
	}
	if out != nil {
		json.Unmarshal(data, out)
	}
	return resp.StatusCode, ""
}
