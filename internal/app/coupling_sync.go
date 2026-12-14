package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"sort"
	"strings"
	"time"

	"lighthouse/internal/store"
)

// SyncDueRemotes refreshes the copies of all coupled instances whose last synchronisation is old enough.
func (a *App) SyncDueRemotes(now time.Time) {
	remotes, err := a.Store.RemoteInstances()
	if err != nil {
		return
	}
	for _, ri := range remotes {
		if ri.SyncedAt > now.Add(-remoteSyncInterval).Unix() {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		a.syncAndPush(ctx, ri, false)
		cancel()
	}
}

// SyncRemote loads the sites of a coupled instance and updates the local copies.
func (a *App) SyncRemote(ctx context.Context, ri store.RemoteInstance) error {
	return a.syncAndPush(ctx, ri, true)
}

// syncAndPush synchronises a coupled instance and then hands over the own plugins marked for it.
func (a *App) syncAndPush(ctx context.Context, ri store.RemoteInstance, force bool) error {
	err := a.syncRemote(ctx, ri, "")
	if err != nil {
		a.Store.SetRemoteSync(ri.ID, "", "", "", err.Error())
		return err
	}
	if fresh, err := a.Store.RemoteInstance(ri.ID); err == nil {
		a.pushTo(ctx, fresh, force)
	}
	return nil
}

// syncRemote synchronises all sites, or only the one with the given remote id.
func (a *App) syncRemote(ctx context.Context, ri store.RemoteInstance, onlyRemoteSiteID string) error {
	var info remoteInfo
	if err := a.remoteCall(ctx, ri, http.MethodGet, "/info", nil, &info, systemActor); err != nil {
		return err
	}
	if ri.RemoteInstanceID != "" && info.InstanceID != ri.RemoteInstanceID {
		return FailP(http.StatusBadGateway, "REMOTE", "errors.remote_other_instance", lang.Params{"name": ri.Name})
	}
	a.Store.SetRemoteGrants(ri.ID, info.grantsSites(), info.Repo)
	var sites []remoteSite
	if ri.UseSites && info.grantsSites() {
		if err := a.remoteCall(ctx, ri, http.MethodGet, "/sites", nil, &sites, systemActor); err != nil {
			return err
		}
	}
	local, err := a.Store.RemoteSites(ri.ID)
	if err != nil {
		return err
	}
	byRemoteID := map[string]store.Site{}
	for _, s := range local {
		byRemoteID[s.RemoteSiteID] = s
	}
	// A site keeps the site group it has in its own instance: the group of the same name here,
	// created when it does not exist yet. Who may see it here follows from that group.
	groupIDs := map[string]int64{}
	if groups, err := a.Store.Groups(); err == nil {
		for _, g := range groups {
			groupIDs[strings.ToLower(g.Name)] = g.ID
		}
	}
	groupFor := func(name string) int64 {
		name = reportText(name, 80)
		if name == "" {
			return ri.GroupID
		}
		if id, ok := groupIDs[strings.ToLower(name)]; ok {
			return id
		}
		id, err := a.Store.CreateGroup(name)
		if err != nil {
			return ri.GroupID
		}
		groupIDs[strings.ToLower(name)] = id
		a.Store.Audit(systemActor, "", "group.create", name, lang.Ref("auditlog.group_taken", lang.Params{"instance": ri.Name}))
		return id
	}
	// A site this instance reaches directly is listed once: as its own site, not as a copy.
	direct := map[string]bool{}
	if all, err := a.Store.Sites(); err == nil {
		for _, s := range all {
			if s.RemoteID == 0 && s.SiteUID != "" {
				direct[s.SiteUID] = true
			}
		}
	}
	seen := map[string]bool{}
	duplicate := map[string]bool{}
	skipped := []string{}
	for _, rs := range sites {
		if uid := cleanUID(rs.SiteUID); uid != "" && direct[uid] {
			duplicate[rs.ID] = true
			skipped = append(skipped, reportText(rs.Name, 120))
			continue
		}
		seen[rs.ID] = true
		if onlyRemoteSiteID != "" && rs.ID != onlyRemoteSiteID {
			continue
		}
		old, known := byRemoteID[rs.ID]
		copySite := rs.Site
		copySite.RemoteID, copySite.RemoteSiteID, copySite.GroupID = ri.ID, rs.ID, groupFor(rs.GroupName)
		copySite.RemoteLevel, copySite.RemoteLogin = rs.Level, rs.CanLogin
		copySite.ID = newUUID()
		id, err := a.Store.UpsertRemoteSite(copySite)
		if err != nil {
			return err
		}
		// The inventory is fetched only when something visible changed.
		if known && onlyRemoteSiteID == "" && old.ReportAt == rs.ReportAt && old.UpdateCount == rs.UpdateCount && old.PluginCount == rs.PluginCount && old.Report != "" &&
			old.SecurityFindings == rs.SecurityFindings {
			continue
		}
		var detail struct {
			Plugins  []store.SitePlugin `json:"plugins"`
			Themes   []store.SiteTheme  `json:"themes"`
			Report   json.RawMessage    `json:"report"`
			Security *SecurityView      `json:"security"`
			// History is the history of the findings the owning instance keeps (1.10 and later).
			History *[]store.GoneFinding `json:"finding_history"`
		}
		if err := a.remoteCall(ctx, ri, http.MethodGet, "/sites/"+rs.ID, nil, &detail, systemActor); err != nil {
			return err
		}
		if err := a.Store.SaveRemoteInventory(id, string(detail.Report), detail.Plugins, detail.Themes, old.ReportAt); err != nil {
			return err
		}
		// The owning instance evaluates its sites; the copy only shows the result.
		if detail.Security != nil {
			// What the copy listed before and the owning instance no longer reports goes into the history.
			if detail.History != nil {
				a.takeOverFindingHistory(id, *detail.History)
			} else if before := a.Store.SiteSecurity(id); known && before.EvaluatedAt != 0 && json.Valid(detail.Security.Findings) {
				if fresh, err := a.Store.Site(id); err == nil {
					a.noteGoneFindings(fresh, before.Findings, findingKeys(string(detail.Security.Findings)), passedKeys(string(detail.Security.PassedList)), detail.Plugins)
				}
			}
			a.Store.SaveRemoteFindings(id, string(detail.Security.Findings), string(detail.Security.PassedList), string(detail.Security.Covered), detail.Security.Passed, detail.Security.ProbeAt, detail.Security.ScanAt)
		}
	}
	if onlyRemoteSiteID == "" {
		for _, s := range local {
			if !seen[s.RemoteSiteID] {
				reason := lang.Ref("remote_texts.site_withdrawn", lang.Params{"instance": ri.Name})
				if duplicate[s.RemoteSiteID] {
					reason = "@remote_texts.site_direct"
				}
				a.Store.SkipQueuedItems(s.ID, reason)
				a.Store.DeleteSite(s.ID)
			}
		}
		sort.Strings(skipped)
		a.Store.SetRemoteSkipped(ri.ID, skipped)
	}
	// Capabilities of the copies may have changed, and with them the frames this instance allows.
	a.forgetFrameSources()
	if onlyRemoteSiteID == "" {
		if ri.UseRepo && info.Repo {
			if err := a.syncRemoteRepo(ctx, ri); err != nil {
				return err
			}
		} else {
			a.dropRemoteRepo(ri)
		}
	}
	a.Store.SetRemoteSync(ri.ID, info.InstanceID, info.Name, info.Version, "")
	a.Store.SetRemotePackages(ri.ID, info.Packages)
	if onlyRemoteSiteID == "" && ri.UseSites && info.grantsSites() {
		a.remoteActivity(ctx, ri)
	}
	return nil
}

// remoteOf loads the coupled instance a site copy belongs to.
func (a *App) remoteOf(site store.Site) (store.RemoteInstance, error) {
	ri, err := a.Store.RemoteInstance(site.RemoteID)
	if err != nil {
		return ri, Fail(http.StatusConflict, "REMOTE", "errors.site_coupling_gone")
	}
	return ri, nil
}

// remoteRefresh asks the owning instance for a fresh inventory and updates the copy.
func (a *App) remoteRefresh(ctx context.Context, site store.Site, actor string) error {
	ri, err := a.remoteOf(site)
	if err != nil {
		return err
	}
	callErr := a.remoteCall(ctx, ri, http.MethodPost, "/sites/"+site.RemoteSiteID+"/refresh", map[string]any{}, nil, actor)
	if err := a.syncRemote(ctx, ri, site.RemoteSiteID); err != nil && callErr == nil {
		return err
	}
	return callErr
}
