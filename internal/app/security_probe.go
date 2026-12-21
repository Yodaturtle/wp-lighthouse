package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
	"lighthouse/internal/wporg"
)

/* ----------------------------------------------------------- checks from outside */

// How Lighthouse looks at a site from outside.
//   - gentle: one request for the start page, as a visitor would send it.
//   - standard: also three addresses every WordPress serves anyway (xmlrpc.php with a plain
//     GET, the list of users of the REST API, the author page), to confirm from outside what
//     the site reports from inside.
//   - full: formerly also what only an attacker asks for; protection systems of hosting
//     providers took that for a scan and blocked the Lighthouse server. It now means standard:
//     the connector looks at copies of wp-config.php, the debug log and the listing of the
//     uploads from inside.
const (
	ProbeOff      = "off"
	ProbeGentle   = "gentle"
	ProbeStandard = "standard"
	ProbeFull     = "full"
)

func validProbeMode(mode string) bool {
	return mode == ProbeOff || mode == ProbeGentle || mode == ProbeStandard || mode == ProbeFull
}

// NormalizeProbeMode turns the former full look into the standard one: what it asked for in
// addition the connector looks at from inside.
func NormalizeProbeMode(mode string) string {
	if mode == ProbeFull {
		return ProbeStandard
	}
	return mode
}

// SecurityProbeMode returns the chosen way of looking from outside.
func (a *App) SecurityProbeMode() string {
	if mode := a.Store.Setting("security_probe_mode", ""); validProbeMode(mode) {
		return NormalizeProbeMode(mode)
	}
	// Nothing chosen yet: switched off (from before the choice existed) stays off, otherwise the standard look.
	if a.Store.Setting("security_probe", "1") == "0" {
		return ProbeOff
	}
	return ProbeStandard
}

// SetProbeModeCheck reports whether mode names a way of looking from outside.
func SetProbeModeCheck(mode string) error {
	if !validProbeMode(mode) {
		return Invalid("errors.probe_mode_unknown")
	}
	return nil
}

// SetSecurityProbeMode stores the way of looking from outside.
func (a *App) SetSecurityProbeMode(mode string) error {
	if !validProbeMode(mode) {
		return Invalid("errors.probe_mode_unknown")
	}
	return a.Store.SetSetting("security_probe_mode", NormalizeProbeMode(mode))
}

// SecurityProbeEnabled reports whether sites are checked from outside.
func (a *App) SecurityProbeEnabled() bool { return a.SecurityProbeMode() != ProbeOff }

// ProbeModeOf returns how one site is looked at: its own choice, otherwise the newest choice
// another instance left on the site, otherwise that of the instance.
func (a *App) ProbeModeOf(site store.Site) string {
	mode, _ := a.ProbeModeFrom(site)
	return mode
}

// ProbeModeFrom is ProbeModeOf with the other instance the choice comes from, if any.
func (a *App) ProbeModeFrom(site store.Site) (mode, instance string) {
	if validProbeMode(site.ProbeMode) {
		return NormalizeProbeMode(site.ProbeMode), ""
	}
	if mode, instance := foreignProbe(reportOf(site)); mode != "" {
		return NormalizeProbeMode(mode), instance
	}
	return a.SecurityProbeMode(), ""
}

// ProbeSite looks at the public address of a site the way a visitor could. It reads
// nothing that needs a sign-in and sends no sign-in attempts. Without full it stops after
// the start page.
func (a *App) ProbeSite(ctx context.Context, site store.Site, info *SecurityInfo, level string) ProbeResult {
	if level == ProbeFull {
		// Formerly the look that also asked for the places only attackers ask for; the connector
		// looks at those from inside now.
		level = ProbeStandard
	}
	res := ProbeResult{At: a.Clock().Unix(), Level: level}
	base, err := parseHTTPURL(site.URL)
	if err != nil {
		return res
	}
	root := strings.TrimRight(base.String(), "/")
	noRedirect := *a.Probe
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	final := ""
	fetch := func(client *http.Client, method, target, body string, limit int64) (int, http.Header, string) {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, target, rd)
		if err != nil {
			return 0, nil, ""
		}
		req.Header.Set("User-Agent", "Lighthouse/"+a.Version+" (security check)")
		if body != "" {
			req.Header.Set("Content-Type", "text/xml")
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, ""
		}
		defer resp.Body.Close()
		if resp.Request != nil && resp.Request.URL != nil {
			final = resp.Request.URL.String()
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, limit))
		return resp.StatusCode, resp.Header, string(raw)
	}

	status, header, _ := fetch(a.Probe, http.MethodGet, root+"/", "", 64<<10)
	if status == 0 || status >= 500 {
		return res
	}
	res.Reachable = true
	// The headers count where the start page ends up: an address with http that leads to https
	// is judged by the answer over https, HSTS included.
	res.Checked = final
	res.HTTPS = base.Scheme == "https" || strings.HasPrefix(final, "https://")
	res.HeaderValues = map[string]string{}
	for _, h := range securityHeaders {
		if v := strings.Join(header.Values(h.Name), ", "); v != "" {
			res.HeaderValues[h.Name] = truncateText(v, 300)
		}
	}
	if csp := header.Get("Content-Security-Policy"); strings.Contains(strings.ToLower(csp), "frame-ancestors") {
		res.HeaderValues["Content-Security-Policy"] = truncateText(csp, 300)
	}
	if res.HTTPS && !validHSTS(header.Get("Strict-Transport-Security")) {
		res.MissingHeaders = append(res.MissingHeaders, "Strict-Transport-Security")
	}
	if !hasToken(header.Values("X-Content-Type-Options"), "nosniff") {
		res.MissingHeaders = append(res.MissingHeaders, "X-Content-Type-Options")
	}
	if header.Get("X-Frame-Options") == "" && !strings.Contains(strings.ToLower(header.Get("Content-Security-Policy")), "frame-ancestors") {
		res.MissingHeaders = append(res.MissingHeaders, "X-Frame-Options")
	}
	if strings.TrimSpace(header.Get("Referrer-Policy")) == "" {
		res.MissingHeaders = append(res.MissingHeaders, "Referrer-Policy")
	}
	if strings.TrimSpace(header.Get("Permissions-Policy")) == "" {
		res.MissingHeaders = append(res.MissingHeaders, "Permissions-Policy")
	}
	if level == ProbeGentle {
		return res
	}

	// XML-RPC: WordPress answers a plain GET with "accepts POST requests only". That shows the
	// address is served without calling anything.
	status, _, body := fetch(&noRedirect, http.MethodGet, root+"/xmlrpc.php", "", 4<<10)
	res.XMLRPC = status == http.StatusMethodNotAllowed && strings.Contains(body, "XML-RPC server accepts POST requests only")

	for _, path := range []string{"/wp-json/wp/v2/users?per_page=100", "/?rest_route=/wp/v2/users&per_page=100"} {
		status, _, body = fetch(a.Probe, http.MethodGet, root+path, "", 1<<20)
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			// A clear refusal answers the question; asking the other address as well would only
			// add a second refused request, which protection systems of hosting providers count.
			break
		}
		if status != http.StatusOK {
			continue
		}
		var users []struct {
			Slug string `json:"slug"`
		}
		if json.Unmarshal([]byte(body), &users) == nil {
			for _, u := range users {
				if u.Slug != "" {
					res.RestUsers++
				}
			}
		}
		break
	}

	status, header, _ = fetch(&noRedirect, http.MethodGet, root+"/?author=1", "", 4<<10)
	res.AuthorEnum = status >= 300 && status < 400 && strings.Contains(header.Get("Location"), "/author/")
	return res
}

// validHSTS reports whether an HSTS header asks the browser to keep to HTTPS: a max-age above
// zero. "max-age=0" switches HSTS off.
func validHSTS(v string) bool {
	// A header set twice arrives as "max-age=…, max-age=…"; the browser keeps the first.
	v, _, _ = strings.Cut(v, ",")
	for _, part := range strings.Split(v, ";") {
		name, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), "max-age") {
			continue
		}
		n, err := strconv.ParseInt(strings.Trim(strings.TrimSpace(value), `"`), 10, 64)
		return err == nil && n > 0
	}
	return false
}

// hasToken reports whether one of the comma-separated values of a header is the token.
func hasToken(values []string, token string) bool {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// runProbe checks a site from outside, stores the result and evaluates the site again.
func (a *App) runProbe(ctx context.Context, site store.Site) {
	var rep Report
	json.Unmarshal([]byte(site.Report), &rep)
	res := a.ProbeSite(ctx, site, rep.SecurityInfo, a.ProbeModeOf(site))
	raw, _ := json.Marshal(res)
	a.Store.SaveProbe(site.ID, string(raw), res.At)
	a.RecomputeSecurity(site.ID)
}

// SecurityHour is the hour of the day from which the daily security check runs.
func (a *App) SecurityHour() int {
	n, err := strconv.Atoi(a.Store.Setting("security_hour", "3"))
	if err != nil || n < 0 || n > 23 {
		return 3
	}
	return n
}

// securityDue returns the moment since which a site must have been checked: the last time
// the chosen hour struck. A check that is older is due.
func (a *App) securityDue(now time.Time) int64 {
	now = now.In(time.Local)
	at := time.Date(now.Year(), now.Month(), now.Day(), a.SecurityHour(), 0, 0, 0, time.Local)
	if now.Before(at) {
		at = at.AddDate(0, 0, -1)
	}
	return at.Unix()
}

// CheckDueSecurity runs the daily checks: a few sites per round from outside, and the
// state of the installed WordPress.org plugins.
func (a *App) CheckDueSecurity(now time.Time) {
	// The advisories come first: reading them is cheap, and the checks of the sites below can take minutes.
	a.syncAdvisoriesDue(a.Clock())
	a.syncPluginVulnsDue(a.Clock())
	a.RefreshPrivacyDue(a.Clock())
	sites, err := a.Store.Sites()
	if err != nil {
		return
	}
	states, _ := a.Store.AllSiteSecurity()
	// Once a day, from the chosen hour of the night on (time of the server).
	due := a.securityDue(now)
	checked := 0
	for _, site := range sites {
		if site.Status != "paired" || site.RemoteID != 0 || site.Report == "" || states[site.ID].ProbeAt >= due {
			continue
		}
		if a.ProbeModeOf(site) == ProbeOff || !a.SecurityOn(site) {
			// Without the checks from outside the site is still evaluated once a day.
			a.Store.TouchProbe(site.ID, a.Clock().Unix())
			a.RecomputeSecurity(site.ID)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		a.runProbe(ctx, site)
		cancel()
		if checked++; checked >= 2 {
			break
		}
	}
	if a.refreshWPOrgStatus(now, 15) {
		for _, site := range sites {
			if site.RemoteID == 0 {
				a.RecomputeSecurity(site.ID)
			}
		}
	}
}

// refreshWPOrgStatus asks WordPress.org about plugins whose state is older than a day.
// It reports whether anything changed.
func (a *App) refreshWPOrgStatus(now time.Time, limit int) bool {
	slugs, err := a.Store.WPOrgSlugs()
	if err != nil || len(slugs) == 0 {
		return false
	}
	known, _ := a.Store.WPOrgStatuses()
	due := now.Add(-securityInterval).Unix()
	changed := false
	for _, slug := range slugs {
		old, ok := known[slug]
		if ok && old.CheckedAt > due {
			continue
		}
		if limit--; limit < 0 {
			break
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		st, err := a.WPOrg.Status(ctx, slug)
		cancel()
		next := store.WPOrgStatus{Slug: slug}
		switch {
		case errors.Is(err, wporg.ErrNotFound):
			// Not in the directory at all: nothing to say about it.
		case err != nil:
			if !ok {
				continue // try again in the next round
			}
			next = old // keep what is known, ask again tomorrow
		default:
			next.Closed = st.Closed
			if !st.LastUpdated.IsZero() {
				next.LastUpdated = st.LastUpdated.Unix()
			}
			if st.Closed {
				next.Reason = closeReasons[st.Reason]
				if next.Reason == "" {
					next.Reason = st.ReasonText
				}
				if st.ClosedDate != "" {
					if t, err := time.Parse("2006-01-02", st.ClosedDate); err == nil {
						next.Reason = lang.Ref("checks.closed_on", lang.Params{"reason": next.Reason, "date": lang.Date(t)})
					}
				}
			}
		}
		if !ok || old.Closed != next.Closed || old.LastUpdated != next.LastUpdated || old.Reason != next.Reason {
			changed = true
		}
		a.Store.SaveWPOrgStatus(next)
	}
	return changed
}

// SecurityCheckNow checks a site right away: from outside, and with a fresh file check
// on the site when its connector supports that.
func (a *App) SecurityCheckNow(ctx context.Context, site store.Site, actor string) (string, error) {
	if site.RemoteID != 0 {
		ri, err := a.remoteOf(site)
		if err != nil {
			return "", err
		}
		var out struct {
			Message string `json:"message"`
		}
		if err := a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/security/check", map[string]any{}, &out, actor); err != nil {
			if e, ok := remoteTooOld(err, ri).(*Error); ok && e.Code == "REMOTE_TOO_OLD" {
				// An instance that cannot be asked for a scan yet still reports its inventory.
				if rerr := a.remoteRefresh(ctx, site, actor); rerr != nil {
					return "", rerr
				}
				return lang.Ref("checks.scan_remote_old", lang.Params{"name": ri.Name}), nil
			}
			return "", err
		}
		a.syncRemote(ctx, ri, site.RemoteSiteID)
		return out.Message, nil
	}
	if site.Status != "paired" {
		return "", Fail(http.StatusConflict, "NOT_PAIRED", "errors.site_not_paired")
	}
	message := "@checks.scan_done"
	scan := repo.CompareVersions(site.ConnectorVersion, ScanMinConnector) >= 0
	err := a.refreshSite(ctx, site, actor, scan)
	var ce *CommandError
	switch {
	case errors.As(err, &ce) && ce.Code == "QUEUED":
		message = "@checks.scan_outside_queued"
	case err != nil:
		message = lang.Ref("checks.scan_outside_only", lang.Params{"error": err.Error()})
	case !scan:
		message = lang.Ref("checks.scan_no_files", lang.Params{"min": ScanMinConnector})
	}
	if fresh, ferr := a.Store.Site(site.ID); ferr == nil {
		site = fresh
	}
	if !a.SecurityOn(site) && err == nil {
		message = "@checks.scan_security_off"
	}
	if a.ProbeModeOf(site) != ProbeOff && a.SecurityOn(site) {
		a.runProbe(ctx, site)
	} else {
		// A result of an earlier look must not linger once the look is switched off for this site.
		a.Store.SaveProbe(site.ID, "")
		a.RecomputeSecurity(site.ID)
	}
	return message, nil
}

// findingAlertEvery is the shortest time between two alerts about the same finding of one site.
const findingAlertEvery = 24 * time.Hour

// alertDue reports whether an alert about a finding of a site may go out now, and notes it.
func (a *App) alertDue(siteID, key string) bool {
	a.alertMu.Lock()
	defer a.alertMu.Unlock()
	now := a.Clock()
	if a.alerted == nil {
		a.alerted = map[string]time.Time{}
	}
	// What is long past is dropped, so the notes do not grow without end.
	if len(a.alerted) > 5000 {
		for k, at := range a.alerted {
			if now.Sub(at) >= findingAlertEvery {
				delete(a.alerted, k)
			}
		}
	}
	id := siteID + "|" + key
	if last, ok := a.alerted[id]; ok && now.Sub(last) < findingAlertEvery {
		return false
	}
	a.alerted[id] = now
	return true
}
