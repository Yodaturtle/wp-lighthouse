package app

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// BackupCreate is the job that fetches the database and the files of a site as a backup.
const BackupCreate = "backup.create"

// A site that answers as busy or in maintenance mode is asked again after the pause, for at most
// the wait; WordPress leaves its maintenance mode after ten minutes at the latest.
var (
	backupUnavailablePause = 20 * time.Second
	backupUnavailableWait  = 11 * time.Minute
)

// SetBackupPatienceForTest shortens the waiting for a busy site (tests only).
func SetBackupPatienceForTest(pause, wait time.Duration) {
	backupUnavailablePause, backupUnavailableWait = pause, wait
}

// BackupMinConnector is the first connector that hands over backups.
const BackupMinConnector = "0.45.0"

// The bounds of one part a site hands over: its size as an archive, and the SQL text in a part
// of the database.
const (
	backupPartMax  = 768 << 20
	backupSQLMax   = 256 << 20
	backupNotesMax = 60
)

// backupAllowed tells why a site cannot be backed up from here; empty when it can.
func backupAllowed(site store.Site) string {
	switch {
	case site.RemoteID != 0 && site.RemoteLevel < auth.LevelManage:
		return "@jobs.reason_access"
	case !SiteHasCap(site, protocol.CapBackup):
		return "@jobs.reason_backup_off"
	case repo.CompareVersions(site.ConnectorVersion, BackupMinConnector) < 0:
		return lang.Ref("jobs.reason_connector_min", lang.Params{"version": BackupMinConnector})
	case site.Mode == "pull":
		return "@jobs.reason_not_in_pull"
	}
	return ""
}

func (a *App) backupDir() string { return filepath.Join(a.Cfg.DataDir, "backups") }

// BackupNames are the names of the files of a backup: its two archives, the one file that holds
// both, and the dump inside the database archive.
type BackupNames struct{ Database, Files, Bundle, Dump string }

var (
	// backupNames are the names of a new backup.
	backupNames = BackupNames{Database: "database.zip", Files: "files.zip", Bundle: "backup.zip", Dump: "database.sql"}
	// earlierBackupNames are the names backups had before; a backup stored under them keeps them.
	earlierBackupNames = BackupNames{Database: "datenbank.zip", Files: "dateien.zip", Bundle: "sicherung.zip", Dump: "datenbank.sql"}
)

// BackupNames tells how the files of a backup are named, by what lies in its folder.
func (a *App) BackupNames(b store.Backup) BackupNames {
	dir := filepath.Join(a.backupDir(), filepath.Base(b.Folder))
	for _, name := range []string{earlierBackupNames.Bundle, earlierBackupNames.Database, earlierBackupNames.Files} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return earlierBackupNames
		}
	}
	return backupNames
}

// readmeNames are the names the instructions of a backup have in the languages of the pack.
func readmeNames() []string {
	var names []string
	for _, code := range lang.Codes() {
		name := lang.In(code).T("backup.readme_name", nil)
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// BackupPath is where an archive of a backup lies; the names come from the own store.
func (a *App) BackupPath(b store.Backup, archive string) string {
	return filepath.Join(a.backupDir(), filepath.Base(b.Folder), archive)
}

// backupStatus is what the site answers to the commands of a backup.
type backupStatus struct {
	Status string `json:"status"` // working, part, done
	Phase  string `json:"phase"`
	Part   *struct {
		N      int    `json:"n"`
		Kind   string `json:"kind"` // db, files
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
		// A part of the database of an incremental backup: the table it belongs to, whether it is
		// the last part of that table, and what the site found out about the table.
		Table string `json:"table"`
		End   bool   `json:"end"`
		Check string `json:"check"`
	} `json:"part"`
	// Count: files listed by an incremental backup; DBOrder: the pieces of its dump in their
	// order, each either sent or the same as in the backup before.
	Count   int `json:"count"`
	DBOrder []struct {
		N     string `json:"n"`
		Check string `json:"c"`
		Same  bool   `json:"same"`
	} `json:"db_order"`
	Tables  int      `json:"tables"`
	Table   int      `json:"table"`
	Rows    int64    `json:"rows"`
	Views   int      `json:"views"`
	Files   int      `json:"files"`
	Taken   int      `json:"taken"`
	LeftOut int      `json:"left_out"`
	Log     []string `json:"log"`
	// Site: facts of the site that restoring by hand needs; written into the archives.
	Site backupSiteFacts `json:"site"`
}

// backupSiteFacts is what the connector reports about the site at the time of the backup.
type backupSiteFacts struct {
	Home    string   `json:"home"`
	SiteURL string   `json:"siteurl"`
	Prefix  string   `json:"prefix"`
	WP      string   `json:"wp"`
	PHP     string   `json:"php"`
	DB      string   `json:"db"`
	Charset string   `json:"charset"`
	Collate string   `json:"collate"`
	Root    string   `json:"root"`
	Tech    []string `json:"tech"`
}

// backupReadme is the text that tells how to restore the archives without Lighthouse.
func (a *App) backupReadme(site store.Site, b store.Backup, st backupStatus) string {
	clean := func(v string, max int) string {
		return truncateText(strings.Map(func(r rune) rune {
			if r < ' ' {
				return -1
			}
			return r
		}, v), max)
	}
	f := st.Site
	// The logins of the technical users; a login that is unknown keeps the placeholder readable.
	var logins []string
	for _, t := range f.Tech {
		if t = clean(t, 60); t != "" {
			logins = append(logins, t)
		}
	}
	tech, techFirst := strings.Join(logins, ", "), "NAME"
	if tech == "" {
		tech = "NAME"
	} else {
		techFirst = logins[0]
	}
	return lang.Render(lang.Ref("backup.readme", lang.Params{
		"site": clean(site.Name, 120), "url": clean(site.URL, 300), "date": lang.DateTime(time.Unix(b.CreatedAt, 0)), "version": a.Version,
		"prefix": clean(f.Prefix, 64), "wp": clean(f.WP, 40), "php": clean(f.PHP, 40), "db": clean(f.DB, 120), "charset": clean(f.Charset, 40), "collate": clean(f.Collate, 60),
		"home": clean(f.Home, 300), "siteurl": clean(f.SiteURL, 300), "root": clean(f.Root, 300), "tech": tech, "tech_first": techFirst,
		"tables": st.Tables, "rows": st.Rows, "files": b.Files,
	}))
}

// archivePath tells whether a name inside an archive is a plain path below its root: nothing
// that would land somewhere else when the archive is unpacked.
func archivePath(name string) bool {
	if name == "" || len(name) > 1000 || !utf8.ValidString(name) || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") || (len(name) > 1 && name[1] == ':') {
		return false
	}
	for _, part := range strings.Split(strings.TrimSuffix(name, "/"), "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// planBackup plans the backup of a site; the parts arrive here also for a site of a coupled instance.
func (a *App) planBackup(req JobRequest, site store.Site, actor string) ([]plannedItem, string) {
	if reason := backupAllowed(site); reason != "" {
		return nil, reason
	}
	return []plannedItem{{site: site, level: auth.LevelManage, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: BackupCreate,
		Label: lang.Ref("jobs.label_backup", nil), Args: itemArgs(actor, map[string]any{"database": true, "files": true})}}}, ""
}

// RemoveBackup deletes a backup with its archives.
func (a *App) RemoveBackup(b store.Backup, actor, ip string) error {
	if b.Status == "running" && b.Origin != "upload" && a.Clock().Unix()-b.CreatedAt < 12*3600 {
		return Fail(http.StatusConflict, "STATE", "errors.backup_running")
	}
	a.dropBackup(b)
	if b.Format == 2 {
		a.collectPool(b.Pool)
	}
	a.Store.Audit(actor, ip, "backup.delete", b.SiteName, lang.DateTime(time.Unix(b.CreatedAt, 0)))
	return nil
}

// PruneBackups removes backups that are older than their period, backups that never ended, and
// folders and pools nobody knows any more.
func (a *App) PruneBackups(days int) {
	backups, err := a.Store.Backups("")
	if err != nil {
		return
	}
	known := map[string]bool{}
	pools := map[string]bool{}
	now := a.Clock()
	for _, b := range backups {
		stale := b.Status == "running" && now.Unix()-b.CreatedAt > 13*3600
		if stale || (days != KeepForever && b.Status != "running" && b.CreatedAt < now.AddDate(0, 0, -days).Unix()) {
			a.dropBackup(b)
			if b.Pool != "" {
				pools[b.Pool] = true
			}
			continue
		}
		known[filepath.Base(b.Folder)] = true
	}
	entries, _ := os.ReadDir(a.backupDir())
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !known[e.Name()] && time.Since(info.ModTime()) > 13*time.Hour {
			os.RemoveAll(filepath.Join(a.backupDir(), e.Name()))
		}
	}
	// Pools that lost a backup, and pools without any backup: known ones and folders nobody knows.
	used := map[string]bool{}
	for _, b := range backups {
		if b.Pool != "" && !pools[b.Pool] {
			used[b.Pool] = true
		}
	}
	for _, pool := range a.Store.Pools() {
		if !used[pool] {
			pools[pool] = true
		}
	}
	dirs, _ := os.ReadDir(a.poolsDir())
	for _, d := range dirs {
		if d.IsDir() && !used[d.Name()] {
			if info, err := d.Info(); err == nil && time.Since(info.ModTime()) > 13*time.Hour {
				pools[d.Name()] = true
			}
		}
	}
	for pool := range pools {
		a.collectPool(pool)
	}
	a.pruneBuilt(false)
}

// SetGroupBackup validates and stores the backup schedule of a site group.
func (a *App) SetGroupBackup(group store.SiteGroup, on bool, weekday, hour, keep int, actor, ip string) error {
	if weekday < -1 || weekday > 6 || hour < 0 || hour > 23 || keep < 0 || keep > 365 {
		return Invalid("errors.backup_schedule_invalid")
	}
	if on == group.BackupOn && weekday == group.BackupWeekday && hour == group.BackupHour && keep == group.BackupKeep {
		return nil
	}
	if err := a.Store.SetGroupBackup(group.ID, on, weekday, hour, keep); err != nil {
		return err
	}
	detail := "@auditlog.backup_schedule_off"
	if on {
		day := "@auditlog.daily"
		if weekday >= 0 {
			day = "@" + []string{"auditlog.weekday_0", "auditlog.weekday_1", "auditlog.weekday_2", "auditlog.weekday_3", "auditlog.weekday_4", "auditlog.weekday_5", "auditlog.weekday_6"}[weekday]
		}
		detail = lang.Ref("auditlog.backup_schedule_on", lang.Params{"day": day, "hour": fmt.Sprintf("%02d", hour), "keep": keep})
	}
	a.Store.Audit(actor, ip, "group.backup", group.Name, detail)
	return nil
}

// RunDueBackups starts the backups of every group whose slot has come. A slot that was
// missed by more than three hours waits for the next one.
func (a *App) RunDueBackups(now time.Time) {
	groups, err := a.Store.Groups()
	if err != nil {
		return
	}
	for _, g := range groups {
		if !g.BackupOn {
			continue
		}
		slot := LastSlot(now, g.BackupWeekday, g.BackupHour)
		if now.Sub(slot) > 3*time.Hour || !a.Store.ClaimGroupBackup(g.ID, slot.Unix()) {
			continue
		}
		if _, err := a.RunGroupBackup(g, systemActor); err != nil {
			a.Store.Audit(systemActor, "", "backup.skipped", g.Name, err.Error())
		}
	}
	a.runSiteSchedules(now)
}

// RunGroupBackup creates one job that backs up every site of a group that can be backed up
// from here: own sites and sites of coupled instances alike. It returns 0 when there is none.
func (a *App) RunGroupBackup(group store.SiteGroup, actor string) (int64, error) {
	if a.Paused() {
		return 0, Fail(http.StatusConflict, "PAUSED", "errors.paused")
	}
	all, err := a.Store.Sites()
	if err != nil {
		return 0, err
	}
	var ids []string
	for _, site := range all {
		if site.GroupID == group.ID && site.Status == "paired" && backupAllowed(site) == "" && a.followsGroup(site.ID) {
			ids = append(ids, site.ID)
		}
	}
	if len(ids) == 0 {
		a.Store.Audit(actor, "", "backup.schedule", group.Name, "@auditlog.backup_no_sites")
		return 0, nil
	}
	plan, err := a.PlanJob(JobRequest{Action: BackupCreate, SiteIDs: ids}, actor, auth.AdminGrants())
	if err != nil {
		return 0, err
	}
	plan.Kind, plan.Title = "auto.backup", lang.Ref("jobs.title_group_backup", lang.Params{"group": group.Name})
	return a.CreateJob(plan, actor, "")
}

// trimBackups keeps the newest complete backups of a site as far as its group asks for a number.
// Damaged backups do not count, so older intact ones stay.
func (a *App) trimBackups(site store.Site) {
	keep := a.Store.SiteBackupSettings(site.ID).Keep
	if keep <= 0 {
		if group, err := a.Store.Group(site.GroupID); err == nil {
			keep = group.BackupKeep
		}
	}
	if keep <= 0 {
		return
	}
	backups, err := a.Store.Backups(site.ID)
	if err != nil {
		return
	}
	kept := 0
	pools := map[string]bool{}
	for _, b := range backups {
		if b.Status != "ok" || b.Damaged {
			continue
		}
		if kept++; kept > keep {
			a.dropBackup(b)
			if b.Format == 2 {
				pools[b.Pool] = true
			}
		}
	}
	for pool := range pools {
		a.collectPool(pool)
	}
}
