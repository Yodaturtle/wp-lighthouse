package app

import (
	"encoding/json"
	"strings"

	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// What a finding is about, so that it can be said later why it is gone.
const (
	subjectWordPress = "wordpress"
	subjectPHP       = "php"
	subjectPlugin    = "plugin:" // followed by the plugin file
)

// goneReason says why a finding is no longer reported: the product it named was updated or
// removed, the check found nothing, or the advisory no longer applies.
func goneReason(f Finding, passed map[string]bool, plugins []store.SitePlugin, wp, php string) string {
	updated := func(now string) string {
		if now == "" || now == f.SubjectVersion {
			return ""
		}
		return lang.Ref("checks.gone_updated", lang.Params{"name": f.SubjectName, "from": f.SubjectVersion, "to": now})
	}
	reason := ""
	switch {
	case f.Subject == subjectWordPress:
		reason = updated(wp)
	case f.Subject == subjectPHP:
		reason = updated(php)
	case strings.HasPrefix(f.Subject, subjectPlugin):
		file, found := strings.TrimPrefix(f.Subject, subjectPlugin), false
		for _, p := range plugins {
			if p.File == file {
				reason, found = updated(p.Version), true
				break
			}
		}
		if !found {
			reason = lang.Ref("checks.gone_removed", lang.Params{"name": f.SubjectName})
		}
	}
	switch {
	case reason != "":
		return reason
	case passed[f.Key]:
		return "@checks.gone_passed"
	case f.Source == SourceAdvisory:
		return "@checks.gone_not_applicable"
	}
	return "@checks.gone_not_reported"
}

// noteGoneFindings writes the findings of the last evaluation that are missing in the
// current one into the history of the site.
func (a *App) noteGoneFindings(site store.Site, previous string, current, passed map[string]bool, plugins []store.SitePlugin) {
	var before []Finding
	if previous == "" || json.Unmarshal([]byte(previous), &before) != nil {
		return
	}
	at := a.Clock().Unix()
	var gone []store.GoneFinding
	for _, f := range before {
		if f.Key == "" || current[f.Key] {
			continue
		}
		since := f.Since
		if since == 0 {
			since = at
		}
		gone = append(gone, store.GoneFinding{
			Key: f.Key, Title: f.Title, Severity: f.Severity, Source: f.Source, Ref: f.Ref, Detail: f.Detail, URL: f.URL, Published: f.Published,
			Since: since, EndedAt: at, Reason: goneReason(f, passed, plugins, site.WPVersion, site.PHPVersion), Decision: f.Decision,
		})
	}
	a.Store.AddGoneFindings(site.ID, gone)
}

// passedKeys reads the keys out of a stored list of checks that found nothing.
func passedKeys(raw string) map[string]bool {
	var list []PassedCheck
	out := map[string]bool{}
	if json.Unmarshal([]byte(raw), &list) == nil {
		for _, p := range list {
			out[p.Key] = true
		}
	}
	return out
}

// findingKeys reads the keys out of a stored list of findings.
func findingKeys(raw string) map[string]bool {
	var list []Finding
	out := map[string]bool{}
	if json.Unmarshal([]byte(raw), &list) == nil {
		for _, f := range list {
			out[f.Key] = true
		}
	}
	return out
}

// GoneFindings lists the findings of a site that are no longer reported, the latest first.
func (a *App) GoneFindings(siteID string) []store.GoneFinding {
	list, _ := a.Store.GoneFindings(siteID)
	return markFixed(list)
}

// AllGoneFindings returns the findings that are no longer reported by site ID.
func (a *App) AllGoneFindings() map[string][]store.GoneFinding {
	all, _ := a.Store.AllGoneFindings()
	for id := range all {
		markFixed(all[id])
	}
	return all
}

// markFixed sets Fixed for the entries whose reason is a change on the site.
func markFixed(list []store.GoneFinding) []store.GoneFinding {
	for i := range list {
		for _, key := range []string{"@checks.gone_updated", "@checks.gone_removed", "@checks.gone_passed"} {
			if list[i].Reason == key || strings.HasPrefix(list[i].Reason, key+" ") {
				list[i].Fixed = true
			}
		}
	}
	return list
}

// remoteHistoryMax bounds the entries taken over from a coupled instance for one site.
const remoteHistoryMax = 500

// takeOverFindingHistory replaces the history of the findings of a copied site with the one its
// owning instance keeps. What lies before the own retention period is left out.
func (a *App) takeOverFindingHistory(siteID string, list []store.GoneFinding) {
	var cutoff int64
	if days := a.Retention().HistoryDays; days != KeepForever {
		cutoff = a.Clock().AddDate(0, 0, -days).Unix()
	}
	out := []store.GoneFinding{}
	for _, g := range list {
		if len(out) >= remoteHistoryMax {
			break
		}
		if g.Key == "" || g.EndedAt <= 0 || g.EndedAt < cutoff {
			continue
		}
		out = append(out, store.GoneFinding{
			Key: reportText(g.Key, 120), Title: reportText(g.Title, 300), Severity: reportText(g.Severity, 20), Source: reportText(g.Source, 40),
			Ref: reportText(g.Ref, 120), Detail: clipText(g.Detail, 4000), URL: reportText(g.URL, 500), Published: max(g.Published, 0),
			Since: max(g.Since, 0), EndedAt: g.EndedAt, Reason: clipText(g.Reason, 1000), Decision: reportText(g.Decision, 40), Fixed: g.Fixed,
		})
	}
	a.Store.ReplaceGoneFindings(siteID, out)
}
