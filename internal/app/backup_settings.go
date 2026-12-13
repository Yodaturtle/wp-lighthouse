package app

import (
	"fmt"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// SettingBackupEncrypt says whether new sites get encrypted backups; on unless set otherwise.
const SettingBackupEncrypt = "backup_encrypt_new"

// BackupEncryptNew tells whether new sites get encrypted backups.
func (a *App) BackupEncryptNew() bool {
	return a.Store.Setting(SettingBackupEncrypt, "1") == "1"
}

// SetBackupEncryptNew sets whether new sites get encrypted backups.
func (a *App) SetBackupEncryptNew(on bool, actor, ip string) error {
	if on == a.BackupEncryptNew() {
		return nil
	}
	value, detail := "0", "@auditlog.off"
	if on {
		value, detail = "1", "@auditlog.on"
	}
	if err := a.Store.SetSetting(SettingBackupEncrypt, value); err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "settings.backup_encrypt", "", detail)
	return nil
}

// initSiteBackup gives a new site its backup settings: it follows its group, and its backups
// are encrypted with a password of its own when new sites get that.
func (a *App) initSiteBackup(siteID string) {
	b := a.Store.SiteBackupSettings(siteID)
	b.Encrypt = a.BackupEncryptNew()
	if secret, err := a.Keys.Encrypt(NewBackupPassword()); err == nil {
		b.Secret = secret
	} else {
		b.Encrypt = false
	}
	a.Store.SetSiteBackupSettings(b)
}

// SiteBackupPassword gives the backup password of a site; a site that has none gets one.
func (a *App) SiteBackupPassword(siteID string) (string, error) {
	b := a.Store.SiteBackupSettings(siteID)
	if b.Secret != "" {
		return a.Keys.Decrypt(b.Secret)
	}
	password := NewBackupPassword()
	secret, err := a.Keys.Encrypt(password)
	if err != nil {
		return "", err
	}
	b.Secret = secret
	return password, a.Store.SetSiteBackupSettings(b)
}

// SetSiteBackupPassword gives a site a new backup password: the one given, or a new one when
// none is given. Backups made before keep their files; downloading one encrypted gives it
// under the password the site has then.
func (a *App) SetSiteBackupPassword(site store.Site, password, actor, ip string) (string, error) {
	if password == "" {
		password = NewBackupPassword()
	} else if len([]rune(password)) < MinBackupPassword || len(password) > 200 {
		return "", Invalid("errors.backup_password_short")
	}
	secret, err := a.Keys.Encrypt(password)
	if err != nil {
		return "", err
	}
	b := a.Store.SiteBackupSettings(site.ID)
	b.Secret = secret
	if err := a.Store.SetSiteBackupSettings(b); err != nil {
		return "", err
	}
	a.Store.Audit(actor, ip, "backup.password_changed", site.Name, "")
	return password, nil
}

// BackupSettingsChange changes the backup settings of sites; what is nil stays as each site has it.
type BackupSettingsChange struct {
	Schedule *string `json:"schedule"`
	Weekday  *int    `json:"weekday"`
	Hour     *int    `json:"hour"`
	Keep     *int    `json:"keep"`
	Encrypt  *bool   `json:"encrypt"`
	Storage  *string `json:"storage"`
}

// ChangeBackupSettings applies a change to the backup settings of sites.
func (a *App) ChangeBackupSettings(sites []store.Site, ch BackupSettingsChange, actor, ip string) error {
	if ch.Schedule != nil && *ch.Schedule != "group" && *ch.Schedule != "off" && *ch.Schedule != "own" {
		return Invalid("errors.backup_schedule_invalid")
	}
	if (ch.Weekday != nil && (*ch.Weekday < -1 || *ch.Weekday > 6)) || (ch.Hour != nil && (*ch.Hour < 0 || *ch.Hour > 23)) || (ch.Keep != nil && (*ch.Keep < 0 || *ch.Keep > 365)) {
		return Invalid("errors.backup_schedule_invalid")
	}
	if ch.Storage != nil && *ch.Storage != "group" && *ch.Storage != "local" {
		for _, site := range sites {
			if _, ok := a.storageFor(*ch.Storage, site.GroupID); !ok {
				return Invalid("errors.storage_not_for_site")
			}
		}
	}
	for _, site := range sites {
		b := a.Store.SiteBackupSettings(site.ID)
		before := b
		if ch.Schedule != nil {
			b.Schedule = *ch.Schedule
		}
		if ch.Weekday != nil {
			b.Weekday = *ch.Weekday
		}
		if ch.Hour != nil {
			b.Hour = *ch.Hour
		}
		if ch.Keep != nil {
			b.Keep = *ch.Keep
		}
		if ch.Encrypt != nil {
			b.Encrypt = *ch.Encrypt
		}
		if ch.Storage != nil {
			b.Storage = *ch.Storage
		}
		if b.Encrypt && b.Secret == "" {
			secret, err := a.Keys.Encrypt(NewBackupPassword())
			if err != nil {
				return err
			}
			b.Secret = secret
		}
		if b.Stored && b.Schedule == before.Schedule && b.Weekday == before.Weekday && b.Hour == before.Hour && b.Keep == before.Keep && b.Encrypt == before.Encrypt && b.Storage == before.Storage {
			continue
		}
		if err := a.Store.SetSiteBackupSettings(b); err != nil {
			return err
		}
		a.Store.Audit(actor, ip, "backup.settings", site.Name, a.backupSettingsDetail(b))
	}
	return nil
}

func (a *App) backupSettingsDetail(b store.BackupSettings) string {
	plan := "@auditlog.backup_follow_group"
	switch b.Schedule {
	case "off":
		plan = "@auditlog.backup_schedule_off"
	case "own":
		day := "@auditlog.daily"
		if b.Weekday >= 0 {
			day = "@auditlog.weekday_" + fmt.Sprint(b.Weekday)
		}
		plan = lang.Ref("auditlog.backup_schedule_on", lang.Params{"day": day, "hour": fmt.Sprintf("%02d", b.Hour), "keep": b.Keep})
	}
	crypt := "@auditlog.backup_plain"
	if b.Encrypt {
		crypt = "@auditlog.backup_encrypted"
	}
	return lang.Ref("auditlog.backup_settings_detail", lang.Params{"plan": plan, "crypt": crypt, "storage": a.backupStorageDetail(b.Storage)})
}

// backupStorageDetail names where the backups of a site go, for the audit log.
func (a *App) backupStorageDetail(storage string) string {
	switch storage {
	case "group", "":
		return "@auditlog.backup_storage_group"
	case "local":
		return "@storages.local"
	}
	if st, err := a.Store.Storage(storage); err == nil {
		return lang.Ref("auditlog.backup_storage", lang.Params{"name": st.Name})
	}
	return ""
}

// backupPasswordOf is the password that opens a backup for the user: the one its site has now,
// or for a backup without a site the one it was stored under.
func (a *App) backupPasswordOf(b store.Backup) (string, error) {
	if _, err := a.Store.Site(b.SiteID); err == nil {
		if s := a.Store.SiteBackupSettings(b.SiteID); s.Secret != "" {
			return a.Keys.Decrypt(s.Secret)
		}
	}
	return a.BackupSecret(b)
}

// runSiteSchedules starts the backups of sites with a schedule of their own whose slot has come.
func (a *App) runSiteSchedules(now time.Time) {
	for siteID, s := range a.Store.AllBackupSettings() {
		if s.Schedule != "own" {
			continue
		}
		slot := LastSlot(now, s.Weekday, s.Hour)
		if now.Sub(slot) > 3*time.Hour || !a.Store.ClaimSiteBackup(siteID, slot.Unix()) {
			continue
		}
		site, err := a.Store.Site(siteID)
		if err != nil || site.Status != "paired" || backupAllowed(site) != "" {
			continue
		}
		if a.Paused() {
			a.Store.Audit(systemActor, "", "backup.skipped", site.Name, "@errors.paused")
			continue
		}
		plan, err := a.PlanJob(JobRequest{Action: BackupCreate, SiteIDs: []string{siteID}}, systemActor, auth.AdminGrants())
		if err != nil {
			a.Store.Audit(systemActor, "", "backup.skipped", site.Name, err.Error())
			continue
		}
		plan.Kind, plan.Title = "auto.backup", lang.Ref("jobs.title_site_backup", lang.Params{"site": site.Name})
		if _, err := a.CreateJob(plan, systemActor, ""); err != nil {
			a.Store.Audit(systemActor, "", "backup.skipped", site.Name, err.Error())
		}
	}
}

// followsGroup tells whether a site is backed up on the schedule of its group.
func (a *App) followsGroup(siteID string) bool {
	return a.Store.SiteBackupSettings(siteID).Schedule == "group"
}

// BackupScheduled tells whether a site is backed up on a schedule.
func (a *App) BackupScheduled(site store.Site, groupOn bool) bool {
	switch a.Store.SiteBackupSettings(site.ID).Schedule {
	case "own":
		return true
	case "off":
		return false
	}
	return groupOn
}
