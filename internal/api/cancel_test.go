package api_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

func (h *harness) startJob(body map[string]any) int64 {
	h.t.Helper()
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", body, &job)
	return job.ID
}

func (h *harness) job(id int64) store.Job {
	h.t.Helper()
	var job store.Job
	h.must("GET", fmt.Sprintf("/api/jobs/%d", id), nil, &job)
	return job
}

// until waits for a condition that comes true on its own.
func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timeout: %s", what)
}

func states(job store.Job) string {
	var out []string
	for _, it := range job.Items {
		if it.Command != store.FinalReport {
			out = append(out, it.Command+"="+it.Status)
		}
	}
	return strings.Join(out, ", ")
}

func cancelFixture(t *testing.T) (h *harness, f *fakeSite, id string, install func(version int64) map[string]any, v1, v2 int64) {
	h = newHarness(t)
	h.setupAndLogin()
	f = newFakeSite(t)
	f.async, f.connector = true, "0.30.0"
	id = h.addSite(f, "Warteseite", 1, "test")
	v1 = h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "1.0.0", "")}, false)[0].VersionID
	v2 = h.upload(map[string][]byte{"tool.zip": pluginZip("tool", "2.0.0", "")}, false)[0].VersionID
	install = func(version int64) map[string]any {
		return map[string]any{"action": "repo.install", "site_ids": []string{id}, "version_id": version}
	}
	return
}

func (f *fakeSite) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

func TestCancelWaitingJobAndLateAnswer(t *testing.T) {
	h, f, _, install, v1, v2 := cancelFixture(t)
	hold := make(chan struct{})
	f.set(func() { f.hold = hold })
	first := h.startJob(install(v1))
	until(t, "the site has the command", func() bool { return h.job(first).Items[0].AnswerUntil > time.Now().Unix()+1500 })

	// The same work is not queued twice; another version is.
	if status, body := h.refusal("POST", "/api/jobs", install(v1), nil); status != 400 || !strings.Contains(body, fmt.Sprintf("Vorgang %d", first)) {
		t.Fatalf("queued twice: %d %s", status, body)
	}
	second := h.startJob(install(v2))
	if got := states(h.job(second)); got != "plugin.install=queued" {
		t.Fatalf("second job: %s", got)
	}

	// Both show in the live view and may be ended by the administrator.
	var live struct {
		Running []struct {
			ID        int64 `json:"id"`
			CanCancel bool  `json:"can_cancel"`
		} `json:"running"`
	}
	h.must("GET", "/api/jobs/live", nil, &live)
	if len(live.Running) != 2 || !live.Running[0].CanCancel || !live.Running[1].CanCancel {
		t.Fatalf("live view: %+v", live)
	}

	var res struct {
		Cancelled int `json:"cancelled"`
	}
	h.must("POST", "/api/jobs/cancel", map[string]any{"ids": []int64{first, second}}, &res)
	if res.Cancelled != 2 {
		t.Fatalf("cancelled: %+v", res)
	}
	for _, id := range []int64{first, second} {
		if job := h.job(id); job.Open != 0 || job.FinishedAt == 0 || job.Cancelled != 1 || job.Failed != 0 || states(job) != "plugin.install=cancelled" {
			t.Fatalf("job after the end: %+v", job)
		}
	}
	h.must("POST", fmt.Sprintf("/api/jobs/%d/cancel", first), map[string]any{}, &res)
	if res.Cancelled != 0 {
		t.Fatal("a finished job was ended again")
	}

	// The site carried the first one out all the same and says so later; nothing hangs meanwhile.
	third := h.startJob(install(v2))
	until(t, "the next command goes out", func() bool { return h.job(third).Items[0].AnswerUntil > 0 })
	f.set(func() { f.hold = nil })
	close(hold)
	until(t, "the late result counts", func() bool { return states(h.job(first)) == "plugin.install=ok" })
	if job := h.job(first); job.Cancelled != 0 || job.OK != 1 {
		t.Fatalf("corrected job: %+v", job)
	}
	if done := h.waitJob(third); done.OK != 1 {
		t.Fatalf("job after the cancelled one: %+v", done)
	}

	// A cancelled job can be repeated.
	h.must("POST", fmt.Sprintf("/api/jobs/%d/retry", second), map[string]any{}, nil)
	if done := h.waitJob(second); done.OK != 1 || done.Cancelled != 0 {
		t.Fatalf("repeated job: %+v", done)
	}
}

func TestCancelWorkInProgress(t *testing.T) {
	h, f, id, _, _, _ := cancelFixture(t)
	stall := make(chan struct{})
	defer close(stall)
	f.set(func() { f.stall = stall })
	job := h.startJob(map[string]any{"action": "refresh", "site_ids": []string{id}})
	until(t, "the request hangs", func() bool { return h.job(job).Items[0].Status == "running" })
	if h.job(job).Items[0].AnswerUntil != 0 {
		t.Fatal("a part in work counts as waiting for the site")
	}
	begin := time.Now()
	h.must("POST", fmt.Sprintf("/api/jobs/%d/cancel", job), map[string]any{}, nil)
	if done := h.waitJob(job); done.Cancelled != 1 || done.Failed != 0 || time.Since(begin) > 3*time.Second {
		t.Fatalf("after %s: %+v", time.Since(begin), done)
	}
	// Ending the work is not taken for a problem of the site.
	var site store.Site
	h.must("GET", "/api/sites/"+id, nil, &struct {
		Site *store.Site `json:"site"`
	}{&site})
	if site.LastError != "" {
		t.Fatalf("the site got an error: %q", site.LastError)
	}
}

func TestCancelNeedsTheRightOfTheAction(t *testing.T) {
	h, f, _, install, v1, _ := cancelFixture(t)
	hold := make(chan struct{})
	defer close(hold)
	f.set(func() { f.hold = hold })
	job := h.startJob(install(v1))
	path := fmt.Sprintf("/api/jobs/%d/cancel", job)
	reader := h.asOIDCUser("reader", auth.Grants{Groups: map[int64]int{1: auth.LevelUpdate}})
	if status, _ := reader.call("POST", path, map[string]any{}, nil); status != 403 {
		t.Fatalf("ended without the right: %d", status)
	}
	if status, _ := reader.call("POST", "/api/jobs/cancel", map[string]any{"ids": []int64{job}}, nil); status != 403 {
		t.Fatalf("ended in a list without the right: %d", status)
	}
	stranger := h.asOIDCUser("stranger", auth.Grants{Groups: map[int64]int{77: auth.LevelManage}})
	if status, _ := stranger.call("POST", path, map[string]any{}, nil); status != 404 {
		t.Fatalf("a job of foreign sites: %d", status)
	}
	if h.job(job).Open == 0 {
		t.Fatal("the job ended")
	}
	manager := h.asOIDCUser("manager", auth.Grants{Groups: map[int64]int{1: auth.LevelManage}})
	manager.must("POST", path, map[string]any{}, nil)
	if h.job(job).Cancelled != 1 {
		t.Fatal("the job goes on")
	}
}

func TestCancelOnePartOfAJob(t *testing.T) {
	h, f, id, _, v1, _ := cancelFixture(t)
	other := newFakeSite(t)
	other.async, other.connector = true, "0.30.0"
	otherID := h.addSite(other, "Zweite", 1, "test")
	hold, otherHold := make(chan struct{}), make(chan struct{})
	defer close(hold)
	f.set(func() { f.hold = hold })
	other.set(func() { other.hold = otherHold })
	job := h.startJob(map[string]any{"action": "repo.install", "site_ids": []string{id, otherID}, "version_id": v1})
	until(t, "both wait", func() bool {
		n := 0
		for _, it := range h.job(job).Items {
			if it.AnswerUntil > 0 {
				n++
			}
		}
		return n == 2
	})
	if status, _ := h.call("POST", fmt.Sprintf("/api/jobs/%d/cancel", job), map[string]any{"items": "all"}, nil); status != 400 {
		t.Fatalf("a selection that cannot be read ended the job: %d", status)
	}
	h.must("POST", fmt.Sprintf("/api/jobs/%d/cancel", job), map[string]any{"items": []int64{h.job(job).Items[0].ID}}, nil)
	if got := states(h.job(job)); got != "plugin.install=cancelled, plugin.install=running" {
		t.Fatalf("one part: %s", got)
	}
	close(otherHold)
	if done := h.waitJob(job); done.OK != 1 || done.Cancelled != 1 {
		t.Fatalf("rest of the job: %+v", done)
	}
}

func TestEmergencyStopEndsOpenJobs(t *testing.T) {
	h, f, _, install, v1, v2 := cancelFixture(t)
	hold := make(chan struct{})
	defer close(hold)
	f.set(func() { f.hold = hold })
	first := h.startJob(install(v1))
	until(t, "the site has the command", func() bool { return h.job(first).Items[0].AnswerUntil > 0 })
	second := h.startJob(install(v2))
	var res struct {
		Cancelled int `json:"cancelled"`
	}
	h.must("PUT", "/api/settings/paused", map[string]any{"paused": true}, &res)
	if res.Cancelled != 2 || h.job(first).Open+h.job(second).Open != 0 {
		t.Fatalf("after the stop: %+v", res)
	}
	h.must("PUT", "/api/settings/paused", map[string]any{"paused": false}, nil)
	time.Sleep(200 * time.Millisecond)
	if states(h.job(second)) != "plugin.install=cancelled" {
		t.Fatal("a stopped job went on by itself")
	}
}

func TestRestartEndsWaitingJobs(t *testing.T) {
	h, f, _, install, v1, _ := cancelFixture(t)
	hold := make(chan struct{})
	f.set(func() { f.hold = hold })
	job := h.startJob(install(v1))
	until(t, "the site has the command", func() bool { return h.job(job).Items[0].AnswerUntil > 0 })
	h.app.Store.ResetRunningItems("@command.restarted", "@jobs.cancelled_restart") // as at the start
	if done := h.job(job); done.Items[0].Status != "cancelled" || done.Failed != 0 {
		t.Fatalf("after a restart: %+v", done)
	}
	close(hold)
	until(t, "the result still arrives", func() bool { return states(h.job(job)) == "plugin.install=ok" })
}

func TestCancelledReplacementKeepsThePluginRunning(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	f.async, f.connector, f.themeUpdate = true, "0.30.0", ""
	f.plugins, f.active = map[string]string{"oldtool": "1.0.0", "newtool": "2.0.0"}, map[string]bool{"oldtool": true}
	id := h.addSite(f, "Tausch", 1, "stable")
	ids := map[string]int64{}
	for _, r := range h.upload(map[string][]byte{"old.zip": pluginZip("oldtool", "1.0.0", ""), "new.zip": pluginZip("newtool", "2.0.0", "")}, false) {
		ids[r.Slug] = r.PluginID
		h.must("POST", "/api/repo/versions/"+itoa(r.VersionID)+"/release", map[string]any{}, nil)
	}
	h.must("PUT", "/api/repo/plugins/"+itoa(ids["oldtool"])+"/successor", map[string]any{"successor_id": ids["newtool"]}, nil)
	job := h.startJob(map[string]any{"action": "plugin.replace", "slug": "oldtool", "site_ids": []string{id}})
	until(t, "the old plugin is off", func() bool { return strings.HasPrefix(states(h.job(job)), "plugin.deactivate=ok") })
	hold := make(chan struct{})
	f.set(func() { f.hold = hold })
	if h.job(job).Open == 0 {
		close(hold)
		t.Skip("the replacement was faster than the test")
	}
	h.must("POST", fmt.Sprintf("/api/jobs/%d/cancel", job), map[string]any{}, nil)
	f.set(func() { f.hold = nil })
	close(hold)
	done := h.waitJob(job)
	if !strings.HasSuffix(states(done), "plugin.activate=ok") || len(done.Items) < 3 {
		t.Fatalf("steps: %s", states(done))
	}
	until(t, "the old plugin runs again", func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.active["oldtool"] })
}
