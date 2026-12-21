package app

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"regexp"
	"strings"

	"lighthouse/internal/auth"
	"lighthouse/internal/bundle"
	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

func (a *App) planForSite(req JobRequest, site store.Site, version *store.PluginVersion, actor string) ([]plannedItem, string) {
	mk := func(command, label string, level int, args map[string]any) plannedItem {
		return plannedItem{site: site, level: level, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: command, Label: label, Args: itemArgs(actor, args)}}
	}
	installed, _ := a.Store.SitePlugins(site.ID)
	bySlug, byFile := map[string]store.SitePlugin{}, map[string]store.SitePlugin{}
	for _, p := range installed {
		bySlug[p.Slug], byFile[p.File] = p, p
	}
	siteThemes, _ := a.Store.SiteThemes(site.ID)
	themeBySlug := map[string]store.SiteTheme{}
	for _, t := range siteThemes {
		themeBySlug[t.Slug] = t
	}
	// What is installed under a slug, as plugin or as theme: the version, and whether another instance delivered it.
	present := func(kind, slug string) (version string, foreign, ok bool) {
		if kind == store.KindTheme {
			t, ok := themeBySlug[slug]
			return t.Version, t.Source == SourceForeign, ok
		}
		p, ok := bySlug[slug]
		return p.Version, p.Source == SourceForeign, ok
	}
	switch req.Action {
	case "plugin.activate", "plugin.deactivate", "plugin.delete":
		// A plugin named by its slug is found by its file on each site; the file may differ.
		if req.File == "" && req.Slug != "" {
			p, ok := bySlug[req.Slug]
			if !ok {
				return nil, lang.Ref("jobs.reason_not_installed", nil)
			}
			req.File = p.File
		}
		if req.Action != "plugin.activate" && byFile[req.File].Slug == ConnectorSlug {
			return nil, lang.Ref("jobs.reason_connector", nil)
		}
	}
	if req.Action == PackCode {
		return a.planPack(req, site, installed, actor)
	}
	if req.Action == BackupCreate {
		return a.planBackup(req, site, actor)
	}
	if req.Action == BackupRestore {
		return a.planRestore(req, site, actor)
	}
	if req.Action == SiteMove {
		return a.planMove(req, site, actor)
	}
	if site.RemoteID != 0 {
		if req.Action == "repo.install" {
			return a.planRemoteRepo(req, site, version, actor, present)
		}
		return a.planRemote(req, site, actor, installed, bySlug, byFile)
	}
	repoItem := func(v store.PluginVersion, activate bool) (plannedItem, string) {
		if a.PluginArchived(v.PluginID) {
			return plannedItem{}, lang.Ref("jobs.reason_archived", nil)
		}
		if err := VersionAllowedFor(site, v); err != nil {
			return plannedItem{}, lang.Ref("jobs.reason_not_released", lang.Params{"version": v.Version})
		}
		level, capability := auth.LevelUpdate, protocol.CapUpdates
		if _, _, ok := present(v.Kind, v.Slug); !ok {
			level, capability = auth.LevelManage, protocol.CapPlugins
		}
		if !SiteHasCap(site, capability) {
			return plannedItem{}, lang.Ref("jobs.reason_not_allowed", nil)
		}
		if v.Kind == store.KindTheme {
			if repo.CompareVersions(site.ConnectorVersion, ThemesRepoMinConnector) < 0 {
				return plannedItem{}, lang.Ref("jobs.reason_connector_min", lang.Params{"version": ThemesRepoMinConnector})
			}
			// A theme is never switched on by its installation; that is a step of its own.
			return mk(ThemeInstall, lang.Ref("jobs.label_theme", lang.Params{"name": v.Slug, "version": v.Version}), level, map[string]any{"source": "repo", "slug": v.Slug, "version_id": v.ID}), ""
		}
		return mk("plugin.install", v.Slug+" "+v.Version, level, map[string]any{"source": "repo", "slug": v.Slug, "version_id": v.ID, "activate": activate}), ""
	}

	switch req.Action {
	case ReplacePlugin:
		return a.planReplace(req, site, bySlug, mk, repoItem)

	case "repo.install":
		v := version
		if v == nil {
			latest, ok := a.latestOf(site.Channel, req.Slug)
			if !ok {
				return nil, lang.Ref("jobs.reason_no_release", nil)
			}
			v = &latest
		}
		curVersion, foreign, installed := present(v.Kind, v.Slug)
		cur := store.SitePlugin{Version: curVersion}
		if foreign {
			cur.Source = SourceForeign
		}
		if installed && cur.Source == SourceForeign {
			if v.Slug == ConnectorSlug {
				return nil, lang.Ref("jobs.reason_connector_primary", nil)
			}
			return nil, lang.Ref("jobs.reason_other_instance", nil)
		}
		if installed && cur.Version == v.Version && !req.Reinstall {
			return nil, lang.Ref("jobs.reason_version_installed", lang.Params{"version": v.Version})
		}
		if installed && req.Missing {
			return nil, lang.Ref("jobs.reason_installed", nil)
		}
		// A plugin that has a successor is kept up to date where it is, but not installed anywhere new.
		if !installed {
			if p, err := a.Store.Plugin(v.PluginID); err == nil && p.SuccessorID != 0 {
				return nil, lang.Ref("jobs.reason_superseded", lang.Params{"name": p.SuccessorName})
			}
		}
		it, reason := repoItem(*v, req.Activate)
		if reason != "" {
			return nil, reason
		}
		if installed && cur.Version == v.Version {
			it.item.Label = lang.Ref("jobs.label_again", lang.Params{"label": it.item.Label})
		}
		return []plannedItem{it}, ""

	case "wporg.install":
		if req.Slug == "" {
			return nil, lang.Ref("jobs.reason_no_plugin", nil)
		}
		if !SiteHasCap(site, protocol.CapPlugins) {
			return nil, lang.Ref("jobs.reason_not_allowed", nil)
		}
		if _, ok := bySlug[req.Slug]; ok {
			return nil, lang.Ref("jobs.reason_installed", nil)
		}
		args, label := map[string]any{"source": "wporg", "slug": req.Slug, "activate": req.Activate}, req.Slug
		if req.Version != "" {
			// The site fetches the named version itself; only a connector that knows how is asked.
			if repo.CompareVersions(site.ConnectorVersion, PinnedMinConnector) < 0 {
				return nil, lang.Ref("jobs.reason_connector_min", lang.Params{"version": PinnedMinConnector})
			}
			args["version"], label = req.Version, req.Slug+" "+req.Version
		}
		return []plannedItem{mk("plugin.install", label, auth.LevelManage, args)}, ""

	case "plugin.update", "update.all":
		if !SiteHasCap(site, protocol.CapUpdates) {
			return nil, lang.Ref("jobs.reason_no_updates_allowed", nil)
		}
		var out []plannedItem
		// The repository is read once, and only when a package of it has an update.
		var index *repoIndex
		offered := func() repoIndex {
			if index == nil {
				found := a.repoIndexFor(site.Channel)[site.Channel]
				index = &found
			}
			return *index
		}
		for _, p := range installed {
			if p.UpdateVersion == "" || (req.Action == "plugin.update" && p.File != req.File) {
				continue
			}
			if req.Action == "update.all" && (p.UpdateIgnored || !req.wanted(site.ID, "plugin", p.File)) {
				continue
			}
			if p.Source == SourceForeign && p.Slug == ConnectorSlug {
				continue // the primary instance of the site updates the connector
			}
			if p.Source == "repository" {
				if latest, ok := offered().latestPlugins[p.Slug]; ok {
					if it, reason := repoItem(latest, false); reason == "" {
						out = append(out, it)
					}
				}
				continue
			}
			if req.Scope == "repo" {
				continue
			}
			out = append(out, mk("plugin.update", p.Name+" "+p.UpdateVersion, auth.LevelUpdate, map[string]any{"file": p.File}))
		}
		if req.Action == "update.all" && req.Scope != "repo" {
			themes, _ := a.Store.SiteThemes(site.ID)
			for _, t := range themes {
				if t.UpdateVersion == "" || t.UpdateIgnored || !req.wanted(site.ID, "theme", t.Slug) {
					continue
				}
				if t.Source == "repository" {
					if latest, ok := offered().latestThemes[t.Slug]; ok {
						if it, reason := repoItem(latest, false); reason == "" {
							out = append(out, it)
						}
					}
					continue
				}
				if req.Scope == "repo" {
					continue
				}
				out = append(out, mk("theme.update", lang.Ref("jobs.label_theme", lang.Params{"name": t.Name, "version": t.UpdateVersion}), auth.LevelUpdate, map[string]any{"slug": t.Slug}))
			}
			if site.Translations > 0 && req.wanted(site.ID, "translations", "") {
				out = append(out, mk("translations.update", lang.Ref("jobs.label_translations", nil), auth.LevelUpdate, map[string]any{}))
			}
			if site.CoreUpdate != "" && (req.Scope == "all_core" || (len(req.Only) > 0 && req.wanted(site.ID, "core", ""))) {
				out = append(out, mk("core.update", lang.Ref("jobs.label_core", lang.Params{"version": site.CoreUpdate}), auth.LevelManage, map[string]any{}))
			}
		}
		if len(out) == 0 {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		return out, ""

	case "theme.update":
		if !SiteHasCap(site, protocol.CapUpdates) {
			return nil, lang.Ref("jobs.reason_no_updates_allowed", nil)
		}
		themes, _ := a.Store.SiteThemes(site.ID)
		for _, t := range themes {
			if t.Slug == req.Theme && t.UpdateVersion != "" && t.Source == "repository" {
				// A theme of the repository is updated with its package from here.
				latest, ok := a.latestThemes(site.Channel)[t.Slug]
				if !ok {
					return nil, lang.Ref("jobs.reason_no_update", nil)
				}
				it, reason := repoItem(latest, false)
				if reason != "" {
					return nil, reason
				}
				return []plannedItem{it}, ""
			}
			if t.Slug == req.Theme && t.UpdateVersion != "" {
				return []plannedItem{mk("theme.update", lang.Ref("jobs.label_theme", lang.Params{"name": t.Name, "version": t.UpdateVersion}), auth.LevelUpdate, map[string]any{"slug": t.Slug})}, ""
			}
		}
		return nil, lang.Ref("jobs.reason_no_update", nil)

	case ThemeInstall, ThemeActivate, ThemeDelete:
		if repo.CompareVersions(site.ConnectorVersion, ThemesMinConnector) < 0 {
			return nil, lang.Ref("jobs.reason_connector_min", lang.Params{"version": ThemesMinConnector})
		}
		if !SiteHasCap(site, protocol.CapPlugins) {
			return nil, lang.Ref("jobs.reason_not_allowed", nil)
		}
		themes, _ := a.Store.SiteThemes(site.ID)
		theme, reason := themeFor(req, themes)
		if reason != "" {
			return nil, reason
		}
		args := map[string]any{"slug": theme.Slug}
		if req.Action == ThemeInstall {
			args["activate"] = req.Activate
		}
		return []plannedItem{mk(req.Action, theme.Name, auth.LevelManage, args)}, ""

	case "translations.update":
		if !SiteHasCap(site, protocol.CapUpdates) {
			return nil, lang.Ref("jobs.reason_no_updates_allowed", nil)
		}
		if site.Translations == 0 {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		return []plannedItem{mk("translations.update", lang.Ref("jobs.label_translations", nil), auth.LevelUpdate, map[string]any{})}, ""

	case "core.update":
		if !SiteHasCap(site, protocol.CapUpdates) {
			return nil, lang.Ref("jobs.reason_no_updates_allowed", nil)
		}
		if site.CoreUpdate == "" {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		// Replacing WordPress itself is the heaviest update, so it needs the manage level.
		return []plannedItem{mk("core.update", lang.Ref("jobs.label_core", lang.Params{"version": site.CoreUpdate}), auth.LevelManage, map[string]any{})}, ""

	case "plugin.activate", "plugin.deactivate", "plugin.delete":
		p, ok := byFile[req.File]
		if !ok {
			return nil, lang.Ref("jobs.reason_not_installed", nil)
		}
		if !SiteHasCap(site, protocol.CapPlugins) {
			return nil, lang.Ref("jobs.reason_not_allowed", nil)
		}
		if (req.Action == "plugin.activate" && p.Active) || (req.Action == "plugin.deactivate" && !p.Active) {
			return nil, lang.Ref("jobs.reason_state", nil)
		}
		return []plannedItem{mk(req.Action, p.Name, auth.LevelManage, map[string]any{"file": p.File})}, ""

	case "plugins.cleanup":
		if !SiteHasCap(site, protocol.CapPlugins) {
			return nil, lang.Ref("jobs.reason_not_allowed", nil)
		}
		var out []plannedItem
		for _, p := range installed {
			// The connector is never part of a clean-up, whatever state it reports.
			if !p.Active && p.Slug != bundle.Slug {
				out = append(out, mk("plugin.delete", p.Name, auth.LevelManage, map[string]any{"file": p.File}))
			}
		}
		if len(out) == 0 {
			return nil, lang.Ref("jobs.reason_no_inactive", nil)
		}
		return out, ""

	case "security.check":
		return []plannedItem{mk(SecurityCheck, lang.Ref("jobs.label_scan", nil), auth.LevelRead, map[string]any{})}, ""

	case "refresh":
		return []plannedItem{mk("report", lang.Ref("jobs.label_inventory", nil), auth.LevelRead, map[string]any{})}, ""

	case StagingPublish:
		scope := ""
		if req.Staging != nil {
			scope = req.Staging.Scope
		}
		if reason := stagingPublishAllowed(site, scope); reason != "" {
			return nil, reason
		}
		return []plannedItem{mk(StagingPublish, publishLabel(scope), auth.LevelManage, map[string]any{"scope": scope})}, ""

	case StagingCreate, StagingDelete:
		if reason := stagingAllowed(site); reason != "" {
			return nil, reason
		}
		if req.Action == StagingDelete {
			return []plannedItem{mk(StagingDelete, lang.Ref("jobs.label_staging_delete", nil), auth.LevelManage, map[string]any{})}, ""
		}
		if req.Staging == nil {
			return nil, lang.Ref("jobs.reason_no_target", nil)
		}
		r := *req.Staging
		if problem := r.check(); problem != "" {
			return nil, problem
		}
		label := lang.Ref("jobs.label_staging_create", nil)
		if r.Rebuild {
			label = lang.Ref("jobs.label_staging_rebuild", nil)
		}
		return []plannedItem{mk(StagingCreate, label, auth.LevelManage, map[string]any{"staging": r})}, ""
	}
	return nil, lang.Ref("jobs.reason_unknown_action", nil)
}

// planRemoteRepo plans the distribution of an own package to a site of a coupled instance. The
// package is transferred when the item runs; the other instance then distributes it under its rules.
func (a *App) planRemoteRepo(req JobRequest, site store.Site, version *store.PluginVersion, actor string, present func(kind, slug string) (string, bool, bool)) ([]plannedItem, string) {
	if site.RemotePackages == 0 {
		return nil, lang.Ref("jobs.reason_remote_no_packages", lang.Params{"name": site.RemoteName})
	}
	v := version
	if v == nil {
		latest, ok := a.latestOf(site.Channel, req.Slug)
		if !ok {
			return nil, lang.Ref("jobs.reason_no_release", nil)
		}
		v = &latest
	}
	if v.RemoteID != 0 {
		// Nothing is passed on: only what was uploaded here goes to the sites of another instance.
		return nil, lang.Ref("jobs.reason_foreign_repo", nil)
	}
	if err := VersionAllowedFor(site, *v); err != nil {
		return nil, lang.Ref("jobs.reason_not_released", lang.Params{"version": v.Version})
	}
	if v.Kind == store.KindTheme {
		// The other instance has to keep themes in its repository to take one.
		if ri, err := a.Store.RemoteInstance(site.RemoteID); err != nil || repo.CompareVersions(ri.RemoteVersion, ThemesRepoMinInstance) < 0 {
			return nil, lang.Ref("jobs.reason_remote_themes", lang.Params{"name": site.RemoteName, "version": ThemesRepoMinInstance})
		}
	}
	current, _, installed := present(v.Kind, v.Slug)
	if installed && current == v.Version && !req.Reinstall {
		return nil, lang.Ref("jobs.reason_version_installed", lang.Params{"version": v.Version})
	}
	if installed && req.Missing {
		return nil, lang.Ref("jobs.reason_installed", nil)
	}
	level, capability := auth.LevelUpdate, protocol.CapUpdates
	if !installed {
		level, capability = auth.LevelManage, protocol.CapPlugins
	}
	if !SiteHasCap(site, capability) {
		return nil, lang.Ref("jobs.reason_not_allowed", nil)
	}
	if site.RemoteLevel < level {
		return nil, lang.Ref("jobs.reason_access", nil)
	}
	// The slug names the plugin in the running jobs of this instance and in the title over there.
	args := map[string]any{"action": "repo.install", "slug": v.Slug, "version_id": v.ID, "activate": req.Activate, "reinstall": req.Reinstall}
	return []plannedItem{{site: site, level: level, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: "remote.job", Label: v.Slug + " " + v.Version, Args: itemArgs(actor, args)}}}, ""
}

// planRemote plans an action on a site of a coupled instance. The local copy of the inventory
// only decides whether there is anything to do; the owning instance plans the details itself.
func (a *App) planRemote(req JobRequest, site store.Site, actor string, installed []store.SitePlugin, bySlug, byFile map[string]store.SitePlugin) ([]plannedItem, string) {
	forward := func(label string, level int, capability string) ([]plannedItem, string) {
		if capability != "" && !SiteHasCap(site, capability) {
			return nil, lang.Ref("jobs.reason_not_allowed", nil)
		}
		if site.RemoteLevel < level {
			return nil, lang.Ref("jobs.reason_access", nil)
		}
		args := map[string]any{"action": req.Action, "slug": req.Slug, "file": req.File, "theme": req.Theme, "activate": req.Activate, "delete_old": req.DeleteOld}
		if req.Version != "" {
			args["version"] = req.Version
		}
		if req.Staging != nil {
			args["staging"] = req.Staging
		}
		return []plannedItem{{site: site, level: level, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: "remote.job", Label: label, Args: itemArgs(actor, args)}}}, ""
	}
	themes, _ := a.Store.SiteThemes(site.ID)
	switch req.Action {
	case "refresh":
		return []plannedItem{{site: site, level: auth.LevelRead, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: "report", Label: lang.Ref("jobs.label_inventory", nil), Args: itemArgs(actor, map[string]any{})}}}, ""
	case "update.all":
		if req.Scope != "" {
			return nil, lang.Ref("jobs.reason_own_policies", nil)
		}
		if len(req.Only) > 0 {
			// Chosen updates go to the owning instance one by one.
			if !SiteHasCap(site, protocol.CapUpdates) {
				return nil, lang.Ref("jobs.reason_not_allowed", nil)
			}
			one := func(action, file, theme, label string, level int) plannedItem {
				args := map[string]any{"action": action, "slug": "", "file": file, "theme": theme, "activate": false}
				return plannedItem{site: site, level: level, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: "remote.job", Label: label, Args: itemArgs(actor, args)}}
			}
			var out []plannedItem
			for _, p := range installed {
				if p.UpdateVersion != "" && !p.UpdateIgnored && req.wanted(site.ID, "plugin", p.File) {
					out = append(out, one("plugin.update", p.File, "", p.Name+" "+p.UpdateVersion, auth.LevelUpdate))
				}
			}
			for _, t := range themes {
				if t.UpdateVersion != "" && !t.UpdateIgnored && req.wanted(site.ID, "theme", t.Slug) {
					out = append(out, one("theme.update", "", t.Slug, lang.Ref("jobs.label_theme", lang.Params{"name": t.Name, "version": t.UpdateVersion}), auth.LevelUpdate))
				}
			}
			if site.Translations > 0 && req.wanted(site.ID, "translations", "") {
				out = append(out, one("translations.update", "", "", lang.Ref("jobs.label_translations", nil), auth.LevelUpdate))
			}
			if site.CoreUpdate != "" && req.wanted(site.ID, "core", "") {
				out = append(out, one("core.update", "", "", lang.Ref("jobs.label_core", lang.Params{"version": site.CoreUpdate}), auth.LevelManage))
			}
			if len(out) == 0 {
				return nil, lang.Ref("jobs.reason_no_update", nil)
			}
			for _, it := range out {
				if site.RemoteLevel < it.level {
					return nil, lang.Ref("jobs.reason_access", nil)
				}
			}
			return out, ""
		}
		n := site.UpdateCount
		if site.CoreUpdate != "" {
			n-- // WordPress itself is never part of "all updates"
		}
		if site.Translations > 0 {
			n++
		}
		if n <= 0 {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		return forward(lang.Ref("jobs.label_all_updates", lang.Params{"count": n}), auth.LevelUpdate, protocol.CapUpdates)
	case "plugin.update":
		p, ok := byFile[req.File]
		if !ok || p.UpdateVersion == "" {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		return forward(p.Name+" "+p.UpdateVersion, auth.LevelUpdate, protocol.CapUpdates)
	case "theme.update":
		for _, t := range themes {
			if t.Slug == req.Theme && t.UpdateVersion != "" {
				return forward(lang.Ref("jobs.label_theme", lang.Params{"name": t.Name, "version": t.UpdateVersion}), auth.LevelUpdate, protocol.CapUpdates)
			}
		}
		return nil, lang.Ref("jobs.reason_no_update", nil)
	case "translations.update":
		if site.Translations == 0 {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		return forward(lang.Ref("jobs.label_translations", nil), auth.LevelUpdate, protocol.CapUpdates)
	case "core.update":
		if site.CoreUpdate == "" {
			return nil, lang.Ref("jobs.reason_no_update", nil)
		}
		return forward(lang.Ref("jobs.label_core", lang.Params{"version": site.CoreUpdate}), auth.LevelManage, protocol.CapUpdates)
	case "plugins.cleanup":
		return forward(lang.Ref("jobs.label_inactive_plugins", nil), auth.LevelManage, protocol.CapPlugins)
	case "security.check":
		return forward(lang.Ref("jobs.label_scan", nil), auth.LevelRead, protocol.CapInventory)
	case StagingCreate:
		if req.Staging == nil {
			return nil, lang.Ref("jobs.reason_no_target", nil)
		}
		if problem := req.Staging.check(); problem != "" {
			return nil, problem
		}
		if req.Staging.Rebuild {
			return forward(lang.Ref("jobs.label_staging_rebuild", nil), auth.LevelManage, protocol.CapStaging)
		}
		return forward(lang.Ref("jobs.label_staging_create", nil), auth.LevelManage, protocol.CapStaging)
	case StagingDelete:
		return forward(lang.Ref("jobs.label_staging_delete", nil), auth.LevelManage, protocol.CapStaging)
	case StagingPublish:
		if req.Staging == nil || (req.Staging.Scope != "files" && req.Staging.Scope != "all") {
			return nil, "@jobs.reason_publish_scope"
		}
		return forward(publishLabel(req.Staging.Scope), auth.LevelManage, protocol.CapStaging)
	case "plugin.activate", "plugin.deactivate", "plugin.delete":
		p, ok := byFile[req.File]
		if !ok {
			return nil, lang.Ref("jobs.reason_not_installed", nil)
		}
		if (req.Action == "plugin.activate" && p.Active) || (req.Action == "plugin.deactivate" && !p.Active) {
			return nil, lang.Ref("jobs.reason_state", nil)
		}
		return forward(p.Name, auth.LevelManage, protocol.CapPlugins)
	case "wporg.install":
		if req.Slug == "" {
			return nil, lang.Ref("jobs.reason_no_plugin", nil)
		}
		if _, ok := bySlug[req.Slug]; ok {
			return nil, lang.Ref("jobs.reason_installed", nil)
		}
		if req.Version != "" {
			// An instance that does not know pinned versions would install the current one.
			if ri, err := a.Store.RemoteInstance(site.RemoteID); err != nil || repo.CompareVersions(ri.RemoteVersion, PinnedMinInstance) < 0 {
				return nil, lang.Ref("jobs.reason_remote_min", lang.Params{"name": site.RemoteName, "version": PinnedMinInstance})
			}
			return forward(req.Slug+" "+req.Version, auth.LevelManage, protocol.CapPlugins)
		}
		return forward(req.Slug, auth.LevelManage, protocol.CapPlugins)
	case ThemeInstall, ThemeActivate, ThemeDelete:
		theme, reason := themeFor(req, themes)
		if reason != "" {
			return nil, reason
		}
		return forward(theme.Name, auth.LevelManage, protocol.CapPlugins)
	case ReplacePlugin:
		// The instance of the site knows the successor and plans the steps itself.
		if _, ok := bySlug[req.Slug]; !ok {
			return nil, lang.Ref("jobs.reason_not_installed", nil)
		}
		if ri, err := a.Store.RemoteInstance(site.RemoteID); err != nil || repo.CompareVersions(ri.RemoteVersion, ReplaceMinInstance) < 0 {
			return nil, lang.Ref("jobs.reason_remote_replace", lang.Params{"name": site.RemoteName, "version": ReplaceMinInstance})
		}
		return forward(lang.Ref("jobs.label_replace_remote", lang.Params{"name": bySlug[req.Slug].Name}), auth.LevelManage, protocol.CapPlugins)
	case "repo.install":
		return nil, lang.Ref("jobs.reason_own_sites_only", nil)
	}
	return nil, lang.Ref("jobs.reason_unknown_action", nil)
}

// ReplacePlugin is the job that puts the successor of a plugin in its place on a site.
const ReplacePlugin = "plugin.replace"

// ReplaceMinConnector is the first connector version that carries out the steps of a
// replacement in requests of their own: the code of the plugin that was switched off is no
// longer loaded when its successor is switched on.
const ReplaceMinConnector = "0.29.0"

// How the arguments of a job item name the sequence it belongs to and the step that makes
// up for it when it fails.
const (
	chainKey    = "_chain"
	fallbackKey = "_fallback"
)

// planReplace plans the replacement of a plugin by its successor on one site, as a sequence:
// install the successor, switch the old plugin off, switch the successor on and, if asked
// for, delete the old one. Only the steps the site still needs are planned, so the job can
// be started again after a failure. The successor takes over the state of the old plugin:
// where the old one was inactive, the successor stays inactive too.
func (a *App) planReplace(req JobRequest, site store.Site, bySlug map[string]store.SitePlugin,
	mk func(command, label string, level int, args map[string]any) plannedItem, repoItem func(v store.PluginVersion, activate bool) (plannedItem, string)) ([]plannedItem, string) {
	old, ok := bySlug[req.Slug]
	if !ok {
		return nil, lang.Ref("jobs.reason_not_installed", nil)
	}
	if old.Slug == ConnectorSlug {
		return nil, lang.Ref("jobs.reason_connector", nil)
	}
	plugin, err := a.Store.PluginBySlug(req.Slug)
	if err != nil || plugin.SuccessorID == 0 {
		return nil, lang.Ref("jobs.reason_no_successor", nil)
	}
	successor, err := a.Store.Plugin(plugin.SuccessorID)
	if err != nil {
		return nil, lang.Ref("jobs.reason_no_successor", nil)
	}
	if repo.CompareVersions(site.ConnectorVersion, ReplaceMinConnector) < 0 {
		return nil, lang.Ref("jobs.reason_connector_min", lang.Params{"version": ReplaceMinConnector})
	}
	if !SiteHasCap(site, protocol.CapPlugins) {
		return nil, lang.Ref("jobs.reason_not_allowed", nil)
	}
	if old.Source == SourceForeign {
		return nil, lang.Ref("jobs.reason_other_instance", nil)
	}
	now, installed := bySlug[successor.Slug]
	if installed && now.Source == SourceForeign {
		return nil, lang.Ref("jobs.reason_other_instance", nil)
	}
	chain := keys.RandomToken(8)
	var out []plannedItem
	step := func(it plannedItem, extra map[string]any) {
		args := map[string]any{}
		json.Unmarshal([]byte(it.item.Args), &args)
		args[chainKey] = chain
		for k, v := range extra {
			args[k] = v
		}
		raw, _ := json.Marshal(args)
		it.item.Args = string(raw)
		it.level = auth.LevelManage
		out = append(out, it)
	}
	latest, released := a.latestByChannel(site.Channel)[successor.Slug]
	if !installed && !released {
		return nil, lang.Ref("jobs.reason_successor_no_release", lang.Params{"name": successor.Name})
	}
	if released && (!installed || repo.CompareVersions(latest.Version, now.Version) > 0) {
		it, reason := repoItem(latest, false)
		if reason != "" {
			return nil, reason
		}
		it.item.Label = lang.Ref("jobs.label_replace_install", lang.Params{"label": it.item.Label})
		step(it, nil)
	}
	if old.Active {
		step(mk("plugin.deactivate", lang.Ref("jobs.label_replace_deactivate", lang.Params{"name": old.Name}), auth.LevelManage, map[string]any{"file": old.File}), nil)
		if !(installed && now.Active) {
			// Should the successor not start, the old plugin is switched on again.
			fallback := map[string]any{"command": "plugin.activate", "label": lang.Ref("jobs.label_replace_restore", lang.Params{"name": old.Name}), "args": map[string]any{"file": old.File}}
			step(mk("plugin.activate", lang.Ref("jobs.label_replace_activate", lang.Params{"name": successor.Name}), auth.LevelManage, map[string]any{"slug": successor.Slug}), map[string]any{fallbackKey: fallback})
		}
	}
	if req.DeleteOld {
		step(mk("plugin.delete", lang.Ref("jobs.label_replace_delete", lang.Params{"name": old.Name}), auth.LevelManage, map[string]any{"file": old.File}), nil)
	}
	if len(out) == 0 {
		return nil, lang.Ref("jobs.reason_replaced", nil)
	}
	return out, ""
}

// Managing the themes of a site: installing one from WordPress.org, making an installed one
// the theme of the site, deleting one. They fall under the right for plugins.
const (
	ThemeInstall  = "theme.install"
	ThemeActivate = "theme.activate"
	ThemeDelete   = "theme.delete"
	// ThemesMinConnector is the first connector version that manages themes.
	ThemesMinConnector = "0.29.0"
)

// themeSlug is the form of a theme name on WordPress.org, the only source a theme is installed
// from by its name.
var themeSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)

// themeFolder reports whether a name can be the folder of a theme installed on a site: theme
// folders keep the case and dots their makers gave them, but never lead out of the theme directory.
func themeFolder(name string) bool {
	if name == "" || len(name) > 200 || name[0] == '.' || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\:") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// themeFor finds the theme a request is about among the themes of a site and says why the
// action is not possible: a theme to install must be new, one to activate or delete must be
// installed and not the active one.
func themeFor(req JobRequest, themes []store.SiteTheme) (store.SiteTheme, string) {
	if (req.Action == ThemeInstall && !themeSlug.MatchString(req.Theme)) || !themeFolder(req.Theme) {
		return store.SiteTheme{}, lang.Ref("jobs.reason_no_theme", nil)
	}
	var found *store.SiteTheme
	for i := range themes {
		if themes[i].Slug == req.Theme {
			found = &themes[i]
		}
	}
	switch {
	case req.Action == ThemeInstall && found != nil:
		return store.SiteTheme{}, lang.Ref("jobs.reason_installed", nil)
	case req.Action == ThemeInstall:
		return store.SiteTheme{Slug: req.Theme, Name: req.Theme}, ""
	case found == nil:
		return store.SiteTheme{}, lang.Ref("jobs.reason_theme_missing", nil)
	case found.Active && req.Action == ThemeActivate:
		return store.SiteTheme{}, lang.Ref("jobs.reason_state", nil)
	case found.Active:
		return store.SiteTheme{}, lang.Ref("jobs.reason_theme_active", nil)
	}
	return *found, ""
}

// latestOf returns the newest version of a package of the repository for a channel, plugin or theme.
func (a *App) latestOf(channel, slug string) (store.PluginVersion, bool) {
	if v, ok := a.latestByChannel(channel)[slug]; ok {
		return v, true
	}
	v, ok := a.latestThemes(channel)[slug]
	return v, ok
}

// planPart is one request of a job made of several: what it is called in the list of what was
// left out, and the request that plans it.
type planPart struct {
	name string
	req  JobRequest
}

// planParts plans a job made of several requests: what each of them would plan alone, together
// in one job. A part with nothing to do is named and left out; each site ends with one
// inventory after all its parts.
func (a *App) planParts(kind string, parts []planPart, actor string, grants auth.Grants, title func(count int) string) (*JobPlan, error) {
	plan := &JobPlan{Kind: kind}
	closing := map[string]bool{}
	var first error
	for _, p := range parts {
		part, err := a.PlanJob(p.req, actor, grants)
		if err != nil {
			if e, ok := err.(*Error); ok && e.Status == http.StatusBadRequest {
				// Nothing to do with this part; the reason is named, the others go ahead.
				if first == nil {
					first = err
				}
				plan.Skipped = append(plan.Skipped, lang.Ref("jobs.skipped_plugin", lang.Params{"name": p.name, "text": e.Message}))
				continue
			}
			return nil, err
		}
		for _, s := range part.Skipped {
			plan.Skipped = append(plan.Skipped, lang.Ref("jobs.skipped_plugin", lang.Params{"name": p.name, "text": s}))
		}
		plan.items = append(plan.items, part.items...)
		for _, c := range part.closing {
			if !closing[c.site.ID] {
				closing[c.site.ID] = true
				plan.closing = append(plan.closing, c)
			}
		}
		plan.Sensitive = plan.Sensitive || part.Sensitive
	}
	if len(plan.items) == 0 {
		if first != nil {
			return nil, first
		}
		return nil, Invalid("errors.nothing_to_do")
	}
	sites := map[string]string{}
	for _, it := range plan.items {
		sites[it.site.ID] = it.site.Name
	}
	if len(sites) > 1 {
		plan.Title = lang.Ref("jobs.title_many", lang.Params{"title": title(len(parts)), "count": len(sites)})
	} else {
		plan.Title = lang.Ref("jobs.title_one", lang.Params{"title": title(len(parts)), "site": plan.items[0].site.Name})
	}
	return plan, nil
}

// planInstallPlugins plans "plugins.install": every chosen plugin on every chosen site.
func (a *App) planInstallPlugins(req JobRequest, actor string, grants auth.Grants) (*JobPlan, error) {
	if len(req.Plugins) == 0 {
		return nil, Invalid("errors.no_plugin_chosen")
	}
	if len(req.Plugins) > maxPluginChoices {
		return nil, tooManyChoices()
	}
	var parts []planPart
	seen := map[string]bool{}
	for _, choice := range req.Plugins {
		if choice.Slug == "" || seen[choice.Source+"|"+choice.Slug] {
			continue
		}
		seen[choice.Source+"|"+choice.Slug] = true
		sub := req
		sub.Plugins, sub.VersionID, sub.Version, sub.Slug = nil, 0, "", choice.Slug
		name := choice.Slug
		switch choice.Source {
		case "repo":
			sub.Action = "repo.install"
			if choice.Version != "" {
				// A pinned version is installed where it is released for the site, like any other.
				v, err := a.Store.VersionOf(choice.Slug, choice.Version)
				if err != nil {
					return nil, InvalidP("errors.version_of_missing", lang.Params{"name": choice.Slug, "version": choice.Version})
				}
				sub.VersionID, name = v.ID, choice.Slug+" "+choice.Version
			}
		case "wporg":
			sub.Action = "wporg.install"
			sub.Version = choice.Version
		default:
			return nil, Invalid("errors.unknown_source")
		}
		parts = append(parts, planPart{name: name, req: sub})
	}
	return a.planParts(InstallPlugins, parts, actor, grants, func(count int) string {
		return lang.Ref("jobs.title_install_plugins", lang.Params{"count": count})
	})
}

// planManyPlugins plans "plugin.activate", "plugin.deactivate" or "plugin.delete" for several
// plugins of the chosen sites as one job.
func (a *App) planManyPlugins(req JobRequest, actor string, grants auth.Grants) (*JobPlan, error) {
	if len(req.Files) > maxPluginChoices {
		return nil, tooManyChoices()
	}
	var parts []planPart
	seen := map[string]bool{}
	for _, file := range req.Files {
		if file == "" || seen[file] {
			continue
		}
		seen[file] = true
		sub := req
		sub.Files, sub.File, sub.Slug = nil, file, ""
		parts = append(parts, planPart{name: strings.TrimSuffix(strings.SplitN(file, "/", 2)[0], ".php"), req: sub})
	}
	if len(parts) == 0 {
		return nil, Invalid("errors.no_plugin_chosen")
	}
	if len(parts) == 1 {
		return a.PlanJob(parts[0].req, actor, grants)
	}
	return a.planParts(req.Action, parts, actor, grants, func(count int) string {
		switch req.Action {
		case "plugin.activate":
			return lang.Ref("jobs.title_activate_many", lang.Params{"count": count})
		case "plugin.deactivate":
			return lang.Ref("jobs.title_deactivate_many", lang.Params{"count": count})
		}
		return lang.Ref("jobs.title_delete_many", lang.Params{"count": count})
	})
}

// planManyThemes plans deleting several themes of the chosen sites as one job.
func (a *App) planManyThemes(req JobRequest, actor string, grants auth.Grants) (*JobPlan, error) {
	if len(req.Themes) > maxPluginChoices {
		return nil, tooManyChoices()
	}
	var parts []planPart
	seen := map[string]bool{}
	for _, slug := range req.Themes {
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		sub := req
		sub.Themes, sub.Theme = nil, slug
		parts = append(parts, planPart{name: slug, req: sub})
	}
	if len(parts) == 0 {
		return nil, Invalid("errors.no_theme_chosen")
	}
	if len(parts) == 1 {
		return a.PlanJob(parts[0].req, actor, grants)
	}
	return a.planParts(req.Action, parts, actor, grants, func(count int) string {
		return lang.Ref("jobs.title_theme_delete_many", lang.Params{"count": count})
	})
}

// planPack plans fetching the folder of a plugin or theme. It is the same for an own site and
// for a site of a coupled instance: the pieces arrive here either way.
func (a *App) planPack(req JobRequest, site store.Site, installed []store.SitePlugin, actor string) ([]plannedItem, string) {
	mk := func(label string, args map[string]any) plannedItem {
		return plannedItem{site: site, level: auth.LevelManage, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: PackCode, Label: label, Args: itemArgs(actor, args)}}
	}
	if reason := packAllowed(site); reason != "" {
		return nil, reason
	}
	if req.Theme != "" {
		themes, _ := a.Store.SiteThemes(site.ID)
		for _, t := range themes {
			if t.Slug == req.Theme {
				return []plannedItem{mk(lang.Ref("jobs.label_pack", lang.Params{"name": t.Name}), map[string]any{"kind": "theme", "slug": t.Slug})}, ""
			}
		}
		return nil, lang.Ref("jobs.reason_not_installed", nil)
	}
	for _, p := range installed {
		if p.File == req.File {
			return []plannedItem{mk(lang.Ref("jobs.label_pack", lang.Params{"name": p.Name}), map[string]any{"kind": "plugin", "file": p.File})}, ""
		}
	}
	return nil, lang.Ref("jobs.reason_not_installed", nil)
}
