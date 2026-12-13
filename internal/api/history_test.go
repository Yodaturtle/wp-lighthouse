package api_test

import (
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

type period struct {
	SiteName string `json:"site_name"`
	Version  string `json:"version"`
	SeenAt   int64  `json:"seen_at"`
	FilesAt  int64  `json:"files_at"`
	AfterAt  int64  `json:"after_at"`
	Baseline bool   `json:"baseline"`
	EndedAt  int64  `json:"ended_at"`
	Ended    string `json:"ended"`
}

func (h *harness) history(slug string) []period {
	h.t.Helper()
	var out []period
	h.must("GET", "/api/plugins/"+slug+"/history", nil, &out)
	return out
}

// Every inventory carries the history of the plugins on: which version was there from when
// to when. The time the files were written is taken from the site where it is plausible.
func TestPluginHistoryFollowsTheInventories(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	start := time.Now().Unix()
	installed := start - 40*86400
	f.plugins, f.active = map[string]string{"hello": "1.0"}, map[string]bool{"hello": true}
	f.modified = map[string]int64{"hello": installed}
	id := h.addSite(f, "Alpha", 1, "stable")
	refresh := func() {
		t.Helper()
		h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	}
	set := func(change func()) {
		f.mu.Lock()
		change()
		f.mu.Unlock()
		refresh()
	}

	// What is there at the first inventory was not just installed; the files say since when.
	rows := h.history("hello")
	if len(rows) != 1 || rows[0].SiteName != "Alpha" || rows[0].Version != "1.0" || !rows[0].Baseline || rows[0].FilesAt != installed || rows[0].EndedAt != 0 || rows[0].SeenAt < start {
		t.Fatalf("first inventory: %+v", rows)
	}
	// The same inventory again changes nothing.
	refresh()
	if rows = h.history("hello"); len(rows) != 1 {
		t.Fatalf("an unchanged inventory added a period: %+v", rows)
	}

	// An update closes the period of the old version and opens one for the new.
	updated := time.Now().Unix() - 120
	set(func() { f.plugins["hello"], f.modified["hello"] = "1.1", updated })
	rows = h.history("hello")
	if len(rows) != 2 || rows[0].Version != "1.1" || rows[0].Baseline || rows[0].FilesAt != updated || rows[0].EndedAt != 0 || rows[0].AfterAt < start ||
		rows[1].Version != "1.0" || rows[1].Ended != "updated" || rows[1].EndedAt < start || rows[1].FilesAt != installed {
		t.Fatalf("after an update: %+v", rows)
	}
	// A time in the future is not believed; the inventory that saw the version still counts.
	set(func() { f.plugins["hello"], f.modified["hello"] = "1.2", time.Now().Unix()+86400 })
	if rows = h.history("hello"); rows[0].Version != "1.2" || rows[0].FilesAt != 0 || rows[0].SeenAt < start {
		t.Fatalf("file time from the future: %+v", rows[0])
	}
	// Neither is a time long before the inventory that did not show the version yet: files
	// that keep the time of their archive say nothing about when they arrived.
	set(func() { f.modified["hello"] = installed })
	if rows = h.history("hello"); len(rows) != 3 || rows[0].FilesAt != 0 {
		t.Fatalf("file time before the previous inventory: %+v", rows[0])
	}
	// A site that only later says when the files were written completes the open period.
	set(func() { f.modified["hello"] = updated + 60 })
	if rows = h.history("hello"); len(rows) != 3 || rows[0].FilesAt != updated+60 {
		t.Fatalf("file time learned later: %+v", rows)
	}

	// A new plugin is not part of the baseline; removing it closes its period.
	set(func() { f.plugins["extra"] = "3.0" })
	if rows = h.history("extra"); len(rows) != 1 || rows[0].Baseline || rows[0].EndedAt != 0 {
		t.Fatalf("new plugin: %+v", rows)
	}
	set(func() { delete(f.plugins, "extra") })
	if rows = h.history("extra"); len(rows) != 1 || rows[0].Ended != "removed" || rows[0].EndedAt == 0 {
		t.Fatalf("removed plugin: %+v", rows)
	}

	// Nobody sees the history of a site they may not see.
	if rows := []period(nil); true {
		other := h.asOIDCUser("no-sites", auth.Grants{Repository: true})
		other.must("GET", "/api/plugins/hello/history", nil, &rows)
		if len(rows) != 0 {
			t.Fatalf("history shown without rights on the site: %+v", rows)
		}
	}

	// Closed periods go after their retention period, what is installed stays.
	var settings struct {
		Retention app.Retention `json:"retention"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Retention.HistoryDays != 730 {
		t.Fatalf("default period of the history: %+v", settings.Retention)
	}
	h.must("PUT", "/api/settings/retention", map[string]any{"history_days": 30}, nil)
	h.app.SetClock(func() time.Time { return time.Now().Add(31 * 24 * time.Hour) })
	h.app.EnforceRetention()
	h.app.SetClock(time.Now)
	if rows = h.history("hello"); len(rows) != 1 || rows[0].Version != "1.2" || len(h.history("extra")) != 0 {
		t.Fatalf("history after the retention period: %+v", rows)
	}
}

// The inventory period: the general one applies to the own sites, to sites of coupled
// instances only when the scope says so, and a period of the site itself comes first.
func TestInventoryPeriodPerSite(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	own := store.Site{InventoryHours: -1}
	remote := store.Site{InventoryHours: -1, RemoteID: 7}
	period := func(s store.Site) int { return h.app.InventoryPeriod(s) }
	if period(own) != 6 || period(remote) != 0 {
		t.Fatalf("defaults: own %d, coupled %d", period(own), period(remote))
	}
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "off", "inventory_hours": 4, "inventory_scope": "all"}, nil)
	if period(own) != 4 || period(remote) != 4 {
		t.Fatalf("scope all: own %d, coupled %d", period(own), period(remote))
	}
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "off", "inventory_hours": 4, "inventory_scope": "own"}, nil)
	remote.InventoryHours, own.InventoryHours = 2, 0
	if period(own) != 0 || period(remote) != 2 {
		t.Fatalf("own periods: own %d, coupled %d", period(own), period(remote))
	}

	// A site with a period of its own is read at that pace, one that is taken out never.
	fast, never := newFakeSite(t), newFakeSite(t)
	fastID, neverID := h.addSite(fast, "Schnell", 1, "stable"), h.addSite(never, "Nie", 1, "stable")
	count := func(f *fakeSite) int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.reports
	}
	h.must("PUT", "/api/sites/"+fastID+"/inventory-hours", map[string]any{"hours": 1}, nil)
	h.must("PUT", "/api/sites/"+neverID+"/inventory-hours", map[string]any{"hours": 0}, nil)
	if status, _ := h.call("PUT", "/api/sites/"+fastID+"/inventory-hours", map[string]any{"hours": 999}, nil); status != 400 {
		t.Fatalf("absurd period accepted: %d", status)
	}
	before := [2]int{count(fast), count(never)}
	h.app.RefreshDueInventories(time.Now().Add(2 * time.Hour))
	if count(fast) != before[0]+1 || count(never) != before[1] {
		t.Fatalf("after two hours: %v -> %d %d", before, count(fast), count(never))
	}
	h.app.RefreshDueInventories(time.Now().Add(72 * time.Hour))
	if count(never) != before[1] {
		t.Fatal("a site that is taken out was read")
	}
	// Back to the general period.
	h.must("PUT", "/api/sites/"+neverID+"/inventory-hours", map[string]any{"hours": -1}, nil)
	h.app.RefreshDueInventories(time.Now().Add(100 * time.Hour))
	if count(never) != before[1]+1 {
		t.Fatal("a site back on the general period was not read")
	}
	var list []struct {
		ID             string `json:"id"`
		InventoryHours int    `json:"inventory_hours"`
	}
	h.must("GET", "/api/sites", nil, &list)
	for _, s := range list {
		if (s.ID == fastID && s.InventoryHours != 1) || (s.ID == neverID && s.InventoryHours != -1) {
			t.Fatalf("periods in the list of sites: %+v", list)
		}
	}
}

// Sites of a coupled instance: the general period leaves them to their own instance unless
// the scope takes them in; a period of the site itself asks the owning instance at that
// pace. Their history is carried on from the inventories that arrive through the coupling.
func TestInventoryOfCoupledSites(t *testing.T) {
	owner := newHarness(t)
	owner.setupAndLogin()
	f := newFakeSite(t)
	f.plugins, f.active = map[string]string{"hello": "1.0"}, map[string]bool{"hello": true}
	owner.addSite(f, "Partnerseite", 1, "stable")
	var access struct {
		Token string `json:"token"`
	}
	owner.must("POST", "/api/coupling/tokens", map[string]any{"name": "Privat", "level": 1, "group_ids": []int64{1}}, &access)

	priv := newHarness(t)
	priv.setupAndLogin()
	var remote struct {
		ID int64 `json:"id"`
	}
	priv.must("POST", "/api/coupling/remotes", map[string]any{"name": "Partner", "url": owner.srv.URL, "token": access.Token, "group_id": 1}, &remote)
	var list []store.Site
	priv.must("GET", "/api/sites", nil, &list)
	if len(list) != 1 || list[0].RemoteID == 0 || list[0].InventoryHours != -1 {
		t.Fatalf("copy of the coupled site: %+v", list)
	}
	copyID := list[0].ID
	if rows := priv.history("hello"); len(rows) != 1 || !rows[0].Baseline || rows[0].SiteName != "Partnerseite" {
		t.Fatalf("history of the copy after coupling: %+v", rows)
	}
	reports := func() int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.reports
	}
	before := reports()
	later := func(hours int) time.Time { return time.Now().Add(time.Duration(hours) * time.Hour) }

	// The general period covers the own sites only.
	priv.app.RefreshDueInventories(later(48))
	if reports() != before {
		t.Fatal("a coupled site was read although the period covers own sites only")
	}
	// A period of its own takes the site in: the owning instance reads the inventory again.
	f.mu.Lock()
	f.plugins["hello"], f.modified = "1.1", map[string]int64{"hello": time.Now().Unix()}
	f.mu.Unlock()
	priv.must("PUT", "/api/sites/"+copyID+"/inventory-hours", map[string]any{"hours": 2}, nil)
	priv.app.RefreshDueInventories(later(3))
	if reports() != before+1 {
		t.Fatalf("coupled site with a period of its own: %d -> %d reports", before, reports())
	}
	rows := priv.history("hello")
	if len(rows) != 2 || rows[0].Version != "1.1" || rows[0].FilesAt == 0 || rows[0].Baseline || rows[1].Ended != "updated" {
		t.Fatalf("history through the coupling: %+v", rows)
	}
	// Back to the general period and the scope widened: the site is read as well.
	priv.must("PUT", "/api/sites/"+copyID+"/inventory-hours", map[string]any{"hours": -1}, nil)
	priv.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "off", "inventory_hours": 6, "inventory_scope": "all"}, nil)
	priv.app.RefreshDueInventories(later(60))
	if reports() != before+2 {
		t.Fatalf("scope with coupled sites: %d -> %d reports", before, reports())
	}
	if status, _ := priv.call("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "off", "inventory_hours": 6, "inventory_scope": "everything"}, nil); status != 400 {
		t.Fatalf("unknown scope accepted: %d", status)
	}
}

// A retention period can be switched off: with "for good" nothing is deleted on its own,
// and the privacy report says so.
func TestRetentionForGood(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	h.must("PUT", "/api/settings/retention", map[string]any{"audit_days": 0, "job_days": 0, "history_days": 0, "mail_log_days": 0, "notification_days": 0, "fetched_days": 0, "backup_days": 0, "activity_days": 0}, nil)
	var settings struct {
		Retention app.Retention `json:"retention"`
	}
	h.must("GET", "/api/settings", nil, &settings)
	if settings.Retention != (app.Retention{}) {
		t.Fatalf("periods kept for good: %+v", settings.Retention)
	}
	for _, bad := range []map[string]any{{"audit_days": -1, "job_days": 1, "history_days": 1}, {"audit_days": 1, "job_days": 3651, "history_days": 1}, {"mail_log_days": -3}} {
		if status, _ := h.call("PUT", "/api/settings/retention", bad, nil); status != 400 {
			t.Fatalf("period out of range accepted: %v", bad)
		}
	}
	logged := func() int {
		var list struct {
			Entries []map[string]any `json:"entries"`
		}
		h.must("GET", "/api/audit", nil, &list)
		return len(list.Entries)
	}
	before := logged()
	// Ten years on everything is still there.
	h.app.SetClock(func() time.Time { return time.Now().AddDate(10, 0, 0) })
	h.app.EnforceRetention()
	h.app.SetClock(time.Now)
	if after := logged(); after != before || before == 0 {
		t.Fatalf("log entries with the period \"for good\": %d -> %d", before, after)
	}
	var report struct {
		Entries []struct {
			ID        string   `json:"id"`
			Retention []string `json:"retention"`
			Deletion  []string `json:"deletion"`
		} `json:"entries"`
	}
	h.must("GET", "/api/privacy", nil, &report)
	for _, e := range report.Entries {
		if e.ID != "audit" && e.ID != "jobs" {
			continue
		}
		if len(e.Retention) != 1 || !strings.Contains(e.Retention[0], "retention_forever") && !strings.HasPrefix(e.Retention[0], "Dauerhaft") || len(e.Deletion) != 1 || !strings.Contains(e.Deletion[0], "deletion_none") && !strings.HasPrefix(e.Deletion[0], "Keine automatische Löschung") {
			t.Fatalf("privacy report for %s with the period \"for good\": %v %v", e.ID, e.Retention, e.Deletion)
		}
	}
	// With a period again the old entries go.
	h.must("PUT", "/api/settings/retention", map[string]any{"audit_days": 30, "job_days": 30, "history_days": 30}, nil)
	h.app.SetClock(func() time.Time { return time.Now().AddDate(1, 0, 0) })
	h.app.EnforceRetention()
	h.app.SetClock(time.Now)
	// What remains is what the clean-up itself and this look at the log wrote.
	if left := logged(); left >= before {
		t.Fatalf("old log entries after a period was set again: %d of %d", left, before)
	}
}
