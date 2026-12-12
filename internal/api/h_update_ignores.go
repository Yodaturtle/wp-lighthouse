package api

import (
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// ignoreView is a rule with the name of its site.
type ignoreView struct {
	store.UpdateIgnore
	SiteName string `json:"site_name"`
	// Removable: the account may take the rule back.
	Removable bool `json:"removable"`
}

// ignoreViews lists the rules an account sees: those for all sites, and those of sites it sees.
func (s *Server) ignoreViews(c *reqCtx) ([]ignoreView, error) {
	rules, err := s.app.Store.UpdateIgnores()
	if err != nil {
		return nil, err
	}
	sites := map[string]store.Site{}
	all, _ := s.app.Store.Sites()
	for _, site := range all {
		sites[site.ID] = site
	}
	out := []ignoreView{}
	for _, r := range rules {
		v := ignoreView{UpdateIgnore: r, Removable: c.grants.Sysadmin}
		if r.SiteID != "" {
			site, ok := sites[r.SiteID]
			if !ok || !s.visible(c, site) {
				continue
			}
			v.SiteName, v.Removable = site.Name, s.viewSite(c, site).Level >= auth.LevelManage
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) updateIgnoreList(c *reqCtx) (any, error) {
	return s.ignoreViews(c)
}

// updateIgnoreAdd stores a rule: for one site by an account that manages it, for all sites by a
// system administrator.
func (s *Server) updateIgnoreAdd(c *reqCtx) (any, error) {
	var in struct {
		SiteID  string `json:"site_id"`
		Kind    string `json:"kind"`
		Slug    string `json:"slug"`
		Version string `json:"version"`
		Note    string `json:"note"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	var site *store.Site
	if in.SiteID == "" {
		if !c.grants.Sysadmin {
			return nil, forbidden()
		}
	} else {
		found, err := s.app.Store.Site(in.SiteID)
		if err != nil || !s.visible(c, found) {
			return nil, notFound()
		}
		if s.viewSite(c, found).Level < auth.LevelManage {
			return nil, forbidden()
		}
		site = &found
	}
	if err := s.app.IgnoreUpdate(site, in.Kind, in.Slug, in.Version, in.Note, c.actor(), c.ip); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func (s *Server) updateIgnoreDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	rules, err := s.ignoreViews(c)
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if r.ID != id {
			continue
		}
		if !r.Removable {
			return nil, forbidden()
		}
		if err := s.app.RestoreUpdate(r.UpdateIgnore, r.SiteName, c.actor(), c.ip); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	}
	return nil, notFound()
}
