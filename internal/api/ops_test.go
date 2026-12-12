package api_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/mail/smtptest"
	"lighthouse/internal/store"
)

// withMail starts a mail server, points the delivery at it and switches it live.
func (h *harness) withMail() *smtptest.Server {
	h.t.Helper()
	srv, err := smtptest.New(false)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(srv.Close)
	srv.Set(func(o *smtptest.Options) { o.User, o.Password = "mailer", "mail-secret" })
	h.app.MailRoots = srv.Roots
	h.must("PUT", "/api/settings/mail", map[string]any{"method": "smtp", "host": srv.Host, "port": srv.Port, "security": "starttls", "user": "mailer",
		"password": "mail-secret", "from": "lighthouse@example.org", "from_name": "Lighthouse Test"}, nil)
	h.must("PUT", "/api/settings/notify", map[string]any{"to": "admin@example.org", "job_failed": true, "auto": true, "reach": true, "findings": true}, nil)
	var res struct {
		Mail struct {
			Mode string `json:"mode"`
		} `json:"mail"`
	}
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "live"}, &res)
	if res.Mail.Mode != "live" {
		h.t.Fatalf("mail delivery did not go live: %+v", res)
	}
	return srv
}

func (h *harness) get(path string) (int, string) {
	h.t.Helper()
	resp, err := h.client.Get(h.srv.URL + path)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(localized(raw))
}

func (h *harness) site(id string) store.Site {
	h.t.Helper()
	site, err := h.app.Store.Site(id)
	if err != nil {
		h.t.Fatal(err)
	}
	return site
}

func TestAutomaticUpdatePolicies(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	srv := h.withMail()
	f := newFakeSite(t)
	f.coreUpdate, f.translation = "6.9", 2
	id := h.addSite(f, "Alpha", 1, "stable")
	res := h.upload(map[string][]byte{"hello.zip": pluginZip("hello", "1.1", "")}, false)
	h.must("POST", "/api/repo/versions/"+itoa(res[0].VersionID)+"/release", map[string]any{}, nil)

	var run struct {
		JobID int64 `json:"job_id"`
	}
	if status, _ := h.call("POST", "/api/groups/1/auto-run", map[string]any{}, nil); status != 400 {
		t.Fatalf("auto-run without a policy: %d", status)
	}
	for _, bad := range []map[string]any{{"auto_scope": "everything"}, {"auto_scope": "all", "auto_hour": 24}, {"auto_scope": "all", "auto_weekday": 7}} {
		if status, _ := h.call("PATCH", "/api/groups/1", bad, nil); status != 400 {
			t.Fatalf("accepted invalid policy %v", bad)
		}
	}

	// Scope "repo": only plugins from the own repository.
	h.must("PATCH", "/api/groups/1", map[string]any{"auto_scope": "repo", "auto_weekday": -1, "auto_hour": 3}, nil)
	h.must("POST", "/api/groups/1/auto-run", map[string]any{}, &run)
	job := h.waitJob(run.JobID)
	if job.Kind != "auto.update" || job.Title != "Automatische Updates: Standard" || job.OK != 1 || job.Total != 1 ||
		f.plugins["hello"] != "1.1" || f.themeUpdate == "" || f.translation != 2 || f.wpVersion != "6.8" {
		t.Fatalf("scope repo wrong: job=%+v plugins=%v theme=%q", job, f.plugins, f.themeUpdate)
	}
	msgs := srv.Wait(1, 5*time.Second)
	if len(msgs) != 1 || msgs[0].Subject != "[Test] Automatische Updates: Standard" || !strings.Contains(msgs[0].Body, "Alpha – hello 1.1") ||
		!strings.Contains(msgs[0].Body, "1 erledigt, 0 fehlgeschlagen") {
		t.Fatalf("summary mail wrong: %+v", msgs)
	}
	// Nothing left for this scope: no job, no mail.
	h.must("POST", "/api/groups/1/auto-run", map[string]any{}, &run)
	if run.JobID != 0 {
		t.Fatalf("a job without work was created: %d", run.JobID)
	}

	// Scope "all": themes and translations, but not WordPress itself.
	h.must("PATCH", "/api/groups/1", map[string]any{"auto_scope": "all"}, nil)
	h.must("POST", "/api/groups/1/auto-run", map[string]any{}, &run)
	if job = h.waitJob(run.JobID); job.OK != 2 || f.themeUpdate != "" || f.translation != 0 || f.wpVersion != "6.8" {
		t.Fatalf("scope all wrong: %+v", job)
	}
	// Scope "all_core" adds WordPress.
	h.must("PATCH", "/api/groups/1", map[string]any{"auto_scope": "all_core"}, nil)
	h.must("POST", "/api/groups/1/auto-run", map[string]any{}, &run)
	if job = h.waitJob(run.JobID); job.OK != 1 || f.wpVersion != "6.9" {
		t.Fatalf("scope all_core wrong: %+v", job)
	}
	if n := len(srv.Wait(3, 5*time.Second)); n != 3 {
		t.Fatalf("expected 3 summary mails, got %d", n)
	}

	// The scheduler: saving a policy never fires for a slot that already passed today …
	now := time.Now()
	h.must("PATCH", "/api/groups/1", map[string]any{"auto_scope": "all", "auto_weekday": -1, "auto_hour": now.Hour()}, nil)
	f.mu.Lock()
	f.themeUpdate = "1.2"
	f.mu.Unlock()
	h.app.RunDuePolicies(now)
	time.Sleep(300 * time.Millisecond)
	var jobs []store.Job
	h.must("GET", "/api/jobs", nil, &jobs)
	before := len(jobs)
	// … the next slot runs exactly once, started by the system …
	next := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 5, 0, 0, now.Location()).AddDate(0, 0, 1)
	h.app.RunDuePolicies(next)
	h.app.RunDuePolicies(next.Add(time.Minute))
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.must("GET", "/api/jobs", nil, &jobs)
		if len(jobs) > before || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(jobs) != before+1 || jobs[0].Kind != "auto.update" || jobs[0].CreatedBy != "Lighthouse" {
		t.Fatalf("scheduled run wrong: %d jobs before, now %+v", before, jobs)
	}
	if job = h.waitJob(jobs[0].ID); job.OK != 1 || f.themeUpdate != "" || f.lastActor != "Lighthouse" {
		t.Fatalf("scheduled job wrong: %+v actor=%s", job, f.lastActor)
	}
	// … and a slot missed by more than three hours waits for the next one.
	f.mu.Lock()
	f.themeUpdate = "1.3"
	f.mu.Unlock()
	h.app.RunDuePolicies(next.AddDate(0, 0, 1).Add(4 * time.Hour))
	time.Sleep(300 * time.Millisecond)
	h.must("GET", "/api/jobs", nil, &jobs)
	if len(jobs) != before+1 {
		t.Fatal("a slot missed by hours was still executed")
	}

	// A failing automatic update is reported as failed.
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	f.breakSig = true
	h.must("POST", "/api/groups/1/auto-run", map[string]any{}, &run)
	if job = h.waitJob(run.JobID); job.Failed != 1 {
		t.Fatalf("job with a broken site: %+v", job)
	}
	msgs = srv.Wait(5, 5*time.Second)
	if last := msgs[len(msgs)-1]; len(msgs) != 5 || last.Subject != "[Test] Fehlgeschlagen: Automatische Updates: Standard" || !strings.Contains(last.Body, "Fehlgeschlagen\n- Alpha") {
		t.Fatalf("failure mail wrong (%d mails): %+v", len(msgs), last)
	}
	f.breakSig = false

	// The emergency stop also halts automatic updates.
	h.must("PUT", "/api/settings/paused", map[string]any{"paused": true}, nil)
	if status, code := h.call("POST", "/api/groups/1/auto-run", map[string]any{}, nil); status != 409 || code != "PAUSED" {
		t.Fatalf("auto-run while paused: %d %s", status, code)
	}
	h.must("PUT", "/api/settings/paused", map[string]any{"paused": false}, nil)

	// Policies belong to system administrators.
	g1 := int64(1)
	op := h.asOIDCUser("manager", auth.ComputeGrants(auth.Names("ops"), []store.RoleMapping{{ClaimValue: "ops", Right: "manage", GroupID: &g1}}))
	if status, _ := op.call("PATCH", "/api/groups/1", map[string]any{"auto_scope": "all_core"}, nil); status != 403 {
		t.Fatalf("policy change by a non-admin: %d", status)
	}
	if status, _ := op.call("POST", "/api/groups/1/auto-run", map[string]any{}, nil); status != 403 {
		t.Fatalf("auto-run by a non-admin: %d", status)
	}
}

func TestLastSlot(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("time zone data not available")
	}
	at := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, loc) }
	cases := []struct {
		now           time.Time
		weekday, hour int
		want          time.Time
	}{
		{at(2026, 11, 20, 4, 30), -1, 3, at(2026, 11, 20, 3, 0)}, // daily, slot passed today
		{at(2026, 11, 20, 2, 30), -1, 3, at(2026, 11, 19, 3, 0)}, // daily, slot still ahead
		{at(2026, 11, 20, 3, 0), -1, 3, at(2026, 11, 20, 3, 0)},  // exactly on the slot
		{at(2026, 11, 20, 4, 30), 0, 3, at(2026, 11, 15, 3, 0)},  // Friday, weekly on Sunday
		{at(2026, 11, 15, 2, 0), 0, 3, at(2026, 11, 8, 3, 0)},    // Sunday before the hour
		{at(2026, 10, 25, 12, 0), 0, 4, at(2026, 10, 25, 4, 0)},  // the day summer time ends
		{at(2026, 1, 1, 0, 30), -1, 23, at(2025, 12, 31, 23, 0)}, // across the year
	}
	for _, c := range cases {
		if got := app.LastSlot(c.now, c.weekday, c.hour); !got.Equal(c.want) {
			t.Errorf("LastSlot(%s, %d, %d) = %s, want %s", c.now, c.weekday, c.hour, got, c.want)
		}
	}
}

func TestReachabilityCertificatesAndFailureMails(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	srv := h.withMail()
	f := newFakeSite(t)
	id := h.addSite(f, "Alpha", 1, "stable")
	ctx := context.Background()
	check := func() store.Site { return h.app.CheckReachability(ctx, h.site(id)) }
	dash := func() map[string]any {
		var d map[string]any
		h.must("GET", "/api/dashboard", nil, &d)
		return d
	}

	if s := check(); s.HTTPState != "up" || s.HTTPStatus != 200 || s.HTTPError != "" {
		t.Fatalf("first check: %+v", s)
	}
	// One failed check is not an outage yet.
	f.mu.Lock()
	f.frontStatus = 503
	f.mu.Unlock()
	if s := check(); s.HTTPState != "up" || s.HTTPError != "HTTP 503" {
		t.Fatalf("single failure: %+v", s)
	}
	if len(srv.Messages()) != 0 {
		t.Fatal("a single failed check already sent a mail")
	}
	if s := check(); s.HTTPState != "down" {
		t.Fatalf("second failure: %+v", s)
	}
	check()
	srv.Wait(1, 5*time.Second)
	time.Sleep(200 * time.Millisecond)
	if msgs := srv.Messages(); len(msgs) != 1 || msgs[0].Subject != "[Test] Nicht erreichbar: Alpha" || !strings.Contains(msgs[0].Body, "HTTP 503") {
		t.Fatalf("outage mail wrong: %+v", msgs)
	}
	if d := dash(); d["frontend_down"] != float64(1) || d["disturbed"] != float64(1) {
		t.Fatalf("dashboard does not show the outage: %+v", d)
	}
	f.mu.Lock()
	f.frontStatus = 404 // an error page is still a reachable site
	f.mu.Unlock()
	if s := check(); s.HTTPState != "up" {
		t.Fatalf("recovery: %+v", s)
	}
	if msgs := srv.Wait(2, 5*time.Second); len(msgs) != 2 || msgs[1].Subject != "[Test] Wieder erreichbar: Alpha" {
		t.Fatalf("recovery mail wrong: %+v", msgs)
	}
	if d := dash(); d["frontend_down"] != float64(0) {
		t.Fatalf("dashboard still shows the outage: %+v", d)
	}

	// Certificates: an expiring one is reported once, an untrusted one counts as a failure.
	front := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	front.TLS = &tls.Config{Certificates: []tls.Certificate{srv.Certificate()}}
	front.StartTLS()
	defer front.Close()
	tlsSite := h.site(id)
	tlsSite.URL = "https://localhost:" + strings.Split(front.URL, ":")[2]
	if s := h.app.CheckReachability(ctx, tlsSite); s.HTTPError == "" || !strings.HasPrefix(lang.Render(s.HTTPError), "Zertifikatsfehler") {
		t.Fatalf("untrusted certificate: %+v", s)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: srv.Roots}
	tr.Proxy = nil
	h.app.Probe.Transport = tr
	for i := 0; i < 2; i++ {
		tlsSite = h.site(id)
		tlsSite.URL = "https://localhost:" + strings.Split(front.URL, ":")[2]
		if s := h.app.CheckReachability(ctx, tlsSite); s.HTTPState != "up" || s.CertExpiresAt == 0 {
			t.Fatalf("trusted certificate: %+v", s)
		}
	}
	srv.Wait(3, 5*time.Second)
	time.Sleep(200 * time.Millisecond)
	if msgs := srv.Messages(); len(msgs) != 3 || msgs[2].Subject != "[Test] Zertifikat läuft ab: Alpha" {
		t.Fatalf("certificate mail wrong: %+v", msgs)
	}
	if d := dash(); d["cert_expiring"] != float64(1) {
		t.Fatalf("dashboard does not show the certificate: %+v", d)
	}

	// The interval and the switch are honoured.
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 10}, nil)
	checked := h.site(id).HTTPCheckedAt
	h.app.CheckDueSites(time.Now().Add(5 * time.Minute))
	if h.site(id).HTTPCheckedAt != checked {
		t.Fatal("checked before the interval passed")
	}
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": false}, nil)
	h.app.CheckDueSites(time.Now().Add(time.Hour))
	if s := h.site(id); s.HTTPCheckedAt != 0 || s.HTTPState != "" || s.CertExpiresAt != 0 {
		t.Fatalf("switching the check off must clear the results and stop checking: %+v", s)
	}
	if d := dash(); d["cert_expiring"] != float64(0) || d["disturbed"] != float64(0) {
		t.Fatalf("dashboard still shows results of the switched-off check: %+v", d)
	}
	if status, _ := h.call("PUT", "/api/settings/monitor", map[string]any{"interval": 0}, nil); status != 400 {
		t.Fatal("accepted interval 0")
	}

	// Failed jobs are reported; switched off, they are not.
	f.breakSig = true
	var job struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{id}}, &job)
	h.waitJob(job.ID)
	if msgs := srv.Wait(4, 5*time.Second); len(msgs) != 4 || !strings.HasPrefix(msgs[3].Subject, "[Test] Fehlgeschlagen: Inventar aktualisieren") {
		t.Fatalf("failure mail wrong: %+v", msgs)
	}
	h.must("POST", "/api/jobs/"+itoa(job.ID)+"/retry", map[string]any{}, nil)
	h.waitJob(job.ID)
	if msgs := srv.Wait(5, 5*time.Second); len(msgs) != 5 {
		t.Fatalf("a failed retry must be reported again, got %d mails", len(msgs))
	}
	h.must("PUT", "/api/settings/notify", map[string]any{"job_failed": false}, nil)
	h.must("POST", "/api/jobs", map[string]any{"action": "refresh", "site_ids": []string{id}}, &job)
	h.waitJob(job.ID)
	time.Sleep(300 * time.Millisecond)
	if n := len(srv.Messages()); n != 5 {
		t.Fatalf("mail although the event is switched off: %d", n)
	}
}

func TestExports(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	h.addSite(f, "=SUM(1;2)", 1, "stable")
	var group struct {
		ID int64 `json:"id"`
	}
	h.must("POST", "/api/groups", map[string]any{"name": "Privat"}, &group)
	f2 := newFakeSite(t)
	h.addSite(f2, "Beta \"Zwei\"", group.ID, "test")

	status, body := h.get("/api/export/sites.csv")
	if status != 200 || !strings.HasPrefix(body, "\xEF\xBB\xBFName;Adresse;Seitengruppe") || !strings.Contains(body, "'=SUM(1;2)") ||
		!strings.Contains(body, `"Beta ""Zwei"""`) || !strings.Contains(body, ";Test;Verbunden;6.8;") || strings.Count(body, "\r\n") != 3 {
		t.Fatalf("site export wrong (%d): %q", status, body)
	}
	status, body = h.get("/api/export/plugins.csv")
	if status != 200 || !strings.Contains(body, ";HELLO;hello;1.0;ja;") || strings.Count(body, "\r\n") != 3 {
		t.Fatalf("plugin export wrong (%d): %q", status, body)
	}
	status, body = h.get("/api/export/audit.csv")
	if status != 200 || !strings.Contains(body, ";admin;") || !strings.Contains(body, "site.confirm") {
		t.Fatalf("audit export wrong (%d): %q", status, body)
	}

	// Exports follow the same visibility rules as the lists.
	op := h.asOIDCUser("reader", auth.ComputeGrants(auth.Names("ops"), []store.RoleMapping{{ClaimValue: "ops", Right: "read", GroupID: &group.ID}}))
	if status, body = op.get("/api/export/sites.csv"); status != 200 || strings.Contains(body, "SUM") || !strings.Contains(body, "Beta") {
		t.Fatalf("restricted site export wrong: %q", body)
	}
	if status, body = op.get("/api/export/plugins.csv"); status != 200 || strings.Count(body, "\r\n") != 2 {
		t.Fatalf("restricted plugin export wrong: %q", body)
	}
	if status, _ = op.get("/api/export/audit.csv"); status != 403 {
		t.Fatalf("audit export for a non-admin: %d", status)
	}
	anon := &harness{t: t, app: h.app, srv: h.srv, client: &http.Client{}}
	if status, _ = anon.get("/api/export/sites.csv"); status != 401 {
		t.Fatalf("export without a session: %d", status)
	}
}

func itoa(n int64) string { return fmt.Sprintf("%d", n) }

// Inventories that have grown old are read again without anybody asking.
func TestInventoryIsRefreshedAutomatically(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	fresh, old, pull := newFakeSite(t), newFakeSite(t), newFakeSite(t)
	h.addSite(fresh, "Frisch", 1, "stable")
	oldID := h.addSite(old, "Alt", 1, "stable")
	h.addSite(pull, "Dritte", 1, "stable")
	base := func(f *fakeSite) int {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.reports
	}
	before := [3]int{base(fresh), base(old), base(pull)}
	now := time.Now()
	// Nothing is due yet.
	h.app.RefreshDueInventories(now)
	if got := [3]int{base(fresh), base(old), base(pull)}; got != before {
		t.Fatalf("fresh inventories read again: %v -> %v", before, got)
	}
	// Seven hours later all are due; one site is out of reach and is left alone for an hour.
	old.mu.Lock()
	old.wpVersion = "7.9.9"
	old.mu.Unlock()
	pull.srv.Close()
	later := now.Add(7 * time.Hour)
	h.app.RefreshDueInventories(later)
	var detail struct {
		Site struct {
			WPVersion string `json:"wp_version"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+oldID, nil, &detail)
	if base(fresh) != before[0]+1 || base(old) != before[1]+1 || detail.Site.WPVersion != "7.9.9" {
		t.Fatalf("due inventories: %v -> %d %d, version %q", before, base(fresh), base(old), detail.Site.WPVersion)
	}
	// Switched off: nothing happens, however old the reports are.
	h.must("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "off", "inventory_hours": 0}, nil)
	h.app.RefreshDueInventories(later.Add(48 * time.Hour))
	if base(fresh) != before[0]+1 {
		t.Fatal("inventory read although switched off")
	}
	if status, _ := h.call("PUT", "/api/settings/monitor", map[string]any{"enabled": true, "interval": 5, "probe": "off", "inventory_hours": 500}, nil); status != 400 {
		t.Fatalf("absurd interval accepted: %d", status)
	}
}

// A site that turns the Lighthouse server away is reported as that, not as a site that is down.
func TestReachabilityNamesRefusedConnections(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	srv := h.withMail()
	f := newFakeSite(t)
	id := h.addSite(f, "Alpha", 1, "stable")
	ctx := context.Background()
	if s := h.app.CheckReachability(ctx, h.site(id)); s.HTTPState != "up" {
		t.Fatalf("first check: %+v", s)
	}
	f.srv.Close() // nobody listens any more: the connection is refused
	h.app.CheckReachability(ctx, h.site(id))
	s := h.app.CheckReachability(ctx, h.site(id))
	if s.HTTPState != "down" || !strings.HasPrefix(lang.Render(s.HTTPError), "Verbindung abgelehnt (127.0.0.1:") {
		t.Fatalf("refused connection: %+v", s.HTTPError)
	}
	msgs := srv.Wait(1, 5*time.Second)
	if len(msgs) != 1 {
		t.Fatalf("mails: %d", len(msgs))
	}
	raw, _ := json.Marshal(msgs[0])
	if !strings.Contains(string(raw), "Kein Zugang: Alpha") || !strings.Contains(string(raw), "lehnt Verbindungen des Lighthouse-Servers ab") {
		t.Fatalf("mail: %s", raw)
	}
}

// Notifications through Microsoft 365: the application signs in with its secret, Microsoft Graph
// sends from the chosen mailbox. The secret is stored encrypted and never shown again.
