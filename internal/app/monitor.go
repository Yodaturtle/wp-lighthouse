package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"lighthouse/internal/gateway"
	"lighthouse/internal/lang"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"lighthouse/internal/auth"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// systemActor is the name under which automatic actions appear in the log.
const systemActor = "Lighthouse"

// Automatic update scopes of a site group.
var autoScopes = map[string]bool{"": true, "repo": true, "all": true, "all_core": true}

// CertWarnDays is how many days before its expiry a certificate is reported.
const CertWarnDays = 14

func newProbeClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true // every check sees a fresh connection and the current certificate
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = 15 * time.Second
	return &http.Client{
		Transport: tr,
		Timeout:   20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			// A site decides where it redirects to. Followed is only what stays with the site
			// (https, www, another path); anything else would let a site that was taken over
			// send this server to addresses of its choosing, internal ones included.
			if !sameSite(via[0].URL.Hostname(), req.URL.Hostname()) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

// sameSite reports whether two host names are the same site: equal, or differing only by "www.".
func sameSite(a, b string) bool {
	trim := func(h string) string { return strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(h, ".")), "www.") }
	return trim(a) == trim(b)
}

// monitor runs the automatic update policies and the reachability checks.
func (a *App) monitor() {
	defer a.workers.Done()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-a.stop:
			return
		case now := <-ticker.C:
			a.RunDuePolicies(now)
			a.RunDueBackups(now)
			// An unreachable coupled instance must not hold up the other checks.
			if a.syncing.TryLock() {
				a.workers.Add(1)
				go func() {
					defer a.workers.Done()
					defer a.syncing.Unlock()
					a.SyncDueRemotes(now)
				}()
			}
			a.expirePullItems(now)
			a.CheckDueSites(now)
			// Inventories that have grown old are read again; a slow site holds up nothing else.
			a.workers.Add(1)
			go func() {
				defer a.workers.Done()
				a.RefreshDueInventories(now)
			}()
			// The security checks talk to sites and to WordPress.org; they never hold up the rest.
			if a.securing.TryLock() {
				a.workers.Add(1)
				go func() {
					defer a.workers.Done()
					defer a.securing.Unlock()
					a.CheckDueSecurity(now)
				}()
			}
		}
	}
}

// InventoryHours is the age after which Lighthouse reads the inventory of a site again by
// itself; 0 switches that off. Without it the state shown is as old as the last action or
// the last report of the site itself, which comes twice a day.
func (a *App) InventoryHours() int {
	n, err := strconv.Atoi(a.Store.Setting("inventory_hours", "6"))
	if err != nil || n < 0 || n > 168 {
		return 6
	}
	return n
}

// Scopes of the general inventory period.
const (
	InventoryOwn = "own" // sites managed by this instance
	InventoryAll = "all" // sites of coupled instances as well
)

// InventoryScope tells which sites the general inventory period applies to.
func (a *App) InventoryScope() string {
	if a.Store.Setting("inventory_scope", "") == InventoryAll {
		return InventoryAll
	}
	return InventoryOwn
}

// InventoryPeriod is the age in hours after which the inventory of the site is read again; 0
// means never. A period of the site itself comes before the general one. Sites of coupled
// instances follow the general period only when the scope says so: their own instance reads
// them anyway.
func (a *App) InventoryPeriod(site store.Site) int {
	if site.InventoryHours >= 0 {
		return site.InventoryHours
	}
	if site.RemoteID != 0 && a.InventoryScope() != InventoryAll {
		return 0
	}
	return a.InventoryHours()
}

// MaxInventoryHours bounds the inventory periods.
const MaxInventoryHours = 168

// SetSiteInventoryHours stores the own inventory period of a site; -1 takes it back.
func (a *App) SetSiteInventoryHours(siteID string, hours int) error {
	if hours < -1 || hours > MaxInventoryHours {
		return Invalid("errors.inventory_hours_range")
	}
	if _, err := a.Store.Site(siteID); err != nil {
		return err
	}
	return a.Store.SetSiteInventoryHours(siteID, hours)
}

// RefreshDueInventories reads the inventory of the sites whose report is older than their
// period, a few per round. A site that does not answer is tried again after an hour. For a
// site of a coupled instance, that instance is asked to read it.
func (a *App) RefreshDueInventories(now time.Time) {
	if a.Paused() || !a.refreshing.TryLock() {
		return
	}
	defer a.refreshing.Unlock()
	sites, err := a.Store.Sites()
	if err != nil {
		return
	}
	if a.tried == nil {
		a.tried = map[string]int64{}
	}
	done := 0
	for _, site := range sites {
		hours := a.InventoryPeriod(site)
		if hours == 0 || site.Status != "paired" || site.ReportAt > now.Add(-time.Duration(hours)*time.Hour).Unix() || now.Unix()-a.tried[site.ID] < 3600 {
			continue
		}
		a.tried[site.ID] = now.Unix()
		if site.RemoteID != 0 {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			if err := a.remoteRefresh(ctx, site, systemActor); err != nil {
				a.Log.Warn("inventory of a coupled site not refreshed", "site", site.Name, "error", err.Error())
			}
			cancel()
		} else if site.Mode == "pull" {
			// The site fetches the request with its next poll; nobody waits for it here.
			a.queueReport(site, systemActor)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			a.RefreshSite(ctx, site, systemActor)
			cancel()
		}
		if done++; done >= 3 {
			return
		}
		select {
		case <-a.stop:
			return
		default:
		}
	}
}

// MonitorEnabled reports whether the public addresses of the sites are checked.
func (a *App) MonitorEnabled() bool { return a.Store.Setting("monitor_enabled", "1") == "1" }

// MonitorInterval is the time between two checks of a site.
func (a *App) MonitorInterval() time.Duration {
	n, _ := strconv.Atoi(a.Store.Setting("monitor_interval", "5"))
	if n < 1 || n > 60 {
		n = 5
	}
	return time.Duration(n) * time.Minute
}

// CheckDueSites checks every paired site whose last check is older than the interval.
func (a *App) CheckDueSites(now time.Time) {
	if !a.MonitorEnabled() {
		return
	}
	sites, err := a.Store.Sites()
	if err != nil {
		return
	}
	due := now.Add(-a.MonitorInterval()).Unix() + 5
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, site := range sites {
		// Sites of coupled instances are checked by the instance that owns them.
		if site.Status != "paired" || site.RemoteID != 0 || site.HTTPCheckedAt > due {
			continue
		}
		// Lighthouse may not reach a site in pull mode at all; it is watched through its polls.
		if site.Mode == "pull" {
			a.checkPolling(site, now)
			continue
		}
		select {
		case <-a.stop:
			wg.Wait()
			return
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(site store.Site) {
			defer func() { <-sem; wg.Done() }()
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			a.CheckReachability(ctx, site)
		}(site)
	}
	wg.Wait()
}

func probeError(err error) string {
	var ge *gateway.Error
	if errors.As(err, &ge) {
		return lang.Ref("monitor.gateway_failed", lang.Params{"name": ge.Gateway, "problem": gatewayProblem(err)})
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return "@monitor.timeout"
		}
		err = ue.Err
	}
	var certErr *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostErr x509.HostnameError
	if errors.As(err, &certErr) || errors.As(err, &unknownAuthority) || errors.As(err, &invalid) || errors.As(err, &hostErr) {
		return lang.Ref("monitor.certificate", lang.Params{"error": truncateText(err.Error(), 160)})
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "@monitor.dns"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "@monitor.timeout"
	}
	// What the network said, in plain words. The address shows which server was asked: the
	// check runs from the Lighthouse server, which may see another route than visitors do.
	var opErr *net.OpError
	withTarget := func(key, keyAt string) string {
		if errors.As(err, &opErr) && opErr.Addr != nil {
			return lang.Ref(keyAt, lang.Params{"address": opErr.Addr.String()})
		}
		return "@" + key
	}
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return withTarget("monitor.refused", "monitor.refused_at")
	case errors.Is(err, syscall.ECONNRESET), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return withTarget("monitor.reset", "monitor.reset_at")
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return withTarget("monitor.no_route", "monitor.no_route_at")
	}
	return lang.Ref("monitor.no_connection", lang.Params{"error": truncateText(err.Error(), 160)})
}

// keywordBytes is how much of a page is read when looking for the keyword of a site.
const keywordBytes = 2 << 20

// ProbeKeyword cleans the word a site has to show: one line of at most 100 characters.
func ProbeKeyword(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 100 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", Invalid("errors.probe_keyword_invalid")
	}
	return s, nil
}

// LockedOut reports whether a reachability problem means the site turns the Lighthouse server away.
func LockedOut(problem string) bool {
	for _, p := range []string{"@monitor.refused", "@monitor.no_route"} {
		if problem == p || strings.HasPrefix(problem, p+"_at ") {
			return true
		}
	}
	return false
}

func truncateText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// CheckReachability requests the public address of a site once, stores the result and
// reports changes. A site counts as down after two failed checks in a row.
func (a *App) CheckReachability(ctx context.Context, site store.Site) store.Site {
	now := time.Now()
	status, problem, certExpires := 0, "", int64(0)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, site.URL, nil)
	if err != nil {
		problem = "@monitor.bad_address"
	} else {
		req.Header.Set("User-Agent", "Lighthouse/"+a.Version+" (reachability check)")
		resp, err := a.Probe.Do(req)
		if err != nil {
			problem = probeError(err)
		} else {
			found := true
			if site.ProbeKeyword != "" {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, keywordBytes))
				found = strings.Contains(strings.ToLower(string(body)), strings.ToLower(site.ProbeKeyword))
			} else {
				io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			}
			resp.Body.Close()
			status = resp.StatusCode
			if resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
				certExpires = resp.TLS.PeerCertificates[0].NotAfter.Unix()
			}
			if status >= 500 {
				problem = fmt.Sprintf("HTTP %d", status)
			} else if !found {
				problem = lang.Ref("monitor.keyword_missing", lang.Params{"keyword": site.ProbeKeyword})
			}
		}
	}
	previous := site.HTTPState
	site.HTTPStatus, site.HTTPError, site.HTTPCheckedAt = status, problem, now.Unix()
	site.HTTPMillis = int(time.Since(now).Milliseconds())
	if problem == "" {
		site.CertExpiresAt = certExpires
		site.HTTPFails = 0
		if previous != "up" {
			downSince := site.HTTPSince
			site.HTTPState, site.HTTPSince = "up", now.Unix()
			if previous == "down" {
				a.Store.Audit(systemActor, "", "site.up", site.Name, "@auditlog.reachable_again")
				a.notifySite(EventReach, LevelOK, site, lang.T("mail_texts.reach_up_subject", lang.Params{"site": site.Name}),
					lang.T("mail_texts.reach_up_body", lang.Params{"site": site.Name, "url": site.URL, "duration": humanDuration(now.Sub(time.Unix(downSince, 0)))}))
			}
		}
		if days := int(time.Until(time.Unix(certExpires, 0)).Hours() / 24); certExpires > 0 && days < CertWarnDays && site.CertWarnedFor != certExpires {
			site.CertWarnedFor = certExpires
			when := lang.Date(time.Unix(certExpires, 0))
			a.Store.Audit(systemActor, "", "site.certificate", site.Name, lang.Ref("auditlog.certificate", lang.Params{"date": when}))
			a.notifySite(EventReach, LevelWarn, site, lang.T("mail_texts.cert_subject", lang.Params{"site": site.Name}),
				lang.T("mail_texts.cert_body", lang.Params{"site": site.Name, "url": site.URL, "date": when}))
		}
	} else {
		site.HTTPFails++
		if site.HTTPFails >= 2 && previous != "down" {
			site.HTTPState, site.HTTPSince = "down", now.Unix()
			a.Store.Audit(systemActor, "", "site.down", site.Name, problem)
			params := lang.Params{"site": site.Name, "url": site.URL, "problem": problem}
			subject, text := lang.T("mail_texts.reach_down_subject", params), lang.T("mail_texts.reach_down_body", params)
			if LockedOut(problem) {
				// The other side turns the Lighthouse server away; that says nothing about visitors.
				subject = lang.T("mail_texts.locked_out_subject", params)
				text = lang.T("mail_texts.locked_out_body", params)
			}
			a.notifySite(EventReach, LevelError, site, subject, text)
		}
	}
	a.Store.SaveReachability(site)
	return site
}

func humanDuration(d time.Duration) string {
	switch {
	case d < 2*time.Minute:
		return lang.T("monitor.duration_short", nil)
	case d < 2*time.Hour:
		return lang.T("monitor.duration_minutes", lang.Params{"count": int(d.Minutes())})
	case d < 48*time.Hour:
		return lang.T("monitor.duration_hours", lang.Params{"count": int(d.Hours())})
	}
	return lang.T("monitor.duration_days", lang.Params{"count": int(d.Hours() / 24)})
}

// ---- automatic updates -------------------------------------------------------

// LastSlot returns the most recent scheduled time of a policy that is not after now.
// A weekday of -1 means every day.
func LastSlot(now time.Time, weekday, hour int) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	if t.After(now) {
		t = t.AddDate(0, 0, -1)
	}
	for weekday >= 0 && weekday <= 6 && int(t.Weekday()) != weekday {
		t = t.AddDate(0, 0, -1)
	}
	return t
}

// SetGroupPolicy validates and stores the automatic update policy of a site group.
func (a *App) SetGroupPolicy(group store.SiteGroup, scope string, weekday, hour int, actor, ip string) error {
	if !autoScopes[scope] || weekday < -1 || weekday > 6 || hour < 0 || hour > 23 {
		return Invalid("errors.auto_update_invalid")
	}
	if scope == group.AutoScope && weekday == group.AutoWeekday && hour == group.AutoHour {
		return nil
	}
	if err := a.Store.SetGroupPolicy(group.ID, scope, weekday, hour); err != nil {
		return err
	}
	detail := "@auditlog.auto_off"
	if scope != "" {
		day := "@auditlog.daily"
		if weekday >= 0 {
			day = "@" + []string{"auditlog.weekday_0", "auditlog.weekday_1", "auditlog.weekday_2", "auditlog.weekday_3", "auditlog.weekday_4", "auditlog.weekday_5", "auditlog.weekday_6"}[weekday]
		}
		detail = lang.Ref("auditlog.auto_on", lang.Params{"scope": scope, "day": day, "hour": fmt.Sprintf("%02d", hour)})
	}
	a.Store.Audit(actor, ip, "group.policy", group.Name, detail)
	return nil
}

// RunDuePolicies starts the automatic updates of every group whose slot has come.
// A slot that was missed by more than three hours waits for the next one.
func (a *App) RunDuePolicies(now time.Time) {
	groups, err := a.Store.Groups()
	if err != nil {
		return
	}
	for _, g := range groups {
		if g.AutoScope == "" {
			continue
		}
		slot := LastSlot(now, g.AutoWeekday, g.AutoHour)
		if now.Sub(slot) > 3*time.Hour || !a.Store.ClaimGroupRun(g.ID, slot.Unix()) {
			continue
		}
		a.workers.Add(1)
		go func(g store.SiteGroup) {
			defer a.workers.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			if _, err := a.RunAutoUpdate(ctx, g, systemActor); err != nil {
				a.Store.Audit(systemActor, "", "auto.skipped", g.Name, err.Error())
			}
		}(g)
	}
}

// RunAutoUpdate refreshes the inventory of the group's sites and creates one job with all
// updates the policy covers. It returns 0 when there is nothing to do.
func (a *App) RunAutoUpdate(ctx context.Context, group store.SiteGroup, actor string) (int64, error) {
	if group.AutoScope == "" {
		return 0, Invalid("errors.auto_update_none")
	}
	if a.Paused() {
		return 0, Fail(http.StatusConflict, "PAUSED", "errors.paused")
	}
	all, err := a.Store.Sites()
	if err != nil {
		return 0, err
	}
	var ids []string
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, site := range all {
		// Sites of coupled instances follow the policies of the instance that owns them.
		if site.GroupID != group.ID || site.RemoteID != 0 || site.Status != "paired" || !SiteHasCap(site, protocol.CapUpdates) {
			continue
		}
		ids = append(ids, site.ID)
		wg.Add(1)
		go func(site store.Site) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			// A site that cannot be refreshed keeps its last known inventory; its updates then fail visibly in the job.
			// A site in pull mode sends its inventory with its polls anyway.
			if site.Mode != "pull" {
				a.RefreshSite(ctx, site, actor)
			}
		}(site)
	}
	wg.Wait()
	if len(ids) == 0 {
		a.Store.Audit(actor, "", "auto.update", group.Name, "@auditlog.auto_no_sites")
		return 0, nil
	}
	plan, err := a.PlanJob(JobRequest{Action: "update.all", SiteIDs: ids, Scope: group.AutoScope}, actor, auth.AdminGrants())
	if err != nil {
		a.Store.Audit(actor, "", "auto.update", group.Name, "@auditlog.auto_no_updates")
		return 0, nil
	}
	plan.Kind, plan.Title = "auto.update", "Automatische Updates: "+group.Name
	return a.CreateJob(plan, actor, "")
}
