package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"strconv"
	"sync"
	"time"

	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
	"lighthouse/internal/wpvuln"
)

// Known vulnerabilities of the installed plugins, read from the WPVulnerability database.
// The database is asked per plugin, so the slugs of the plugins leave the instance. That is
// why this source is switched on separately and only ever asks about plugins that come from
// WordPress.org: what was installed from the own repository or from elsewhere is not named.

const (
	pluginVulnPrefix   = "WPV-"
	pluginVulnInterval = 24 * time.Hour
	pluginVulnRetry    = time.Hour
	pluginVulnBatch    = 15 // lookups per round
	pluginVulnIDLength = 12 // characters of the identifier that name an entry
)

// SourceWPOrg marks a plugin a site got from WordPress.org.
const SourceWPOrg = "wporg"

type pluginVulnCache struct {
	mu     sync.Mutex
	loaded bool
	bySlug map[string][]wpvuln.Vulnerability
}

func (c *pluginVulnCache) invalidate() {
	c.mu.Lock()
	c.loaded, c.bySlug = false, nil
	c.mu.Unlock()
}

// cachedPluginVulns returns the stored vulnerabilities by plugin; they are read from the
// database once and again after a run changed them.
func (a *App) cachedPluginVulns() map[string][]wpvuln.Vulnerability {
	c := &a.pluginVulns
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded {
		return c.bySlug
	}
	rows, err := a.Store.PluginVulns()
	if err != nil {
		return nil
	}
	out := make(map[string][]wpvuln.Vulnerability, len(rows))
	for slug, list := range rows {
		for _, data := range list {
			var v wpvuln.Vulnerability
			if json.Unmarshal([]byte(data), &v) == nil && v.ID != "" {
				out[slug] = append(out[slug], v)
			}
		}
	}
	c.loaded, c.bySlug = true, out
	return out
}

func pluginVulnName(v wpvuln.Vulnerability) string {
	id := v.ID
	if len(id) > pluginVulnIDLength {
		id = id[:pluginVulnIDLength]
	}
	return pluginVulnPrefix + id
}

// PluginVulnByName finds a stored vulnerability by the name its findings carry.
func (a *App) PluginVulnByName(name string) (wpvuln.Vulnerability, bool) {
	for _, list := range a.cachedPluginVulns() {
		for _, v := range list {
			if pluginVulnName(v) == name {
				return v, true
			}
		}
	}
	return wpvuln.Vulnerability{}, false
}

// PluginVulnState is the state of the lookups.
type PluginVulnState struct {
	Enabled bool   `json:"enabled"`
	Plugins int    `json:"plugins"` // plugins from WordPress.org on the own sites
	Checked int    `json:"checked"` // of these, looked up successfully
	Known   int    `json:"known"`   // stored vulnerabilities, of any version
	LastRun int64  `json:"last_run"`
	Error   string `json:"error"`
}

// PluginVulnState returns the state of the lookups.
func (a *App) PluginVulnState() PluginVulnState {
	st := PluginVulnState{Enabled: a.AdvisorySettings().Plugins, Error: a.Store.Setting("plugin_vulns_error", "")}
	st.LastRun, _ = strconv.ParseInt(a.Store.Setting("plugin_vulns_run_at", "0"), 10, 64)
	if !st.Enabled {
		return st
	}
	slugs, _ := a.Store.VulnSlugs()
	checks, _ := a.Store.PluginVulnChecks()
	for _, slug := range slugs {
		if !wpvuln.ValidSlug(slug) {
			continue
		}
		st.Plugins++
		if c, ok := checks[slug]; ok && !c.Failed {
			st.Checked++
		}
	}
	for _, list := range a.cachedPluginVulns() {
		st.Known += len(list)
	}
	return st
}

// resetPluginVulns forgets everything read from the database.
func (a *App) resetPluginVulns() {
	a.Store.ClearPluginVulns()
	for _, k := range []string{"plugin_vulns_run_at", "plugin_vulns_error", "plugin_vulns_ready"} {
		a.Store.SetSetting(k, "")
	}
	a.pluginVulns.invalidate()
	a.recomputeOwnSites(true)
}

// SyncPluginVulns looks up the plugins whose answer is older than a day, at most limit of
// them. It reports whether anything changed for the sites.
func (a *App) SyncPluginVulns(ctx context.Context, now time.Time, limit int) bool {
	if !a.AdvisorySettings().Plugins {
		return false
	}
	slugs, err := a.Store.VulnSlugs()
	if err != nil {
		return false
	}
	checks, _ := a.Store.PluginVulnChecks()
	changed := a.Store.PrunePluginVulns(slugs)
	problem, unasked := "", 0
	for _, slug := range slugs {
		if !wpvuln.ValidSlug(slug) {
			continue
		}
		wait := pluginVulnInterval
		c, known := checks[slug]
		if c.Failed {
			wait = pluginVulnRetry
		}
		if known && now.Unix()-c.CheckedAt < int64(wait.Seconds()) {
			continue
		}
		if limit <= 0 || ctx.Err() != nil {
			if !known {
				unasked++
			}
			continue
		}
		limit--
		one, cancel := context.WithTimeout(ctx, 20*time.Second)
		plugin, err := a.WPVuln.Plugin(one, slug)
		cancel()
		if err != nil {
			// What is stored stays; the database is asked again later, not in the next round.
			problem = err.Error()
			a.Store.MarkPluginVulnFailed(slug, now.Unix())
			continue
		}
		byID := make(map[string]string, len(plugin.Vulns))
		for _, v := range plugin.Vulns {
			if data, err := json.Marshal(v); err == nil {
				byID[v.ID] = string(data)
			}
		}
		if diff, err := a.Store.SavePluginVulns(slug, byID, now.Unix()); err == nil && diff {
			changed = true
		}
	}
	a.Store.SetSetting("plugin_vulns_run_at", strconv.FormatInt(now.Unix(), 10))
	a.Store.SetSetting("plugin_vulns_error", problem)
	// Until every plugin has been looked up once, what turns up is the past, not news.
	first := a.Store.Setting("plugin_vulns_ready", "") != "1"
	if first && unasked == 0 {
		a.Store.SetSetting("plugin_vulns_ready", "1")
	}
	if !changed {
		return false
	}
	a.pluginVulns.invalidate()
	a.recomputeOwnSites(first)
	return true
}

// syncPluginVulnsDue runs the lookups of a round.
func (a *App) syncPluginVulnsDue(now time.Time) {
	if !a.AdvisorySettings().Plugins || !a.VulnsEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a.SyncPluginVulns(ctx, now, pluginVulnBatch)
}

func pluginVulnSeverity(s string) string {
	switch s {
	case "critical", "high":
		return SevHigh
	case "low":
		return SevLow
	}
	// Without a rating the entry is not played down.
	return SevMedium
}

// matchPluginVulns compares the vulnerabilities with the plugin versions of a site. Entries
// whose CVE number an advisory already reported for this site are left out.
func matchPluginVulns(site store.Site, plugins []store.SitePlugin, vulns map[string][]wpvuln.Vulnerability, reported map[string]bool) []Finding {
	var out []Finding
	seen := map[string]bool{}
	for _, pl := range plugins {
		if pl.Source != SourceWPOrg {
			continue
		}
	next:
		for _, v := range vulns[pl.Slug] {
			if !v.Affects(pl.Version) {
				continue
			}
			for _, cve := range v.CVEs {
				if reported[cve] {
					continue next
				}
			}
			key := advisoryPrefix + pluginVulnName(v)
			if seen[key] {
				continue
			}
			seen[key] = true
			f := Finding{
				Key: key, Severity: pluginVulnSeverity(v.Severity), Title: v.Title, Why: v.Summary,
				URL: webLink(v.URL), Source: SourceAdvisory, Ref: advisoryRef(v.CVEs, ""), Published: v.Published,
				Subject: subjectPlugin + pl.File, SubjectName: pl.Name, SubjectVersion: pl.Version,
			}
			if f.Title == "" {
				f.Title = lang.Ref("checks.vuln_title", lang.Params{"name": pl.Name})
			}
			switch fixed := v.FixedIn(); {
			case v.Unfixed:
				f.Detail = lang.Ref("checks.vuln_unfixed", lang.Params{"name": pl.Name, "version": pl.Version})
				f.Fix = "@checks.vuln_unfixed_fix"
			case fixed != "":
				f.Detail = lang.Ref("checks.vuln_fixed_in", lang.Params{"name": pl.Name, "version": pl.Version, "fixed": fixed})
				f.Fix = lang.Ref("checks.update_to", lang.Params{"name": pl.Name, "version": fixed})
			case v.Max != "":
				f.Detail = lang.Ref("checks.vuln_up_to", lang.Params{"name": pl.Name, "version": pl.Version, "max": v.Max})
				f.Fix = lang.Ref("checks.update_after", lang.Params{"name": pl.Name, "max": v.Max})
			default:
				f.Detail = lang.Ref("checks.vuln_from", lang.Params{"name": pl.Name, "version": pl.Version, "min": v.Min})
				f.Fix = "@checks.vuln_from_fix"
			}
			if f.Ref != "" {
				f.Detail = lang.Ref("texts.two", lang.Params{"first": f.Detail, "second": f.Ref})
			}
			// The update on offer helps only if it leaves the affected range.
			if !v.Unfixed && pl.UpdateVersion != "" && !v.Affects(pl.UpdateVersion) && SiteHasCap(site, protocol.CapUpdates) {
				f.Remedy, f.RemedyLabel = "job:update.all", "@checks.remedy_updates"
			}
			out = append(out, f)
		}
	}
	return out
}
