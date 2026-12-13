package app

import (
	"strconv"

	"lighthouse/internal/lang"
)

// Retention is how long the action log, finished jobs, the plugin history and the mail log
// are kept, in days; 0 keeps them for good.
type Retention struct {
	AuditDays int `json:"audit_days"`
	JobDays   int `json:"job_days"`
	// HistoryDays is how long closed periods of the plugin history are kept.
	HistoryDays int `json:"history_days"`
	// MailLogDays is how long sent and failed mails stay in the mail log.
	MailLogDays int `json:"mail_log_days"`
	// NotificationDays is how long the notifications under the bell are kept.
	NotificationDays int `json:"notification_days"`
	// FetchedDays is how long archives fetched from sites are kept for download.
	FetchedDays int `json:"fetched_days"`
	// BackupDays is how long backups of sites are kept.
	BackupDays int `json:"backup_days"`
	// ActivityDays is how long the activity log of the sites is kept.
	ActivityDays int `json:"activity_days"`
}

// Periods of a new installation, and the range that may be set.
const (
	DefaultAuditDays   = 365
	DefaultJobDays     = 180
	DefaultHistoryDays = 730
	// DefaultNotificationDays is the period of a log without particular weight.
	DefaultNotificationDays = 90
	// DefaultFetchedDays: an archive is fetched to be downloaded soon after.
	DefaultFetchedDays = 7
	// DefaultBackupDays: a month of backups unless set otherwise.
	DefaultBackupDays = 30
	// DefaultActivityDays: a year of activity, for tracing changes.
	DefaultActivityDays = 365
	MinRetentionDays    = 1
	MaxRetentionDays    = 3650
	// KeepForever as a period: nothing is deleted on its own.
	KeepForever = 0
)

// validRetention tells whether a period may be set: a number of days in the range, or for good.
func validRetention(days int) bool {
	return days == KeepForever || (days >= MinRetentionDays && days <= MaxRetentionDays)
}

// Retention loads the retention periods.
func (a *App) Retention() Retention {
	days := func(key string, def int) int {
		n, err := strconv.Atoi(a.Store.Setting(key, ""))
		if err != nil || !validRetention(n) {
			return def
		}
		return n
	}
	return Retention{AuditDays: days("retention_audit_days", DefaultAuditDays), JobDays: days("retention_job_days", DefaultJobDays),
		HistoryDays: days("retention_history_days", DefaultHistoryDays), MailLogDays: a.MailConfig().LogDays,
		NotificationDays: days("retention_notification_days", DefaultNotificationDays), FetchedDays: days("retention_fetched_days", DefaultFetchedDays),
		BackupDays: days("retention_backup_days", DefaultBackupDays), ActivityDays: days("retention_activity_days", DefaultActivityDays)}
}

// SaveRetention stores the retention periods; they take effect with the next clean-up.
func (a *App) SaveRetention(in Retention) error {
	for _, n := range []int{in.AuditDays, in.JobDays, in.HistoryDays, in.MailLogDays, in.NotificationDays, in.FetchedDays, in.BackupDays, in.ActivityDays} {
		if !validRetention(n) {
			return InvalidP("errors.retention_range", lang.Params{"min": MinRetentionDays, "max": MaxRetentionDays})
		}
	}
	if err := a.Store.SetSetting("mail_log_days", strconv.Itoa(in.MailLogDays)); err != nil {
		return err
	}
	if err := a.Store.SetSetting("retention_notification_days", strconv.Itoa(in.NotificationDays)); err != nil {
		return err
	}
	if err := a.Store.SetSetting("retention_fetched_days", strconv.Itoa(in.FetchedDays)); err != nil {
		return err
	}
	if err := a.Store.SetSetting("retention_backup_days", strconv.Itoa(in.BackupDays)); err != nil {
		return err
	}
	if err := a.Store.SetSetting("retention_activity_days", strconv.Itoa(in.ActivityDays)); err != nil {
		return err
	}
	if err := a.Store.SetSetting("retention_audit_days", strconv.Itoa(in.AuditDays)); err != nil {
		return err
	}
	if err := a.Store.SetSetting("retention_history_days", strconv.Itoa(in.HistoryDays)); err != nil {
		return err
	}
	return a.Store.SetSetting("retention_job_days", strconv.Itoa(in.JobDays))
}

// EnforceRetention deletes what is older than the retention periods and notes in the log how
// much went. It runs with the housekeeping.
func (a *App) EnforceRetention() {
	r := a.Retention()
	now := a.Clock()
	// A period of 0 keeps for good: that part is not cleaned at all.
	var audit, jobs int64
	var err error
	if r.AuditDays != KeepForever {
		if audit, err = a.Store.PruneAudit(now.AddDate(0, 0, -r.AuditDays).Unix()); err != nil {
			a.Log.Error("retention: action log not cleaned", "error", err.Error())
		}
	}
	if r.JobDays != KeepForever {
		if jobs, err = a.Store.PruneJobs(now.AddDate(0, 0, -r.JobDays).Unix()); err != nil {
			a.Log.Error("retention: jobs not cleaned", "error", err.Error())
		}
	}
	if r.HistoryDays != KeepForever {
		if _, err := a.Store.PruneHistory(now.AddDate(0, 0, -r.HistoryDays).Unix()); err != nil {
			a.Log.Error("retention: plugin history not cleaned", "error", err.Error())
		}
	}
	if r.NotificationDays != KeepForever {
		if _, err := a.Store.PruneNotifications(now.AddDate(0, 0, -r.NotificationDays).Unix()); err != nil {
			a.Log.Error("retention: notifications not cleaned", "error", err.Error())
		}
	}
	if r.ActivityDays != KeepForever {
		if _, err := a.Store.PruneActivity(now.AddDate(0, 0, -r.ActivityDays).Unix()); err != nil {
			a.Log.Error("retention: activity not cleaned", "error", err.Error())
		}
	}
	a.PruneFetched(r.FetchedDays)
	a.PruneBackups(r.BackupDays)
	if audit > 0 || jobs > 0 {
		a.Store.Audit(systemActor, "", "retention.cleaned", "", lang.Ref("auditlog.retention_cleaned", lang.Params{"entries": audit, "jobs": jobs}))
	}
}
