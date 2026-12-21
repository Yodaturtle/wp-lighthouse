package api

import (
	"net/http"
	"strings"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/mail"
	"lighthouse/internal/store"
)

func (s *Server) groups(c *reqCtx) (any, error) {
	all, err := s.app.Store.Groups()
	if err != nil {
		return nil, err
	}
	hiddenIn := map[int64]int{}
	if len(c.grants.Hidden.Sites) > 0 {
		sites, _ := s.app.Store.Sites()
		for _, site := range sites {
			if c.grants.Hidden.Sites[site.ID] {
				hiddenIn[site.GroupID]++
			}
		}
	}
	out := []store.SiteGroup{}
	for _, g := range all {
		if c.grants.Level(g.ID) >= auth.LevelRead {
			g.SiteCount -= hiddenIn[g.ID]
			if !c.grants.Sysadmin {
				g.NotifyTo = ""
			}
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *Server) groupCreate(c *reqCtx) (any, error) {
	var in struct {
		Name string `json:"name"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, app.Invalid("errors.name_missing")
	}
	id, err := s.app.Store.CreateGroup(in.Name)
	if err != nil {
		return nil, app.Invalid("errors.group_name_taken")
	}
	s.app.Store.Audit(c.actor(), c.ip, "group.create", in.Name, "")
	return map[string]any{"id": id}, nil
}

func (s *Server) groupRename(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	group, err := s.app.Store.Group(id)
	if err != nil {
		return nil, notFound()
	}
	in := struct {
		Name          string `json:"name"`
		AutoScope     string `json:"auto_scope"`
		AutoWeekday   int    `json:"auto_weekday"`
		AutoHour      int    `json:"auto_hour"`
		BackupOn      bool   `json:"backup_on"`
		BackupWeekday int    `json:"backup_weekday"`
		BackupHour    int    `json:"backup_hour"`
		BackupKeep    int    `json:"backup_keep"`
		BackupStorage string `json:"backup_storage"`
		NotifyTo      string `json:"notify_to"`
		SecurityOn    bool   `json:"security_on"`
		VulnsOn       bool   `json:"vulns_on"`
	}{group.Name, group.AutoScope, group.AutoWeekday, group.AutoHour, group.BackupOn, group.BackupWeekday, group.BackupHour, group.BackupKeep, group.BackupStorage, group.NotifyTo, group.SecurityOn, group.VulnsOn}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, app.Invalid("errors.name_missing")
	}
	recipients, err := mail.ParseRecipients(in.NotifyTo)
	if err != nil || len(recipients) > 20 {
		return nil, app.Invalid("mail_settings.invalid_recipients")
	}
	if to := strings.Join(recipients, ", "); to != group.NotifyTo {
		if err := s.app.Store.SetGroupNotify(id, to); err != nil {
			return nil, err
		}
		s.app.Store.Audit(c.actor(), c.ip, "group.notify", group.Name, to)
	}
	if in.Name != group.Name {
		if err := s.app.Store.RenameGroup(id, in.Name); err != nil {
			return nil, app.Invalid("errors.group_name_taken")
		}
		s.app.Store.Audit(c.actor(), c.ip, "group.rename", in.Name, "")
		group.Name = in.Name
	}
	if err := s.app.SetGroupPolicy(group, in.AutoScope, in.AutoWeekday, in.AutoHour, c.actor(), c.ip); err != nil {
		return nil, err
	}
	if err := s.app.SetGroupBackup(group, in.BackupOn, in.BackupWeekday, in.BackupHour, in.BackupKeep, c.actor(), c.ip); err != nil {
		return nil, err
	}
	if err := s.app.SetGroupBackupStorage(group, in.BackupStorage, c.actor(), c.ip); err != nil {
		return nil, err
	}
	if in.SecurityOn != group.SecurityOn || in.VulnsOn != group.VulnsOn {
		switches := app.SecuritySwitches{Security: in.SecurityOn, Vulns: in.VulnsOn}
		if err := s.app.SetGroupSecurity(id, switches); err != nil {
			return nil, err
		}
		s.app.Store.Audit(c.actor(), c.ip, "group.security", group.Name, securitySwitchesNote(switches))
	}
	return nil, nil
}

func (s *Server) groupDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	if s.app.Store.GroupStorages(id) > 0 {
		return nil, app.Fail(http.StatusConflict, "IN_USE", "errors.group_has_storages")
	}
	if err := s.app.Store.DeleteGroup(id); err != nil {
		return nil, app.Fail(http.StatusConflict, "IN_USE", "errors.group_not_empty")
	}
	s.app.Store.Audit(c.actor(), c.ip, "group.delete", "", "")
	return nil, nil
}
