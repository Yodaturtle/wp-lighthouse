package api

import (
	"lighthouse/internal/lang"
	"strconv"

	"lighthouse/internal/app"
)

func (s *Server) settingsMonitor(c *reqCtx) (any, error) {
	in := struct {
		Enabled  bool   `json:"enabled"`
		Interval int    `json:"interval"`
		Probe    string `json:"probe"`
		// InventoryHours: age after which inventories are read again; 0 switches that off.
		InventoryHours int `json:"inventory_hours"`
		// SecurityHour: hour of the day (time of the server) from which the daily security check runs.
		SecurityHour int `json:"security_hour"`
		// BackupDays: age in days the newest backup of a site may have.
		BackupDays int `json:"backup_days"`
		// InventoryScope: whether the inventory period also applies to sites of coupled instances.
		InventoryScope string `json:"inventory_scope"`
		// Workers: parts of jobs (inventories, updates, checks) worked on at the same time.
		Workers int `json:"workers"`
		// BackupEncrypt: new sites get encrypted backups.
		BackupEncrypt bool `json:"backup_encrypt"`
	}{s.app.MonitorEnabled(), int(s.app.MonitorInterval().Minutes()), s.app.SecurityProbeMode(), s.app.InventoryHours(), s.app.SecurityHour(), s.app.BackupMaxAge(), s.app.InventoryScope(), s.app.JobWorkers(), s.app.BackupEncryptNew()}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if in.Interval < 1 || in.Interval > 60 {
		return nil, app.Invalid("errors.interval_range")
	}
	if in.InventoryHours < 0 || in.InventoryHours > 168 {
		return nil, app.Invalid("errors.inventory_hours_range")
	}
	if in.Workers < 1 || in.Workers > app.MaxJobWorkers {
		return nil, app.InvalidP("errors.job_workers_range", lang.Params{"max": app.MaxJobWorkers})
	}
	if err := s.app.SetJobWorkers(in.Workers); err != nil {
		return nil, err
	}
	s.app.Store.SetSetting("inventory_hours", strconv.Itoa(in.InventoryHours))
	if in.InventoryScope != app.InventoryAll && in.InventoryScope != app.InventoryOwn {
		return nil, app.Invalid("errors.inventory_scope_unknown")
	}
	s.app.Store.SetSetting("inventory_scope", in.InventoryScope)
	if in.SecurityHour < 0 || in.SecurityHour > 23 {
		return nil, app.Invalid("errors.security_hour_range")
	}
	s.app.Store.SetSetting("security_hour", strconv.Itoa(in.SecurityHour))
	if in.BackupDays < 1 || in.BackupDays > 365 {
		return nil, app.Invalid("errors.backup_days_range")
	}
	if in.BackupDays != s.app.BackupMaxAge() {
		s.app.Store.SetSetting("backup_max_age", strconv.Itoa(in.BackupDays))
		s.app.RecomputeOwnSites()
	}
	if err := s.app.SetBackupEncryptNew(in.BackupEncrypt, c.actor(), c.ip); err != nil {
		return nil, err
	}
	if !in.Enabled {
		// Without checks the last results would only grow stale.
		s.app.Store.ClearReachability()
	}
	s.app.Store.SetSetting("monitor_enabled", boolSetting(in.Enabled))
	s.app.Store.SetSetting("monitor_interval", strconv.Itoa(in.Interval))
	if err := s.app.SetSecurityProbeMode(in.Probe); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.monitor", "", lang.Ref("auditlog.probe_mode", lang.Params{"mode": map[string]string{app.ProbeOff: "@auditlog.probe_off", app.ProbeGentle: "@auditlog.probe_gentle", app.ProbeStandard: "@auditlog.probe_standard"}[app.NormalizeProbeMode(in.Probe)]}))
	return nil, nil
}

func (s *Server) groupAutoRun(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	group, err := s.app.Store.Group(id)
	if err != nil {
		return nil, notFound()
	}
	jobID, err := s.app.RunAutoUpdate(c.r.Context(), group, c.actor())
	if err != nil {
		return nil, err
	}
	return map[string]any{"job_id": jobID}, nil
}
