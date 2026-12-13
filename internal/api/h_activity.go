package api

import (
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// siteActivity lists the activity log of a site. It names the accounts that acted, so it needs
// the level to manage the site.
func (s *Server) siteActivity(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	return s.app.SiteActivity(c.r.Context(), c.language(), site, c.r.URL.Query(), c.actor())
}

// siteActivityFetch fetches the new activity of a site at once.
func (s *Server) siteActivityFetch(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	n, err := s.app.RefreshActivity(c.r.Context(), site, c.actor())
	if err != nil {
		return nil, err
	}
	return map[string]any{"new": n}, nil
}

// siteActivityDiff shows the comparison of a changed text. It shows content of the site.
func (s *Server) siteActivityDiff(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	id, _ := strconv.ParseInt(c.r.PathValue("aid"), 10, 64)
	if id <= 0 {
		return nil, notFound()
	}
	diff, err := s.app.ActivityDiff(c.r.Context(), site, id, c.actor())
	if err != nil {
		return nil, err
	}
	return map[string]any{"diff": json.RawMessage(diff)}, nil
}

// activitySites are the own sites whose activity the account may read: those it manages and
// has not hidden. With narrow only those the query names with "site", if it names any.
func (s *Server) activitySites(c *reqCtx, narrow bool) ([]store.Site, error) {
	all, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	chosen := c.r.URL.Query()["site"]
	out := []store.Site{}
	for _, site := range all {
		if site.RemoteID != 0 || c.grants.On(site) < auth.LevelManage || c.grants.Hidden.Sites[site.ID] {
			continue
		}
		if narrow && len(chosen) > 0 && !slices.Contains(chosen, site.ID) {
			continue
		}
		out = append(out, site)
	}
	return out, nil
}

func siteIDs(sites []store.Site) []string {
	out := make([]string, 0, len(sites))
	for _, site := range sites {
		out = append(out, site.ID)
	}
	return out
}

// activityList lists the activity of all sites the account manages, with the sites and accounts
// to filter by.
func (s *Server) activityList(c *reqCtx) (any, error) {
	allowed, err := s.activitySites(c, false)
	if err != nil {
		return nil, err
	}
	chosen, err := s.activitySites(c, true)
	if err != nil {
		return nil, err
	}
	page, err := s.app.ListActivity(c.language(), siteIDs(chosen), app.ActivityQuery(c.r.URL.Query()))
	if err != nil {
		return nil, err
	}
	page.Actors, _ = s.app.Store.ActivityActors(siteIDs(allowed))
	type siteRef struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	refs := []siteRef{}
	for _, site := range allowed {
		refs = append(refs, siteRef{site.ID, site.Name})
	}
	return map[string]any{"items": page.Items, "total": page.Total, "actors": page.Actors, "sites": refs}, nil
}

// activityExport sends the activity as a table, filtered like the list.
func (s *Server) activityExport(c *reqCtx) (any, error) {
	sites, err := s.activitySites(c, true)
	if err != nil {
		return nil, err
	}
	f := app.ActivityQuery(c.r.URL.Query())
	f.Sites, f.Limit, f.Offset = siteIDs(sites), 50000, 0
	list, err := s.app.Store.ActivityList(f)
	if err != nil {
		return nil, err
	}
	l := c.language()
	rows := [][]string{}
	plain := func(v string) string {
		if v != "" && v[0] == '@' {
			return "\u200b" + v
		}
		return v
	}
	for _, e := range list {
		via := ""
		if e.Via != "" {
			via = l.T("activity.via_"+e.Via, nil)
		}
		cat := e.Cat
		if l.Has("activity.cat_" + e.Cat) {
			cat = l.T("activity.cat_"+e.Cat, nil)
		}
		rows = append(rows, []string{l.DateTimeSeconds(time.Unix(e.TS, 0)), plain(e.SiteName), cat, app.ActivityText(l, e), plain(app.ObjectText(l, e)), plain(e.Actor), via})
	}
	writeCSV(c, "activity.file_name", []string{"@export.time", "@activity.col_site", "@activity.col_cat", "@activity.col_action", "@activity.col_object", "@activity.col_actor", "@activity.col_via"}, rows)
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.export_activity")
	return nil, errHandled
}

// mayManageRuleGroup tells whether the account may maintain the rules of a group: a central rule
// (group 0) only a system administrator, a rule of a group whoever manages the group.
func (s *Server) mayManageRuleGroup(c *reqCtx, groupID int64) bool {
	if c.remote {
		return false
	}
	if c.grants.Sysadmin {
		return true
	}
	return groupID != 0 && c.grants.Level(groupID) >= auth.LevelManage && !c.grants.Hidden.Groups[groupID]
}

// ruleChoices are the groups and sites the account may name in a rule.
func (s *Server) ruleChoices(c *reqCtx) ([]map[string]any, []map[string]any, []string, error) {
	groups, err := s.app.Store.Groups()
	if err != nil {
		return nil, nil, nil, err
	}
	groupList := []map[string]any{}
	allowed := map[int64]bool{}
	for _, g := range groups {
		if s.mayManageRuleGroup(c, g.ID) {
			allowed[g.ID] = true
			groupList = append(groupList, map[string]any{"id": g.ID, "name": g.Name})
		}
	}
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, nil, nil, err
	}
	siteList := []map[string]any{}
	ids := []string{}
	for _, site := range sites {
		if !allowed[site.GroupID] || c.grants.On(site) < auth.LevelManage || (site.RemoteID != 0 && site.RemoteLevel < int(auth.LevelManage)) {
			continue
		}
		if !c.grants.Sysadmin && c.grants.Hidden.Sites[site.ID] {
			continue
		}
		siteList = append(siteList, map[string]any{"id": site.ID, "name": site.Name, "group_id": site.GroupID, "remote": site.RemoteID != 0})
		ids = append(ids, site.ID)
	}
	return groupList, siteList, ids, nil
}

// activityRules lists the rules of the notifications the account maintains, with the groups,
// sites, areas and the accounts known from the activity of those sites, for choosing.
func (s *Server) activityRules(c *reqCtx) (any, error) {
	if c.remote {
		return nil, forbidden()
	}
	groups, sites, ids, err := s.ruleChoices(c)
	if err != nil {
		return nil, err
	}
	if !c.grants.Sysadmin && len(groups) == 0 {
		return nil, forbidden()
	}
	all, err := s.app.Store.ActivityRules()
	if err != nil {
		return nil, err
	}
	rules := []store.ActivityRule{}
	for _, r := range all {
		if s.mayManageRuleGroup(c, r.GroupID) {
			rules = append(rules, r)
		}
	}
	var actors []string
	if c.grants.Sysadmin {
		actors, err = s.app.Store.ActivityActors(nil)
	} else {
		actors, err = s.app.Store.ActivityActors(ids)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"rules": rules, "actors": actors, "cats": app.ActivityCats, "groups": groups, "sites": sites, "central": c.grants.Sysadmin}, nil
}

// activityRuleSave creates or changes a rule.
func (s *Server) activityRuleSave(c *reqCtx) (any, error) {
	var in app.ActivityRuleInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	var id int64
	if raw := c.r.PathValue("id"); raw != "" {
		id, _ = strconv.ParseInt(raw, 10, 64)
		if id <= 0 {
			return nil, notFound()
		}
		old, err := s.app.Store.ActivityRuleByID(id)
		if err != nil || !s.mayManageRuleGroup(c, old.GroupID) {
			return nil, notFound()
		}
	}
	if !s.mayManageRuleGroup(c, in.GroupID) {
		return nil, forbidden()
	}
	if err := s.checkRuleScope(c, in); err != nil {
		return nil, err
	}
	return s.app.SaveActivityRule(id, in, c.actor(), c.ip)
}

// checkRuleScope makes sure the groups and sites a rule names exist and the account may name them.
func (s *Server) checkRuleScope(c *reqCtx, in app.ActivityRuleInput) error {
	switch in.Scope {
	case "all":
		if !c.grants.Sysadmin || in.GroupID != 0 {
			return app.Invalid("activity.rule_scope_invalid")
		}
	case "groups":
		groups, err := s.app.Store.Groups()
		if err != nil {
			return err
		}
		for _, id := range in.Groups {
			if !slices.ContainsFunc(groups, func(g store.SiteGroup) bool { return g.ID == id }) || !s.mayManageRuleGroup(c, id) {
				return app.Invalid("activity.rule_groups_missing")
			}
		}
	case "sites":
		for _, id := range in.Sites {
			site, err := s.app.Store.Site(id)
			if err != nil || !s.mayManageRuleGroup(c, site.GroupID) || c.grants.On(site) < auth.LevelManage {
				return app.Invalid("activity.rule_sites_missing")
			}
		}
	}
	return nil
}

// activityRuleDelete removes a rule.
func (s *Server) activityRuleDelete(c *reqCtx) (any, error) {
	id, _ := strconv.ParseInt(c.r.PathValue("id"), 10, 64)
	if id <= 0 {
		return nil, notFound()
	}
	if r, err := s.app.Store.ActivityRuleByID(id); err != nil || !s.mayManageRuleGroup(c, r.GroupID) {
		return nil, notFound()
	}
	if err := s.app.DeleteActivityRule(id, c.actor(), c.ip); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true}, nil
}
