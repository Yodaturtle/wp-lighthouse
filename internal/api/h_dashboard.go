package api

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

func (s *Server) dashboard(c *reqCtx) (any, error) {
	all, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	var total, unreachable, withUpdates, updates, unconfirmed, frontendDown, certExpiring, disturbed int
	certLimit := time.Now().Add(app.CertWarnDays * 24 * time.Hour).Unix()
	staleBefore := time.Now().Add(-48 * time.Hour).Unix()
	for _, site := range all {
		if c.grants.On(site) < auth.LevelRead {
			continue
		}
		total++
		switch {
		case site.Status == "unconfirmed":
			unconfirmed++
		case site.Status == "paired" && (site.LastError != "" || site.LastSeenAt < staleBefore):
			unreachable++
		}
		if site.Status == "paired" {
			if site.HTTPState == "down" {
				frontendDown++
			} else if site.CertExpiresAt > 0 && site.CertExpiresAt < certLimit {
				certExpiring++
			}
			if site.HTTPState == "down" || site.LastError != "" || site.LastSeenAt < staleBefore {
				disturbed++
			}
		}
		if site.UpdateCount > 0 {
			withUpdates++
			updates += site.UpdateCount
		}
	}
	// Open security findings of the visible sites, and how many of them are of the highest severity.
	findings, findingsHigh := 0, 0
	highSites := []string{}
	states, _ := s.app.Store.AllSiteSecurity()
	for _, site := range all {
		if c.grants.On(site) < auth.LevelRead || site.Status != "paired" {
			continue
		}
		var list []app.Finding
		json.Unmarshal([]byte(states[site.ID].Findings), &list)
		high := false
		for _, f := range list {
			if f.Accepted || f.Severity == app.SevAdvice {
				continue
			}
			findings++
			if f.Severity == app.SevHigh {
				findingsHigh++
				high = true
			}
		}
		if high {
			highSites = append(highSites, site.ID)
		}
	}
	// The archive does not count as part of the repository in use.
	plugins := []store.Plugin{}
	replaced := map[string]bool{}
	if all, err := s.app.Store.Plugins(); err == nil {
		for _, p := range all {
			if p.ArchivedAt == 0 {
				plugins = append(plugins, p)
			}
			if p.SuccessorID != 0 && p.Kind == store.KindPlugin {
				replaced[p.Slug] = true
			}
		}
	}
	// Installations of plugins that have a successor, on the sites the caller may see.
	superseded := 0
	if len(replaced) > 0 {
		visible := map[string]bool{}
		for _, site := range all {
			visible[site.ID] = c.grants.On(site) >= auth.LevelRead
		}
		installed, _ := s.app.Store.AllSitePlugins()
		for _, p := range installed {
			if replaced[p.Slug] && visible[p.SiteID] {
				superseded++
			}
		}
	}
	return map[string]any{
		"findings": findings, "findings_high": findingsHigh, "high_sites": highSites,
		"sites": total, "unreachable": unreachable, "sites_with_updates": withUpdates,
		"updates": updates, "unconfirmed": unconfirmed, "repo_plugins": len(plugins), "superseded": superseded, "paused": s.app.Paused(),
		"frontend_down": frontendDown, "cert_expiring": certExpiring, "disturbed": disturbed,
		"charts": s.dashboardCharts(c, all),
	}, nil
}

// chartPoint is one bar of a chart: what it stands for, its value and the site it leads to.
type chartPoint struct {
	Label string `json:"label"`
	Value int64  `json:"value"`
	Ref   string `json:"ref,omitempty"`
}

// chartDay counts the finished parts of jobs on one day.
type chartDay struct {
	Day    string `json:"day"`
	OK     int    `json:"ok"`
	Failed int    `json:"failed"`
}

// dashboardCharts gathers the figures of the charts of the overview over the sites the account
// sees: jobs of the last two weeks, versions of WordPress and PHP, the sites with the most updates,
// the slowest answers and, for the sites it manages, the space their backups take.
func (s *Server) dashboardCharts(c *reqCtx, all []store.Site) map[string]any {
	visible := map[string]store.Site{}
	for _, site := range all {
		if c.grants.On(site) >= auth.LevelRead {
			visible[site.ID] = site
		}
	}
	now := s.app.Clock().In(time.Local)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -13)
	days := make([]chartDay, 14)
	index := map[string]int{}
	for i := range days {
		days[i].Day = start.AddDate(0, 0, i).Format(time.DateOnly)
		index[days[i].Day] = i
	}
	if outcomes, err := s.app.Store.ItemOutcomesSince(start.Unix()); err == nil {
		for _, o := range outcomes {
			if _, ok := visible[o.SiteID]; !ok {
				continue
			}
			i, ok := index[time.Unix(o.FinishedAt, 0).In(time.Local).Format(time.DateOnly)]
			if !ok {
				continue
			}
			if o.OK {
				days[i].OK++
			} else {
				days[i].Failed++
			}
		}
	}
	wp, php := map[string]int64{}, map[string]int64{}
	var updates, slow []chartPoint
	for _, site := range visible {
		if site.Status != "paired" {
			continue
		}
		if v := majorMinor(site.WPVersion); v != "" {
			wp[v]++
		}
		if v := majorMinor(site.PHPVersion); v != "" {
			php[v]++
		}
		if site.UpdateCount > 0 {
			updates = append(updates, chartPoint{Label: site.Name, Value: int64(site.UpdateCount), Ref: site.ID})
		}
		if site.HTTPState == "up" && site.HTTPMillis > 0 {
			slow = append(slow, chartPoint{Label: site.Name, Value: int64(site.HTTPMillis), Ref: site.ID})
		}
	}
	var backups []chartPoint
	if list, err := s.app.Store.Backups(""); err == nil && !c.remote {
		size := map[string]int64{}
		for _, b := range list {
			if site, ok := visible[b.SiteID]; ok && b.Status == "ok" && s.viewSite(c, site).Level >= auth.LevelManage {
				size[b.SiteID] += b.DBSize + b.FilesSize
			}
		}
		for id, n := range size {
			backups = append(backups, chartPoint{Label: visible[id].Name, Value: n, Ref: id})
		}
	}
	return map[string]any{
		"days": days, "wordpress": versionPoints(wp), "php": versionPoints(php),
		"updates": topPoints(updates, 8), "response": topPoints(slow, 8), "backups": topPoints(backups, 8),
	}
}

// majorMinor shortens a version to its first two parts.
func majorMinor(v string) string {
	parts := strings.SplitN(strings.TrimSpace(v), ".", 3)
	if len(parts) < 2 {
		return strings.TrimSpace(v)
	}
	return parts[0] + "." + parts[1]
}

// versionPoints turns counts per version into bars, newest version first.
func versionPoints(counts map[string]int64) []chartPoint {
	out := []chartPoint{}
	for v, n := range counts {
		out = append(out, chartPoint{Label: v, Value: n})
	}
	sort.Slice(out, func(i, j int) bool { return repo.CompareVersions(out[i].Label, out[j].Label) > 0 })
	return out
}

// topPoints keeps the largest bars, largest first.
func topPoints(list []chartPoint, n int) []chartPoint {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Value != list[j].Value {
			return list[i].Value > list[j].Value
		}
		return list[i].Label < list[j].Label
	})
	if len(list) > n {
		list = list[:n]
	}
	if list == nil {
		list = []chartPoint{}
	}
	return list
}
