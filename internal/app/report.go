package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// Report is the inventory a site sends.
type Report struct {
	// SiteUID identifies the site for every instance (connector 0.24 and later).
	SiteUID string `json:"site_uid"`
	// Shared holds the notes the other instances of the site left on it.
	Shared []SharedEntry `json:"shared_security"`
	// Events are changes made on the site without Lighthouse and e-mails it reports instead of
	// sending them. They become notifications and are not kept with the report.
	Events []ReportEvent `json:"events"`
	// Activity says where the activity log of the site stands (connector 1.5.0); nil without the capability.
	Activity         *ActivityReport `json:"activity"`
	WPVersion        string          `json:"wp_version"`
	PHPVersion       string          `json:"php_version"`
	ConnectorVersion string          `json:"connector_version"`
	Capabilities     []string        `json:"capabilities"`
	CapsLocked       bool            `json:"caps_locked"`
	// Role is "secondary" when another instance is the primary one on the site. Connectors before
	// 0.13 know one instance only and report nothing.
	Role         string          `json:"role"`
	CoreUpdate   string          `json:"core_update"`
	Translations int             `json:"translation_updates"`
	Security     map[string]bool `json:"security"`
	SecurityInfo *SecurityInfo   `json:"security_info"`
	Scan         *ScanResult     `json:"security_scan"`
	// Backups: what the active backup plugins of the site record (connector 0.15).
	Backups []BackupTool `json:"backups"`
	// Proxy: the trusted proxies of the site and a proxy seen without being trusted (connector 0.22).
	Proxy *ProxyReport `json:"proxy"`
	// Headers: the security headers the connector sets (connector 0.36).
	Headers *HeadersReport `json:"headers"`
	Mode    string         `json:"mode"`
	// Recovery: fingerprint and use of the recovery key (connector 0.33, primary instance only).
	Recovery *RecoveryReport `json:"recovery"`
	// Rest: who uses the REST API of the site and whether visitors may (connector 0.47.1).
	Rest *RestReport `json:"rest"`
	// UpdateWatch: updates other code hides from WordPress and the age of the update data (connector 0.49).
	UpdateWatch *UpdateWatch `json:"update_watch"`
	// Comments: the comments of the site in numbers (connector 1.9).
	Comments *store.SiteComments `json:"comments"`
	Plugins  []struct {
		File    string `json:"file"`
		Slug    string `json:"slug"`
		Name    string `json:"name"`
		Version string `json:"version"`
		Active  bool   `json:"active"`
		Update  string `json:"update"`
		Source  string `json:"source"`
		// Modified is when the files of the plugin were last written, in seconds.
		Modified int64 `json:"modified"`
		// URI is the page the plugin names for itself (connector 0.40).
		URI string `json:"uri"`
	} `json:"plugins"`
	Themes []struct {
		Slug    string `json:"slug"`
		Name    string `json:"name"`
		Version string `json:"version"`
		Active  bool   `json:"active"`
		Update  string `json:"update"`
		// Source is "repository" or "foreign" from connector 0.30 on, otherwise empty.
		Source string `json:"source"`
	} `json:"themes"`
}

const (
	maxReportPlugins = 2000
	maxReportThemes  = 500
	// maxReportSize bounds what is kept of a report as it came.
	maxReportSize = 4 << 20
)

// reportText keeps a value a site reported to one line of bounded length.
func reportText(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	return truncateText(s, limit)
}

// RefreshSite fetches a fresh inventory from a site.
func (a *App) RefreshSite(ctx context.Context, site store.Site, actor string) error {
	return a.refreshSite(ctx, site, actor, false)
}

// refreshSite is RefreshSite; with scan the site checks its files first.
func (a *App) refreshSite(ctx context.Context, site store.Site, actor string, scan bool) error {
	if site.RemoteID != 0 {
		return a.remoteRefresh(ctx, site, actor)
	}
	if site.Mode == "pull" && site.Status == "paired" {
		return a.refreshPull(ctx, site, actor, scan)
	}
	var args map[string]any
	timeout := 60 * time.Second
	if scan {
		args, timeout = map[string]any{"scan": true}, 120*time.Second
	}
	data, err := a.SendCommand(ctx, site, "report", args, actor, timeout)
	if err != nil {
		a.Store.SetSiteError(site.ID, siteErrorText(err))
		return err
	}
	// Reports are stored in the order they were answered; one in flight waits for the other.
	mu := a.siteLock("report", site.ID)
	mu.Lock()
	defer mu.Unlock()
	return a.ProcessReport(site, data)
}

// ProcessReport stores an inventory report and derives update information.
func (a *App) ProcessReport(site store.Site, raw json.RawMessage) error {
	var rep Report
	if len(raw) > maxReportSize {
		return &CommandError{"BAD_REPORT", "@command.report_too_big"}
	}
	if err := json.Unmarshal(raw, &rep); err != nil || rep.WPVersion == "" {
		return &CommandError{"BAD_REPORT", "@command.report_incomplete"}
	}
	// A report is what the site says about itself. It is kept within sensible bounds so that a
	// site that was taken over cannot flood the database or the views with it.
	if len(rep.Plugins) > maxReportPlugins || len(rep.Themes) > maxReportThemes {
		return &CommandError{"BAD_REPORT", "@command.report_too_many"}
	}
	rep.WPVersion, rep.PHPVersion = reportText(rep.WPVersion, 40), reportText(rep.PHPVersion, 40)
	rep.ConnectorVersion, rep.CoreUpdate = reportText(rep.ConnectorVersion, 40), reportText(rep.CoreUpdate, 40)
	if rep.Translations < 0 || rep.Translations > 100000 {
		rep.Translations = 0
	}
	if len(rep.Capabilities) > 32 {
		rep.Capabilities = rep.Capabilities[:32]
	}
	index := a.repoIndexFor(site.Channel)[site.Channel]
	latest := index.latestPlugins
	plugins := make([]store.SitePlugin, 0, len(rep.Plugins))
	seenFiles := map[string]bool{}
	for _, p := range rep.Plugins {
		p.File, p.Slug, p.Name = reportText(p.File, 300), reportText(p.Slug, 200), reportText(p.Name, 200)
		p.Version, p.Update = reportText(p.Version, 60), reportText(p.Update, 60)
		if p.File == "" || seenFiles[p.File] {
			continue
		}
		seenFiles[p.File] = true
		if p.Source != "wporg" && p.Source != "other" && p.Source != "repository" && p.Source != SourceForeign {
			p.Source = "other"
		}
		// The connector belongs to the primary instance of the site.
		if p.Slug == ConnectorSlug && rep.Role == "secondary" {
			p.Source, p.Update = SourceForeign, ""
		}
		sp := store.SitePlugin{File: p.File, Slug: p.Slug, Name: p.Name, Version: p.Version, Active: p.Active, UpdateVersion: p.Update, Source: p.Source, ModifiedAt: max(p.Modified, 0), URI: pluginPage(p.URI)}
		if p.Source == SourceForeign {
			// Another instance delivered the plugin and keeps delivering it. An update can be started
			// from here; the site fetches the package there. The own repository does not apply.
		} else if v, ok := latest[p.Slug]; ok {
			// The repository is authoritative for plugins it contains.
			sp.Source, sp.UpdateVersion = "repository", ""
			if repo.CompareVersions(v.Version, p.Version) > 0 {
				sp.UpdateVersion = v.Version
			}
		} else if index.plugins[p.Slug] {
			sp.Source, sp.UpdateVersion = "repository", ""
		}
		plugins = append(plugins, sp)
	}
	themes := make([]store.SiteTheme, 0, len(rep.Themes))
	seenThemes := map[string]bool{}
	latestThemes, repoThemes := index.latestThemes, index.themes
	for _, t := range rep.Themes {
		t.Slug = reportText(t.Slug, 200)
		if t.Slug == "" || seenThemes[t.Slug] {
			continue
		}
		seenThemes[t.Slug] = true
		st := store.SiteTheme{Slug: t.Slug, Name: reportText(t.Name, 200), Version: reportText(t.Version, 60), Active: t.Active, UpdateVersion: reportText(t.Update, 60)}
		switch {
		case t.Source == SourceForeign:
			// Another instance delivered the theme; it is updated there.
			st.Source, st.UpdateVersion = SourceForeign, ""
		case repoThemes[t.Slug]:
			// The repository is authoritative for the themes it contains.
			st.Source, st.UpdateVersion = "repository", ""
			if v, ok := latestThemes[t.Slug]; ok && repo.CompareVersions(v.Version, st.Version) > 0 {
				st.UpdateVersion = v.Version
			}
		}
		themes = append(themes, st)
	}
	if rep.Capabilities == nil {
		rep.Capabilities = []string{}
	}
	meta := store.ReportMeta{
		WPVersion: rep.WPVersion, PHPVersion: rep.PHPVersion, ConnectorVersion: rep.ConnectorVersion, Caps: rep.Capabilities,
		// The findings are evaluated right after the report is stored; until then the old number stays.
		CoreUpdate: rep.CoreUpdate, Translations: rep.Translations, SecurityFindings: site.SecurityFindings,
		BackupTools: -1,
		SiteUID:     cleanUID(rep.SiteUID),
		Comments:    rep.Comments,
	}
	// A connector that knows backup plugins reports a list, empty when none is active.
	if rep.Backups != nil {
		if len(rep.Backups) > 20 {
			rep.Backups = rep.Backups[:20]
		}
		meta.BackupTools = len(rep.Backups)
		meta.BackupAt, meta.BackupBy = LatestBackup(rep.Backups)
		meta.BackupBy = reportText(meta.BackupBy, 60)
	}
	if rep.Mode == "push" || rep.Mode == "pull" {
		a.Store.SetSiteMode(site.ID, rep.Mode)
	}
	before := site.Comments
	if stored, err := a.Store.Site(site.ID); err == nil {
		before = stored.Comments
	}
	if err := a.Store.SaveReport(site.ID, string(storedReport(raw)), meta, plugins, themes); err != nil {
		return err
	}
	a.commentsWaiting(site, before, rep.Comments)
	a.siteEvents(site, rep.Events, rep.Activity != nil)
	if rep.Activity != nil {
		a.activityHead(site, rep.Activity.Head)
	}
	// The capabilities may have changed, and with them the sites that may be shown in a frame.
	a.forgetFrameSources()
	a.RecomputeSecurity(site.ID)
	if fresh, err := a.Store.Site(site.ID); err == nil {
		a.syncRecovery(fresh, rep.Recovery)
	}
	return nil
}

// RecomputeRepoUpdates refreshes the update flags of repository plugins on all sites.
// It runs after uploads, releases and deletions.
func (a *App) RecomputeRepoUpdates() {
	a.startRepositorySync()
	a.touchCatalog()
	sites, err := a.Store.Sites()
	if err != nil {
		return
	}
	channel := map[string]string{}
	remote := map[string]bool{}
	for _, s := range sites {
		channel[s.ID] = s.Channel
		remote[s.ID] = s.RemoteID != 0
	}
	index := a.repoIndexFor("test", "stable")
	latest := map[string]map[string]store.PluginVersion{"test": index["test"].latestPlugins, "stable": index["stable"].latestPlugins}
	slugs := index["test"].plugins
	installed, _ := a.Store.AllSitePlugins()
	for _, p := range installed {
		if remote[p.SiteID] || p.Source == SourceForeign {
			continue // the owning instance decides what counts as an update there
		}
		if !slugs[p.Slug] {
			if p.Source == "repository" {
				a.Store.SetPluginUpdateVersion(p.SiteID, p.File, "", "other")
			}
			continue
		}
		update := ""
		if v, ok := latest[channel[p.SiteID]][p.Slug]; ok && repo.CompareVersions(v.Version, p.Version) > 0 {
			update = v.Version
		}
		if update != p.UpdateVersion || p.Source != "repository" {
			a.Store.SetPluginUpdateVersion(p.SiteID, p.File, update, "repository")
		}
	}
	// The same for the themes of the repository.
	latestThemes := map[string]map[string]store.PluginVersion{"test": index["test"].latestThemes, "stable": index["stable"].latestThemes}
	themeSlugs := index["test"].themes
	themes, _ := a.Store.AllSiteThemes()
	for _, t := range themes {
		if remote[t.SiteID] || t.Source == SourceForeign {
			continue
		}
		if !themeSlugs[t.Slug] {
			if t.Source == "repository" {
				a.Store.SetThemeUpdateVersion(t.SiteID, t.Slug, "", "")
			}
			continue
		}
		update := ""
		if v, ok := latestThemes[channel[t.SiteID]][t.Slug]; ok && repo.CompareVersions(v.Version, t.Version) > 0 {
			update = v.Version
		}
		if update != t.UpdateVersion || t.Source != "repository" {
			a.Store.SetThemeUpdateVersion(t.SiteID, t.Slug, update, "repository")
		}
	}
}

// pluginPage keeps the page a plugin names for itself when it is a plain web address. The
// address comes from the site, so nothing else is passed on to be clicked.
func pluginPage(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) > 300 {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return u.String()
}

// HealthTest is one check of Site Health as a site reports it.
type HealthTest struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"` // good, recommended, critical
	Badge  string `json:"badge"`
	Text   string `json:"text"`
}

// ReportHealth is what a site says about its own state: when it looked and what it found.
type ReportHealth struct {
	At    int64        `json:"at"`
	Tests []HealthTest `json:"tests"`
}

const maxHealthTests = 60

var healthID = regexp.MustCompile(`^[a-z0-9_-]{1,60}$`)

// cleanHealth bounds what a site reports about its state: a limited number of checks, known
// results only, plain text of limited length, the worst results first.
func cleanHealth(raw json.RawMessage) ReportHealth {
	var in ReportHealth
	out := ReportHealth{Tests: []HealthTest{}}
	if json.Unmarshal(raw, &in) != nil {
		return out
	}
	out.At = max(in.At, 0)
	rank := map[string]int{"critical": 0, "recommended": 1, "good": 2}
	for _, t := range in.Tests {
		if _, known := rank[t.Status]; !known || !healthID.MatchString(t.ID) || len(out.Tests) >= maxHealthTests {
			continue
		}
		label := reportText(t.Label, 200)
		if label == "" {
			continue
		}
		out.Tests = append(out.Tests, HealthTest{ID: t.ID, Label: label, Status: t.Status, Badge: reportText(t.Badge, 40), Text: reportText(t.Text, 600)})
	}
	sort.SliceStable(out.Tests, func(i, j int) bool { return rank[out.Tests[i].Status] < rank[out.Tests[j].Status] })
	return out
}

// RestOwner is one plugin, theme or WordPress itself with the routes it registers.
type RestOwner struct {
	Owner      string   `json:"owner"`
	Kind       string   `json:"kind"`
	Name       string   `json:"name"`
	Namespaces []string `json:"namespaces"`
	Routes     int      `json:"routes"`
	Public     int      `json:"public"`
}

// RestReport is what a site says about the use of its REST API.
type RestReport struct {
	OnlySignedIn bool        `json:"only_signed_in"`
	Open         []string    `json:"open"`
	Owners       []RestOwner `json:"owners"`
}

// cleanRest bounds what a site reports about its REST API.
func cleanRest(raw json.RawMessage) RestReport {
	var in RestReport
	json.Unmarshal(raw, &in)
	out := RestReport{OnlySignedIn: in.OnlySignedIn, Open: []string{}, Owners: []RestOwner{}}
	for _, ns := range in.Open {
		if ns = reportText(ns, 80); ns != "" && len(out.Open) < 50 {
			out.Open = append(out.Open, ns)
		}
	}
	for _, o := range in.Owners {
		if len(out.Owners) >= 100 {
			break
		}
		owner := RestOwner{Owner: reportText(o.Owner, 120), Kind: reportText(o.Kind, 20), Name: reportText(o.Name, 100), Namespaces: []string{}, Routes: o.Routes, Public: o.Public}
		for _, ns := range o.Namespaces {
			if ns = reportText(ns, 80); ns != "" && len(owner.Namespaces) < 20 {
				owner.Namespaces = append(owner.Namespaces, ns)
			}
		}
		if owner.Name != "" {
			out.Owners = append(out.Owners, owner)
		}
	}
	return out
}

// storedReport is the report as it is kept: without the events of the site, which become
// notifications with their own retention, and with the state of the site bounded.
func storedReport(raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(`"events"`)) && !bytes.Contains(raw, []byte(`"health"`)) && !bytes.Contains(raw, []byte(`"rest"`)) {
		return raw
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	delete(fields, "events")
	if health, ok := fields["health"]; ok {
		fields["health"], _ = json.Marshal(cleanHealth(health))
	}
	if rest, ok := fields["rest"]; ok {
		fields["rest"], _ = json.Marshal(cleanRest(rest))
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

// UpdateWatch is what the connector finds when it compares the stored update data with what
// remains after the filters of other code.
type UpdateWatch struct {
	Hidden []struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"hidden"`
	By []string `json:"by"`
	// Age: seconds since the site last fetched update data, -1 when it never did.
	Age int64 `json:"age"`
}
