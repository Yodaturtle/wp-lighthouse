package api

import (
	"errors"
	"net/http"
	"sort"
	"strconv"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
	"lighthouse/internal/wporg"
)

// ---- WordPress.org store -----------------------------------------------------

func (s *Server) requireStore(c *reqCtx) error {
	// Browsing the store only makes sense for people who may install plugins somewhere.
	if c.grants.MaxLevel() < auth.LevelManage {
		return forbidden()
	}
	return nil
}

func (s *Server) storeSearch(c *reqCtx) (any, error) {
	if err := s.requireStore(c); err != nil {
		return nil, err
	}
	page, _ := strconv.Atoi(c.r.URL.Query().Get("page"))
	res, err := s.app.WPOrg.Search(c.r.Context(), c.r.URL.Query().Get("q"), page)
	if err != nil {
		return nil, app.Fail(http.StatusBadGateway, "WPORG", "errors.wporg_unreachable")
	}
	return res, nil
}

// storeThemes searches the theme directory of WordPress.org.
func (s *Server) storeThemes(c *reqCtx) (any, error) {
	if err := s.requireStore(c); err != nil {
		return nil, err
	}
	themes, err := s.app.WPOrg.SearchThemes(c.r.Context(), c.r.URL.Query().Get("q"))
	if err != nil {
		return nil, app.Fail(http.StatusBadGateway, "WPORG", "errors.wporg_unreachable")
	}
	return map[string]any{"themes": themes}, nil
}

func (s *Server) storePlugin(c *reqCtx) (any, error) {
	if err := s.requireStore(c); err != nil {
		return nil, err
	}
	p, err := s.app.WPOrg.Info(c.r.Context(), c.r.PathValue("slug"))
	if errors.Is(err, wporg.ErrNotFound) {
		return nil, notFound()
	}
	if err != nil {
		return nil, app.Fail(http.StatusBadGateway, "WPORG", "errors.wporg_unreachable")
	}
	return p, nil
}

// ---- plugin overview across all sites ----------------------------------------

type matrixInstall struct {
	SiteID   string `json:"site_id"`
	SiteName string `json:"site_name"`
	Group    string `json:"group_name"`
	File     string `json:"file"`
	Version  string `json:"version"`
	Active   bool   `json:"active"`
	Update   string `json:"update_version"`
	Ignored  bool   `json:"update_ignored"`
	Level    int    `json:"level"`
}

type matrixRow struct {
	Slug     string          `json:"slug"`
	Name     string          `json:"name"`
	Source   string          `json:"source"`
	RepoID   int64           `json:"repo_id"`
	Sites    int             `json:"sites"`
	Active   int             `json:"active"`
	Updates  int             `json:"updates"`
	Versions []string        `json:"versions"`
	Installs []matrixInstall `json:"installs"`
	// Successor names the plugin that takes the place of this one, if the repository notes one.
	Successor     string `json:"successor,omitempty"`
	SuccessorSlug string `json:"successor_slug,omitempty"`
	// URI is the page the plugin names for itself, as one of its sites reports it.
	URI string `json:"uri,omitempty"`
}

// historyRow is one period of a plugin on a site the caller may see.
type historyRow struct {
	store.PluginPeriod
	SiteName string `json:"site_name"`
}

// pluginHistory answers "since when does which version of this plugin run where", as far as
// the inventories show it.
func (s *Server) pluginHistory(c *reqCtx) (any, error) {
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, site := range sites {
		if c.grants.On(site) >= auth.LevelRead {
			names[site.ID] = site.Name
		}
	}
	slug := c.r.PathValue("slug")
	periods, err := s.app.Store.PluginHistory(slug)
	if err != nil {
		return nil, err
	}
	// A theme of the repository has its history among the versions of the sites.
	if p, perr := s.app.Store.PluginBySlug(slug); perr == nil && p.Kind == store.KindTheme {
		if periods, err = s.app.Store.ThemeHistory(slug); err != nil {
			return nil, err
		}
	}
	out := []historyRow{}
	for _, p := range periods {
		if name, ok := names[p.SiteID]; ok {
			out = append(out, historyRow{PluginPeriod: p, SiteName: name})
		}
	}
	return out, nil
}

// siteInventoryHours sets the own inventory period of a site.
func (s *Server) siteInventoryHours(c *reqCtx) (any, error) {
	var in struct {
		Hours int `json:"hours"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	site, err := s.app.Store.Site(c.r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if err := s.app.SetSiteInventoryHours(site.ID, in.Hours); err != nil {
		return nil, err
	}
	detail := lang.Ref("auditlog.inventory_period_set", lang.Params{"hours": in.Hours})
	if in.Hours < 0 {
		detail = "@auditlog.inventory_period_default"
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.inventory_period", site.Name, detail)
	return nil, nil
}

// pluginMatrix answers "which plugin runs where in which version".
func (s *Server) pluginMatrix(c *reqCtx) (any, error) {
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	visible := map[string]store.Site{}
	for _, site := range sites {
		if c.grants.On(site) >= auth.LevelRead {
			visible[site.ID] = site
		}
	}
	all, err := s.app.Store.AllSitePlugins()
	if err != nil {
		return nil, err
	}
	repoIDs := map[string]int64{}
	successors := map[string][2]string{}
	if plugins, err := s.app.Store.Plugins(); err == nil {
		for _, p := range plugins {
			repoIDs[p.Slug] = p.ID
			if p.SuccessorID != 0 {
				successors[p.Slug] = [2]string{p.SuccessorName, p.SuccessorSlug}
			}
		}
	}
	rows := map[string]*matrixRow{}
	for _, p := range all {
		site, ok := visible[p.SiteID]
		if !ok {
			continue
		}
		row := rows[p.Slug]
		if row == nil {
			row = &matrixRow{Slug: p.Slug, Name: p.Name, Source: p.Source, RepoID: repoIDs[p.Slug], Versions: []string{}, Installs: []matrixInstall{},
				Successor: successors[p.Slug][0], SuccessorSlug: successors[p.Slug][1]}
			rows[p.Slug] = row
		}
		if row.URI == "" {
			row.URI = p.URI
		}
		row.Sites++
		if p.Active {
			row.Active++
		}
		if p.UpdateVersion != "" && !p.UpdateIgnored {
			row.Updates++
		}
		seen := false
		for _, v := range row.Versions {
			seen = seen || v == p.Version
		}
		if !seen {
			row.Versions = append(row.Versions, p.Version)
		}
		row.Installs = append(row.Installs, matrixInstall{SiteID: site.ID, SiteName: site.Name, Group: site.GroupName, File: p.File,
			Version: p.Version, Active: p.Active, Update: p.UpdateVersion, Ignored: p.UpdateIgnored, Level: s.viewSite(c, site).Level})
	}
	out := make([]*matrixRow, 0, len(rows))
	for _, row := range rows {
		sort.Slice(row.Versions, func(i, j int) bool { return repo.CompareVersions(row.Versions[i], row.Versions[j]) > 0 })
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
