package app

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"strings"

	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// JobRequest describes an action on one or more sites.
type JobRequest struct {
	Action  string   `json:"action"`
	SiteIDs []string `json:"site_ids"`
	Slug    string   `json:"slug"`
	Theme   string   `json:"theme"`
	File    string   `json:"file"`
	// Files: several plugins of the sites for "plugin.activate", "plugin.deactivate" and
	// "plugin.delete", as one job.
	Files []string `json:"files,omitempty"`
	// Themes: several themes at once for "theme.delete", each its own part of the job.
	Themes []string `json:"themes,omitempty"`
	// NewURL: the new address of the site for "site.move".
	NewURL string `json:"new_url,omitempty"`
	// BackupID names the backup that "backup.restore" plays onto the sites.
	BackupID int64 `json:"backup_id,omitempty"`
	// Safety: "backup.restore" first backs up the present state of the site.
	Safety bool `json:"safety,omitempty"`
	// Exact: "backup.restore" removes the files and tables the backup does not hold.
	Exact bool `json:"exact,omitempty"`
	// TestCopy: "backup.restore" turns search engines and every outgoing e-mail off on the site.
	TestCopy bool `json:"test_copy,omitempty"`
	// Version pins "wporg.install" to one version of the plugin; empty means the current one.
	Version string `json:"version,omitempty"`
	// Missing: "repo.install" and "plugins.install" leave a plugin alone that is installed already,
	// whatever its version.
	Missing bool `json:"missing,omitempty"`
	// BundleID: "plugins.install" installs the plugins of this bundle.
	BundleID  int64 `json:"bundle_id,omitempty"`
	VersionID int64 `json:"version_id"`
	Activate  bool  `json:"activate"`
	// Reinstall allows installing a repository version a site already runs (repair).
	Reinstall bool `json:"reinstall"`
	// DeleteOld: "plugin.replace" deletes the replaced plugin once its successor is in place.
	DeleteOld bool `json:"delete_old"`
	// Scope narrows or widens "update.all" for automatic runs: "repo", "all" or "all_core".
	Scope string `json:"-"`
	// Only limits "update.all" to chosen updates, each named by UpdateKey. WordPress itself is
	// part of the job only when it is chosen here.
	Only []string `json:"only"`
	// Staging: where "staging.create" builds the copy.
	Staging *StagingRequest `json:"staging,omitempty"`
	// Settings: what "settings.apply" changes on the sites.
	Settings *SettingsRequest `json:"settings,omitempty"`
	// Plugins: what "plugins.install" installs on every chosen site.
	Plugins []PluginChoice `json:"plugins,omitempty"`
}

// PluginChoice is one plugin of "plugins.install": from the own repository (repo) or from
// WordPress.org (wporg).
type PluginChoice struct {
	Source string `json:"source"`
	Slug   string `json:"slug"`
	// Version pins the choice to one version; empty means the current one for the site.
	Version string `json:"version,omitempty"`
}

// InstallPlugins installs several plugins on several sites in one job.
const InstallPlugins = "plugins.install"

// maxPluginChoices bounds the plugins or themes of one job and the plugins of a bundle. It only
// keeps a request within reason; what a site has installed lies far below it.
const maxPluginChoices = 500

// tooManyChoices is the answer to a request beyond maxPluginChoices.
func tooManyChoices() error {
	return InvalidP("errors.too_many_plugins", lang.Params{"max": maxPluginChoices})
}

// UpdateKey names one pending update of a site: kind is plugin (target: its file), theme
// (target: its slug), translations or core.
func UpdateKey(siteID, kind, target string) string { return siteID + "|" + kind + "|" + target }

// wanted reports whether a pending update is part of an "update.all" job.
func (req JobRequest) wanted(siteID, kind, target string) bool {
	if len(req.Only) == 0 {
		return kind != "core"
	}
	key := UpdateKey(siteID, kind, target)
	for _, k := range req.Only {
		if k == key {
			return true
		}
	}
	return false
}

// plannedItem is a job item together with the permission it needs.
type plannedItem struct {
	item  store.JobItem
	site  store.Site
	level int
}

// JobPlan is the validated result of planning a request.
type JobPlan struct {
	Kind      string
	Title     string
	Sensitive bool
	items     []plannedItem
	closing   []plannedItem // one inventory per changed site, run after everything else
	Skipped   []string
}

func itemArgs(actor string, args map[string]any) string {
	args["_actor"] = actor
	raw, _ := json.Marshal(args)
	return string(raw)
}

// PlanJob turns a request into job items. It checks capabilities, channel rules and
// permissions per site; sites that cannot take part are listed in Skipped.
func (a *App) PlanJob(req JobRequest, actor string, grants auth.Grants) (*JobPlan, error) {
	if len(req.SiteIDs) == 0 {
		return nil, Invalid("errors.no_site_selected")
	}
	if req.Action == InstallPlugins {
		if req.BundleID != 0 {
			sub, bundle, err := a.bundleRequest(req)
			if err != nil {
				return nil, err
			}
			sub.BundleID = 0
			plan, err := a.planInstallPlugins(sub, actor, grants)
			if err != nil {
				return nil, err
			}
			sites := map[string]bool{}
			for _, it := range plan.items {
				sites[it.site.ID] = true
			}
			title := lang.Ref("jobs.title_bundle", lang.Params{"name": bundle.Name})
			if len(sites) > 1 {
				plan.Title = lang.Ref("jobs.title_many", lang.Params{"title": title, "count": len(sites)})
			} else {
				plan.Title = lang.Ref("jobs.title_one", lang.Params{"title": title, "site": plan.items[0].site.Name})
			}
			return plan, nil
		}
		return a.planInstallPlugins(req, actor, grants)
	}
	if len(req.Files) > 0 && (req.Action == "plugin.activate" || req.Action == "plugin.deactivate" || req.Action == "plugin.delete") {
		return a.planManyPlugins(req, actor, grants)
	}
	if len(req.Themes) > 0 && req.Action == ThemeDelete {
		return a.planManyThemes(req, actor, grants)
	}
	plan := &JobPlan{Kind: req.Action}
	if req.Action == SettingsApply && req.Settings != nil {
		if len(req.Settings.Values) > 0 {
			req.Settings.ref = a.pendingValues.put(req.Settings.Values)
		}
		// Rights on several sites at once need a confirmed sign-in, as on one.
		plan.Sensitive = len(req.Settings.Caps) > 0
	}
	var version *store.PluginVersion
	if req.VersionID != 0 {
		v, err := a.Store.Version(req.VersionID)
		if err != nil {
			return nil, Fail(http.StatusNotFound, "NOT_FOUND", "errors.version_missing")
		}
		version, req.Slug = &v, v.Slug
	}
	var closing []plannedItem
	seen := map[string]bool{}
	for _, id := range req.SiteIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		site, err := a.Store.Site(id)
		if err != nil {
			continue
		}
		if site.Status != "paired" {
			plan.Skipped = append(plan.Skipped, lang.Ref("jobs.skipped", lang.Params{"site": site.Name, "reason": lang.Ref("jobs.reason_not_paired", nil)}))
			continue
		}
		var items []plannedItem
		var reason string
		if req.Action == SettingsApply {
			items, reason = a.planSettings(req, site, actor)
		} else if req.Action == PrivacyFetch {
			// Read by this instance in any case, also for sites of a coupled instance.
			if reason = privacyAllowed(site); reason == "" {
				items = []plannedItem{{site: site, level: auth.LevelManage, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: PrivacyFetch,
					Label: lang.Ref("jobs.label_privacy", nil), Args: itemArgs(actor, map[string]any{"api": SettingsAPI})}}}
			}
		} else {
			items, reason = a.planForSite(req, site, version, actor)
		}
		if reason != "" {
			plan.Skipped = append(plan.Skipped, lang.Ref("jobs.skipped", lang.Params{"site": site.Name, "reason": reason}))
			continue
		}
		for _, it := range items {
			if grants.On(site) < it.level {
				return nil, FailP(http.StatusForbidden, "FORBIDDEN", "errors.site_forbidden", lang.Params{"site": site.Name})
			}
		}
		plan.items = append(plan.items, items...)
		// Whatever changes a site ends with one inventory in a request of its own: only then
		// the site reports what it really looks like afterwards. The owning instance does
		// this itself for its sites.
		if site.RemoteID == 0 && (changes(items) || req.Action == BackupRestore) {
			closing = append(closing, plannedItem{site: site, level: auth.LevelRead, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: store.FinalReport, Label: lang.Ref("jobs.label_inventory", nil), Args: itemArgs(actor, map[string]any{})}})
		}
	}
	plan.closing = closing
	a.dropOpenWork(plan)
	if len(plan.items) == 0 {
		return nil, nothingLeft(plan)
	}
	sites := map[string]bool{}
	for _, it := range plan.items {
		sites[it.site.ID] = true
	}
	switch req.Action {
	case "repo.install":
		plan.Title = lang.Ref("jobs.title_distribute", lang.Params{"name": req.Slug})
	case "wporg.install":
		plan.Title = lang.Ref("jobs.title_install", lang.Params{"name": req.Slug})
		plan.Sensitive = len(sites) > 1
	case "plugin.update":
		plan.Title = lang.Ref("jobs.title_plugin_update", lang.Params{"name": req.File})
	case "update.all":
		plan.Title = lang.Ref("jobs.title_all_updates", nil)
		if len(req.Only) > 0 {
			plan.Title = lang.Ref("jobs.title_chosen_updates", nil)
			// WordPress itself on several sites at once needs a confirmed sign-in, as on its own.
			core := map[string]bool{}
			for _, it := range plan.items {
				if it.item.Command == "core.update" || strings.Contains(it.item.Args, `"action":"core.update"`) {
					core[it.site.ID] = true
				}
			}
			plan.Sensitive = len(core) > 1
		}
	case "theme.update":
		plan.Title = lang.Ref("jobs.title_theme_update", lang.Params{"name": req.Theme})
	case "translations.update":
		plan.Title = lang.Ref("jobs.title_translations", nil)
	case "core.update":
		plan.Title = lang.Ref("jobs.title_core", nil)
		plan.Sensitive = len(sites) > 1
	case "plugin.activate":
		plan.Title = lang.Ref("jobs.title_activate", lang.Params{"name": req.File})
	case "plugin.deactivate":
		plan.Title = lang.Ref("jobs.title_deactivate", lang.Params{"name": req.File})
	case "plugin.delete":
		plan.Title = lang.Ref("jobs.title_delete", lang.Params{"name": req.File})
		plan.Sensitive = len(sites) > 1
	case ThemeInstall:
		plan.Title = lang.Ref("jobs.title_theme_install", lang.Params{"name": req.Theme})
		plan.Sensitive = len(sites) > 1
	case ThemeActivate:
		plan.Title = lang.Ref("jobs.title_theme_activate", lang.Params{"name": req.Theme})
		// A new theme on several sites at once needs a confirmed sign-in.
		plan.Sensitive = len(sites) > 1
	case ThemeDelete:
		plan.Title = lang.Ref("jobs.title_theme_delete", lang.Params{"name": req.Theme})
		plan.Sensitive = len(sites) > 1
	case ReplacePlugin:
		plan.Title = lang.Ref("jobs.title_replace", lang.Params{"name": req.Slug})
		// Deleting a plugin on several sites at once needs a confirmed sign-in, as on its own.
		plan.Sensitive = req.DeleteOld && len(sites) > 1
	case "plugins.cleanup":
		plan.Title = lang.Ref("jobs.title_cleanup", nil)
		plan.Sensitive = len(sites) > 1
	case "security.check":
		plan.Title = lang.Ref("jobs.label_scan", nil)
	case StagingCreate:
		plan.Title = lang.Ref("jobs.label_staging_create", nil)
		if req.Staging != nil && req.Staging.Rebuild {
			plan.Title = lang.Ref("jobs.label_staging_rebuild", nil)
		}
	case StagingDelete:
		plan.Title = lang.Ref("jobs.label_staging_delete", nil)
	case StagingPublish:
		scope := ""
		if req.Staging != nil {
			scope = req.Staging.Scope
		}
		plan.Title = publishLabel(scope)
		// Replacing the files or the whole site needs a confirmed sign-in.
		plan.Sensitive = true
	case PackCode:
		plan.Title = lang.Ref("jobs.title_pack", nil)
	case BackupCreate:
		plan.Title = lang.Ref("jobs.label_backup", nil)
	case BackupRestore:
		plan.Title = lang.Ref("jobs.title_restore", nil)
		plan.Sensitive = true
	case SiteMove:
		plan.Title = lang.Ref("jobs.title_move", nil)
		plan.Sensitive = true
	case SettingsApply:
		plan.Title = lang.Ref("jobs.title_settings", nil)
		if req.Settings != nil && len(req.Settings.Values) == 0 && len(req.Settings.Caps) > 0 {
			plan.Title = lang.Ref("jobs.title_modules", nil)
		}
	case "refresh":
		plan.Title = lang.Ref("jobs.title_refresh", nil)
	case PrivacyFetch:
		plan.Title = lang.Ref("jobs.title_privacy", nil)
	}
	if len(sites) > 1 {
		plan.Title = lang.Ref("jobs.title_many", lang.Params{"title": plan.Title, "count": len(sites)})
	} else {
		plan.Title = lang.Ref("jobs.title_one", lang.Params{"title": plan.Title, "site": plan.items[0].site.Name})
	}
	return plan, nil
}

// CreateJob stores a planned job and wakes the workers.
func (a *App) CreateJob(plan *JobPlan, actor, ip string) (int64, error) {
	// Checked again while no other job is stored: two clicks at the same moment give one job.
	a.createMu.Lock()
	defer a.createMu.Unlock()
	a.dropOpenWork(plan)
	if len(plan.items) == 0 {
		return 0, nothingLeft(plan)
	}
	items := make([]store.JobItem, 0, len(plan.items)+len(plan.closing))
	for _, p := range plan.items {
		items = append(items, p.item)
	}
	for _, p := range plan.closing {
		items = append(items, p.item)
	}
	id, err := a.Store.CreateJob(plan.Kind, plan.Title, actor, items)
	if err != nil {
		return 0, err
	}
	// Somebody waits for the result: sites in pull mode take the work at once.
	for _, p := range plan.items {
		a.AttendSite(p.site)
	}
	a.Store.Audit(actor, ip, "job.create", "", lang.Ref("auditlog.job_created", lang.Params{"id": id, "title": plan.Title}))
	a.Wake()
	return id, nil
}

// CommandLevel is the right on a site that a step of a job needs: installing updates takes
// "update", everything else that changes a site takes "manage". For a step that a coupled
// instance carries out, the action named in its arguments decides.
func CommandLevel(command, args string) int {
	if command == "remote.job" {
		var a struct {
			Action string `json:"action"`
		}
		json.Unmarshal([]byte(args), &a)
		command = a.Action
	}
	switch command {
	case "plugin.update", "theme.update", "translations.update", "update.all", "report":
		return auth.LevelUpdate
	}
	return auth.LevelManage
}
