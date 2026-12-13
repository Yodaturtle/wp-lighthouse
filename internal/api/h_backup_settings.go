package api

import (
	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/bundle"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
	"mime"
)

// backupSettingsView is a site with its backup settings and what its group would do.
type backupSettingsView struct {
	store.BackupSettings
	Name        string `json:"name"`
	URL         string `json:"url"`
	GroupName   string `json:"group_name"`
	GroupOn     bool   `json:"group_on"`
	GroupDay    int    `json:"group_weekday"`
	GroupHour   int    `json:"group_hour"`
	GroupKeep   int    `json:"group_keep"`
	GroupID     int64  `json:"group_id"`
	GroupStore  string `json:"group_storage"`
	Allowed     bool   `json:"allowed"`
	HasPassword bool   `json:"has_password"`
}

// managedSites are the sites whose backups the account manages.
func (s *Server) managedSites(c *reqCtx) ([]store.Site, error) {
	if c.remote {
		return nil, forbidden()
	}
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	var out []store.Site
	for _, site := range sites {
		if site.RemoteID == 0 && s.visible(c, site) && s.viewSite(c, site).Level >= auth.LevelManage {
			out = append(out, site)
		}
	}
	return out, nil
}

// backupSettingsList lists the backup settings of every site the account manages.
func (s *Server) backupSettingsList(c *reqCtx) (any, error) {
	sites, err := s.managedSites(c)
	if err != nil {
		return nil, err
	}
	groups, _ := s.app.Store.Groups()
	byGroup := map[int64]store.SiteGroup{}
	for _, g := range groups {
		byGroup[g.ID] = g
	}
	stored := s.app.Store.AllBackupSettings()
	out := []backupSettingsView{}
	for _, site := range sites {
		b, ok := stored[site.ID]
		if !ok {
			b = s.app.Store.SiteBackupSettings(site.ID)
		}
		g := byGroup[site.GroupID]
		out = append(out, backupSettingsView{BackupSettings: b, Name: site.Name, URL: site.URL, GroupName: site.GroupName,
			GroupOn: g.BackupOn, GroupDay: g.BackupWeekday, GroupHour: g.BackupHour, GroupKeep: g.BackupKeep,
			GroupID: site.GroupID, GroupStore: g.BackupStorage, Allowed: backupCapable(site), HasPassword: b.Secret != ""})
	}
	return map[string]any{"sites": out, "encrypt_new": s.app.BackupEncryptNew(), "storages": s.usableStorages(c, sites)}, nil
}

// usableStorages are the storages the backups of the sites may go to: the central ones and the
// ones of their groups.
func (s *Server) usableStorages(c *reqCtx, sites []store.Site) []storageListItem {
	groups := map[int64]bool{}
	for _, site := range sites {
		groups[site.GroupID] = true
	}
	all, _ := s.app.Store.Storages()
	out := []storageListItem{}
	for _, st := range all {
		if st.GroupID == 0 || groups[st.GroupID] {
			out = append(out, storageListItem{ID: st.ID, Name: st.Name, Kind: st.Kind, GroupID: st.GroupID, ReadOnly: !s.mayManageStorage(c, st.GroupID)})
		}
	}
	return out
}

func backupCapable(site store.Site) bool {
	return site.Status == "paired" && app.SiteHasCap(site, protocol.CapBackup)
}

// backupSettingsChange changes the backup settings of the sites given; what is not given stays.
func (s *Server) backupSettingsChange(c *reqCtx) (any, error) {
	var in struct {
		SiteIDs []string `json:"site_ids"`
		app.BackupSettingsChange
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	sites, err := s.managedSites(c)
	if err != nil {
		return nil, err
	}
	byID := map[string]store.Site{}
	for _, site := range sites {
		byID[site.ID] = site
	}
	var chosen []store.Site
	for _, id := range in.SiteIDs {
		site, ok := byID[id]
		if !ok {
			return nil, notFound()
		}
		chosen = append(chosen, site)
	}
	if len(chosen) == 0 {
		return nil, app.Invalid("errors.no_sites_chosen")
	}
	return nil, s.app.ChangeBackupSettings(chosen, in.BackupSettingsChange, c.actor(), c.ip)
}

// backupPasswordGet shows the backup password of a site.
func (s *Server) backupPasswordGet(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if c.remote || site.RemoteID != 0 || s.viewSite(c, site).Level < auth.LevelManage {
		return nil, forbidden()
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	password, err := s.app.SiteBackupPassword(site.ID)
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "backup.password_shown", site.Name, "")
	return map[string]string{"password": password}, nil
}

// backupPasswordSet gives a site a new backup password, its own or a new one.
func (s *Server) backupPasswordSet(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if c.remote || site.RemoteID != 0 || s.viewSite(c, site).Level < auth.LevelManage {
		return nil, forbidden()
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	password, err := s.app.SetSiteBackupPassword(site, in.Password, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]string{"password": password}, nil
}

// restorePlugin hands out the plugin that restores a backup on a site without Lighthouse.
func (s *Server) restorePlugin(c *reqCtx) (any, error) {
	if c.remote {
		return nil, forbidden()
	}
	data, version, ok := bundle.Restore()
	if !ok {
		return nil, notFound()
	}
	c.w.Header().Set("Content-Type", "application/zip")
	c.w.Header().Set("X-Content-Type-Options", "nosniff")
	c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": bundle.RestoreSlug + "-" + version + ".zip"}))
	c.w.Write(data)
	return nil, errHandled
}
