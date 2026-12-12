package app

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"strings"
	"time"
	"unicode/utf8"

	"lighthouse/internal/auth"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// PendingUpdate is one update a site is waiting for, as offered for selection.
type PendingUpdate struct {
	Key       string `json:"key"`
	SiteID    string `json:"site_id"`
	SiteName  string `json:"site_name"`
	GroupName string `json:"group_name"`
	Kind      string `json:"kind"` // plugin, theme, translations, core
	// Slug of the plugin or theme; empty for translations and WordPress itself.
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Update  string `json:"update"`
	// Blocked says why the update cannot be chosen; empty when it can.
	Blocked string `json:"blocked"`
	// Preselected: part of "all updates" unless taken out. WordPress itself is not.
	Preselected bool `json:"preselected"`
}

// translationPacks names the language packs a site reported as offered, with the date of each
// pack, so an offer can be checked: "WordPress (de_DE, 23.11.2026)". Sites before connector 0.25
// report only the number.
func translationPacks(report json.RawMessage) []string {
	var rep struct {
		List []struct {
			Name     string `json:"name"`
			Language string `json:"language"`
			Updated  string `json:"updated"`
		} `json:"translation_list"`
	}
	if json.Unmarshal(report, &rep) != nil {
		return nil
	}
	out := []string{}
	for i, p := range rep.List {
		if i == 20 {
			out = append(out, "…")
			break
		}
		when := p.Updated
		if t, err := time.Parse("2006-01-02 15:04:05", p.Updated); err == nil {
			when = lang.Date(t)
		}
		out = append(out, lang.Ref("jobs.translation_pack", lang.Params{"name": truncateText(p.Name, 80), "language": truncateText(p.Language, 20), "date": truncateText(when, 20)}))
	}
	return out
}

// ignoredReason names why an ignored update cannot be chosen along with the others.
func ignoredReason(ignored bool) string {
	if ignored {
		return lang.Ref("jobs.reason_ignored", nil)
	}
	return ""
}

// IgnoreUpdate takes the updates of a plugin or theme out of "all updates" and of automatic
// runs. site is nil for a rule that holds on every site.
func (a *App) IgnoreUpdate(site *store.Site, kind, slug, version, note, actor, ip string) error {
	slug, version, note = strings.TrimSpace(slug), strings.TrimSpace(version), strings.TrimSpace(note)
	if (kind != "plugin" && kind != "theme") || slug == "" || len(slug) > 200 || len(version) > 60 || utf8.RuneCountInString(note) > 300 {
		return Invalid("errors.update_ignore_invalid")
	}
	rule := store.UpdateIgnore{Kind: kind, Slug: slug, Version: version, Note: note, CreatedBy: actor}
	detail := lang.Ref("auditlog.update_ignored_all", nil)
	if site != nil {
		rule.SiteID, detail = site.ID, lang.Ref("auditlog.update_ignored_site", lang.Params{"site": site.Name})
	}
	if err := a.Store.AddUpdateIgnore(rule); err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "update.ignore", strings.TrimSpace(slug+" "+version), detail)
	return nil
}

// RestoreUpdate removes a rule, so the update is offered with the others again.
func (a *App) RestoreUpdate(rule store.UpdateIgnore, siteName, actor, ip string) error {
	if err := a.Store.DeleteUpdateIgnore(rule.ID); err != nil {
		return err
	}
	detail := lang.Ref("auditlog.update_restored_all", nil)
	if rule.SiteID != "" {
		detail = lang.Ref("auditlog.update_restored_site", lang.Params{"site": siteName})
	}
	a.Store.Audit(actor, ip, "update.restore", strings.TrimSpace(rule.Slug+" "+rule.Version), detail)
	return nil
}

// PendingUpdates lists what "update.all" would install on a site, plus WordPress itself, for a
// user with the given permission level on the group of the site. On a site of a coupled instance
// the scope of the coupling access applies as well.
func (a *App) PendingUpdates(site store.Site, level int) []PendingUpdate {
	out := []PendingUpdate{}
	if site.Status != "paired" {
		return out
	}
	general := ""
	switch {
	case !SiteHasCap(site, protocol.CapUpdates):
		general = lang.Ref("jobs.reason_updates_off", nil)
	case level < auth.LevelUpdate:
		general = lang.Ref("jobs.reason_no_permission", nil)
	case site.RemoteID != 0 && site.RemoteLevel < auth.LevelUpdate:
		general = lang.Ref("jobs.reason_access", nil)
	}
	add := func(kind, target, slug, name, version, update, blocked string, preselect bool) {
		if general != "" {
			blocked = general
		}
		out = append(out, PendingUpdate{Key: UpdateKey(site.ID, kind, target), SiteID: site.ID, SiteName: site.Name, GroupName: site.GroupName,
			Kind: kind, Slug: slug, Name: name, Version: version, Update: update, Blocked: blocked, Preselected: preselect && blocked == ""})
	}
	plugins, _ := a.Store.SitePlugins(site.ID)
	for _, p := range plugins {
		if p.UpdateVersion == "" {
			continue
		}
		add("plugin", p.File, p.Slug, p.Name, p.Version, p.UpdateVersion, ignoredReason(p.UpdateIgnored), true)
	}
	themes, _ := a.Store.SiteThemes(site.ID)
	for _, t := range themes {
		if t.UpdateVersion != "" {
			add("theme", t.Slug, t.Slug, t.Name, t.Version, t.UpdateVersion, ignoredReason(t.UpdateIgnored), true)
		}
	}
	if site.Translations > 0 {
		name := lang.Ref("jobs.label_translations", nil)
		if packs := translationPacks(json.RawMessage(site.Report)); len(packs) > 0 {
			name = lang.Ref("jobs.label_translations_of", lang.Params{"packs": packs})
		}
		add("translations", "", "", name, "", lang.Ref("jobs.packages", lang.Params{"count": site.Translations}), "", true)
	}
	if site.CoreUpdate != "" {
		blocked := ""
		if level < auth.LevelManage {
			blocked = lang.Ref("jobs.reason_no_permission", nil)
		} else if site.RemoteID != 0 && site.RemoteLevel < auth.LevelManage {
			blocked = lang.Ref("jobs.reason_access", nil)
		}
		add("core", "", "", "WordPress", site.WPVersion, site.CoreUpdate, blocked, false)
	}
	return out
}
