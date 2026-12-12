package api

import (
	"strconv"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// hiddenList lists the groups and sites the account has hidden for itself.
func (s *Server) hiddenList(c *reqCtx) (any, error) {
	return s.app.Store.HiddenList(c.user.ID)
}

// hiddenTargetOf finds the group or site of a request to hide or show: its name, its group and
// the name of that group.
func (s *Server) hiddenTargetOf(kind, ref string) (name string, groupID int64, groupName string, err error) {
	switch kind {
	case store.HiddenGroup:
		id, perr := strconv.ParseInt(ref, 10, 64)
		if perr != nil {
			return "", 0, "", notFound()
		}
		g, gerr := s.app.Store.Group(id)
		if gerr != nil {
			return "", 0, "", notFound()
		}
		return g.Name, g.ID, g.Name, nil
	case store.HiddenSite:
		site, serr := s.app.Store.Site(ref)
		if serr != nil {
			return "", 0, "", notFound()
		}
		return site.Name, site.GroupID, site.GroupName, nil
	}
	return "", 0, "", app.Invalid("errors.hidden_kind")
}

// hide hides a group or site for the account. The accounts with access to the group hear of it.
func (s *Server) hide(c *reqCtx) (any, error) {
	var in struct {
		Kind string `json:"kind"`
		Ref  string `json:"ref"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	name, groupID, groupName, err := s.hiddenTargetOf(in.Kind, in.Ref)
	if err != nil {
		return nil, err
	}
	// Only what the account sees can be hidden.
	level := c.grants.Level(groupID)
	if in.Kind == store.HiddenSite {
		level = c.grants.SiteLevel(in.Ref, groupID)
	}
	if level < auth.LevelRead {
		return nil, notFound()
	}
	if s.app.Store.SetHidden(c.user.ID, in.Kind, in.Ref, true) {
		s.app.Store.Audit(c.actor(), c.ip, "account.hide", name, map[string]string{store.HiddenGroup: "@auditlog.hidden_group", store.HiddenSite: "@auditlog.hidden_site"}[in.Kind])
		s.app.TellHidden(*c.user, in.Kind, name, groupID, groupName, true)
	}
	return map[string]any{"hidden": true}, nil
}

// unhide shows a hidden group or site again. The accounts with access to the group hear of it.
func (s *Server) unhide(c *reqCtx) (any, error) {
	kind, ref := c.r.PathValue("kind"), c.r.PathValue("ref")
	name, groupID, groupName, err := s.hiddenTargetOf(kind, ref)
	if err != nil {
		return nil, err
	}
	if !s.app.Store.SetHidden(c.user.ID, kind, ref, false) {
		return nil, notFound()
	}
	s.app.Store.Audit(c.actor(), c.ip, "account.show", name, map[string]string{store.HiddenGroup: "@auditlog.shown_group", store.HiddenSite: "@auditlog.shown_site"}[kind])
	s.app.TellHidden(*c.user, kind, name, groupID, groupName, false)
	return map[string]any{"hidden": false}, nil
}
