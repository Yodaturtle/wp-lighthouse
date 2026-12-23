package api

import (
	"net/http"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/storage"
	"lighthouse/internal/store"
)

// storagePages are the pages a sign-in at a provider may lead back to.
var storagePages = map[string]bool{"settings/storages": true, "backups/storages": true}

// managedGroups are the groups whose storages the account manages.
func (s *Server) managedGroups(c *reqCtx) []store.SiteGroup {
	groups, _ := s.app.Store.Groups()
	var out []store.SiteGroup
	for _, g := range groups {
		if c.grants.Sysadmin || c.grants.Level(g.ID) >= auth.LevelManage {
			if !c.grants.Hidden.Groups[g.ID] || c.grants.Sysadmin {
				out = append(out, g)
			}
		}
	}
	return out
}

// mayManageStorage tells whether the account may change a storage: a central one only a system
// administrator, one of a group whoever manages the group.
func (s *Server) mayManageStorage(c *reqCtx, groupID int64) bool {
	if c.remote {
		return false
	}
	if groupID == 0 {
		return c.grants.Sysadmin
	}
	return c.grants.Sysadmin || c.grants.Level(groupID) >= auth.LevelManage
}

// storageListItem is a central storage as somebody sees it who may use it but not change it.
type storageListItem struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	GroupID  int64  `json:"group_id"`
	ReadOnly bool   `json:"read_only"`
}

// storagesList lists the storages the account manages, and the central ones it may use.
func (s *Server) storagesList(c *reqCtx) (any, error) {
	if c.remote {
		return nil, forbidden()
	}
	groups := s.managedGroups(c)
	if !c.grants.Sysadmin && len(groups) == 0 {
		return nil, forbidden()
	}
	all, err := s.app.Store.Storages()
	if err != nil {
		return nil, err
	}
	out := []any{}
	for _, st := range all {
		switch {
		case s.mayManageStorage(c, st.GroupID):
			out = append(out, s.app.ViewStorage(st))
		case st.GroupID == 0:
			out = append(out, storageListItem{ID: st.ID, Name: st.Name, Kind: st.Kind, ReadOnly: true})
		}
	}
	groupList := []map[string]any{}
	for _, g := range groups {
		groupList = append(groupList, map[string]any{"id": g.ID, "name": g.Name})
	}
	res := map[string]any{"storages": out, "groups": groupList, "central": c.grants.Sysadmin, "kinds": storage.Kinds, "redirect": ""}
	if s.app.BaseURL() != "" {
		res["redirect"] = s.app.BaseURL() + "/auth/storage/callback"
	}
	if c.grants.Sysadmin {
		repo := ""
		if st, ok := s.app.Store.RepositoryStorage(); ok {
			repo = st.ID
		}
		res["repository"] = repo
		res["repository_sync"] = s.app.RepositorySync()
		gateways := []map[string]string{}
		if list, err := s.app.Store.Gateways(); err == nil {
			for _, g := range list {
				gateways = append(gateways, map[string]string{"id": g.ID, "name": g.Name})
			}
		}
		res["gateways"] = gateways
	}
	return res, nil
}

func (s *Server) storageCreate(c *reqCtx) (any, error) {
	var in app.StorageInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if !s.mayManageStorage(c, in.GroupID) {
		return nil, forbidden()
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	st, err := s.app.CreateStorage(c.r.Context(), in, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"storage": s.app.ViewStorage(st)}, nil
}

// loadStorage loads the storage of the request when the account may change it.
func (s *Server) loadStorage(c *reqCtx) (store.Storage, error) {
	st, err := s.app.Store.Storage(c.r.PathValue("id"))
	if err != nil {
		return st, notFound()
	}
	if !s.mayManageStorage(c, st.GroupID) {
		if st.GroupID != 0 && !c.grants.Sysadmin && c.grants.Level(st.GroupID) < auth.LevelRead {
			return st, notFound()
		}
		return st, forbidden()
	}
	return st, nil
}

func (s *Server) storageUpdate(c *reqCtx) (any, error) {
	st, err := s.loadStorage(c)
	if err != nil {
		return nil, err
	}
	var in app.StorageInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	st, err = s.app.UpdateStorage(c.r.Context(), st.ID, in, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"storage": s.app.ViewStorage(st)}, nil
}

func (s *Server) storageDelete(c *reqCtx) (any, error) {
	st, err := s.loadStorage(c)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	return nil, s.app.DeleteStorage(st.ID, c.actor(), c.ip)
}

func (s *Server) storageCheck(c *reqCtx) (any, error) {
	st, err := s.loadStorage(c)
	if err != nil {
		return nil, err
	}
	st, err = s.app.CheckStorage(c.r.Context(), st.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"storage": s.app.ViewStorage(st)}, nil
}

// storageConnect begins the sign-in at the provider of a storage; the answer names the address to open.
func (s *Server) storageConnect(c *reqCtx) (any, error) {
	st, err := s.loadStorage(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		Back string `json:"back"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if !storagePages[in.Back] {
		in.Back = "settings/storages"
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	target, _, err := s.app.StartStorageAuth(st.ID, c.user.ID, in.Back)
	if err != nil {
		return nil, err
	}
	return map[string]any{"url": target}, nil
}

// storageCallback takes the browser back from the provider. The sign-in belongs to the account
// that started it; the answer of the provider in another session is refused.
func (s *Server) storageCallback(w http.ResponseWriter, r *http.Request) {
	c := &reqCtx{w: w, r: r, ip: s.clientIP(r)}
	if err := s.loadSession(c); err != nil || c.needsFactor {
		http.Redirect(w, r, "/#/", http.StatusFound)
		return
	}
	q := r.URL.Query()
	back := "settings/storages"
	page := ""
	if q.Get("code") != "" && q.Get("state") != "" {
		page, _ = s.app.FinishStorageAuth(r.Context(), q.Get("state"), q.Get("code"), c.user.ID, c.actor(), c.ip)
	} else if q.Get("state") != "" {
		page = s.app.CancelStorageAuth(q.Get("state"), c.user.ID)
	}
	if storagePages[page] {
		back = page
	}
	if !c.grants.Sysadmin {
		back = "backups/storages"
	}
	http.Redirect(w, r, "/#/"+back, http.StatusFound)
}

func (s *Server) storageRepository(c *reqCtx) (any, error) {
	var in struct {
		ID string `json:"id"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.SetRepositoryStorage(in.ID, c.actor(), c.ip); err != nil {
		return nil, err
	}
	return map[string]any{"repository_sync": s.app.RepositorySync()}, nil
}

func (s *Server) storageRepositorySync(c *reqCtx) (any, error) {
	if _, ok := s.app.Store.RepositoryStorage(); !ok {
		return nil, app.Invalid("errors.storage_not_found")
	}
	s.app.SyncRepositoryNow()
	return map[string]any{"repository_sync": s.app.RepositorySync()}, nil
}
