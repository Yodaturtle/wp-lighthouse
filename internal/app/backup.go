package app

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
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
	} `json:"part"`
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

// runBackup lets the site build its backup part by part and puts the parts together here:
// the SQL of the database into one file of one archive, the files into another. Every part is
// checked against the size and hash the site named; nothing of it is unpacked to disk.
func (a *App) runBackup(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	defer cancel()
	backup := store.Backup{SiteID: site.ID, SiteName: site.Name, SiteURL: site.URL, Folder: keys.RandomToken(16), CreatedBy: actor, CreatedAt: a.Clock().Unix()}
	dir := filepath.Join(a.backupDir(), backup.Folder)
	audit := func(status, message string) (string, string) {
		action := "job.item_ok"
		if status != "ok" {
			action = "job.item_failed"
		}
		a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
		return status, message
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return audit("failed", "@jobs.backup_not_stored")
	}
	id, err := a.Store.CreateBackup(backup)
	if err != nil {
		os.RemoveAll(dir)
		return audit("failed", "@jobs.backup_not_stored")
	}
	backup.ID = id

	// A step that got lost on the way is asked for again; the site answers with the state it is in.
	// A site that is busy or in maintenance mode (an update) is waited for a while, also at the
	// start: the connector did not take the command then.
	send := func(command string, cargs map[string]any, out any) error {
		var err error
		var waitedSince time.Time
		for attempt := 0; attempt < 5; attempt++ {
			var data json.RawMessage
			cctx, ccancel := context.WithTimeout(ctx, 4*time.Minute)
			data, err = a.SiteCodeCommand(cctx, site, command, cargs, actor)
			ccancel()
			if err == nil {
				if json.Unmarshal(data, out) != nil {
					return &CommandError{"BAD_ANSWER", "@command.unexpected"}
				}
				return nil
			}
			ce, ok := err.(*CommandError)
			if Unavailable(err) {
				if waitedSince.IsZero() {
					waitedSince = time.Now()
				}
				if time.Since(waitedSince) < backupUnavailableWait {
					attempt--
					a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_waiting", lang.Params{"reason": err.Error()})))
					select {
					case <-a.stop:
						return &CommandError{"STOPPED", "@command.restarted"}
					case <-ctx.Done():
						return err
					case <-time.After(backupUnavailablePause):
					}
					continue
				}
				return err
			}
			if !ok || (ce.Code != "TRANSPORT" && ce.Code != "TIMEOUT") || command == "backup.start" {
				// A confirmation that arrived although its answer got lost is refused the second time.
				if ok && command == "backup.done" && attempt > 0 && ce.Code == "ARGS" {
					return nil
				}
				return err
			}
			select {
			case <-a.stop:
				return &CommandError{"STOPPED", "@command.restarted"}
			case <-time.After(5 * time.Second):
			}
		}
		return err
	}

	var dbFile, filesFile *os.File
	var dbZip, filesZip *zip.Writer
	var dbEntry io.Writer
	notes := []string{}
	note := func(line string) {
		if len(notes) < backupNotesMax {
			notes = append(notes, reportText(line, 300))
		}
	}
	fail := func(message string) (string, string) {
		var gone map[string]any
		send("backup.cancel", map[string]any{}, &gone)
		for _, f := range []*os.File{dbFile, filesFile} {
			if f != nil {
				f.Close()
			}
		}
		os.RemoveAll(dir)
		backup.Status, backup.Notes, backup.FinishedAt = "failed", strings.Join(append(notes, lang.Render(message)), "\n"), a.Clock().Unix()
		a.Store.FinishBackup(backup)
		return audit("failed", message)
	}
	open := func(name string) (*os.File, *zip.Writer, error) {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
		if err != nil {
			return nil, nil, err
		}
		return f, zip.NewWriter(f), nil
	}

	var st backupStatus
	wantDB, wantFiles := args["database"] != false, args["files"] != false
	if err := send("backup.start", map[string]any{"database": wantDB, "files": wantFiles}, &st); err != nil {
		return fail(err.Error())
	}
	next, seen := 0, map[string]bool{}
	for st.Status != "done" {
		select {
		case <-a.stop:
			return fail("@command.restarted")
		case <-ctx.Done():
			return fail("@command.timeout")
		default:
		}
		if st.Status != "part" || st.Part == nil {
			if st.Status != "working" {
				return fail("@command.unexpected")
			}
			if err := send("backup.step", map[string]any{}, &st); err != nil {
				return fail(err.Error())
			}
			if st.Phase == "db" && st.Tables > 0 {
				a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_db", lang.Params{"done": st.Table, "all": st.Tables})))
			} else if st.Files > 0 {
				a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_files", lang.Params{"done": st.Taken, "all": st.Files})))
			}
			continue
		}
		part := *st.Part
		if part.N != next || part.Size <= 0 || part.Size > backupPartMax || !packHash.MatchString(part.SHA256) || (part.Kind != "db" && part.Kind != "files") {
			return fail("@command.unexpected")
		}
		// Room for the part and for what it adds to the archive, with a reserve.
		var disk SystemStatus
		readPlatform(&disk, a.Cfg.DataDir)
		if disk.DiskTotal > 0 && disk.DiskFree < uint64(2*part.Size+(256<<20)) {
			return fail("@jobs.backup_disk_full")
		}
		tmp := filepath.Join(dir, "part.tmp")
		out, err := os.Create(tmp)
		if err != nil {
			return fail("@jobs.backup_not_stored")
		}
		hash := sha256.New()
		var offset int64
		for offset < part.Size {
			var piece struct {
				Offset int64  `json:"offset"`
				Data   string `json:"data"`
			}
			if err := send("backup.read", map[string]any{"n": part.N, "offset": offset}, &piece); err != nil {
				out.Close()
				return fail(err.Error())
			}
			data, derr := base64.StdEncoding.DecodeString(piece.Data)
			if derr != nil || piece.Offset != offset || len(data) == 0 || len(data) > packMaxPiece || offset+int64(len(data)) > part.Size {
				out.Close()
				return fail("@command.unexpected")
			}
			if _, err := out.Write(data); err != nil {
				out.Close()
				return fail("@jobs.backup_not_stored")
			}
			hash.Write(data)
			offset += int64(len(data))
		}
		if err := out.Close(); err != nil || hex.EncodeToString(hash.Sum(nil)) != part.SHA256 {
			return fail("@jobs.pack_damaged")
		}
		zr, err := zip.OpenReader(tmp)
		if err != nil {
			return fail("@jobs.pack_damaged")
		}
		merged := func() string {
			defer zr.Close()
			if part.Kind == "db" {
				if len(zr.File) != 1 || zr.File[0].Name != "part.sql" || zr.File[0].UncompressedSize64 > backupSQLMax {
					return "@command.unexpected"
				}
				if dbZip == nil {
					if dbFile, dbZip, err = open(backupNames.Database); err != nil {
						return "@jobs.backup_not_stored"
					}
					if dbEntry, err = dbZip.Create(backupNames.Dump); err != nil {
						return "@jobs.backup_not_stored"
					}
				}
				rc, err := zr.File[0].Open()
				if err != nil {
					return "@jobs.pack_damaged"
				}
				n, err := io.Copy(dbEntry, io.LimitReader(rc, backupSQLMax+1))
				rc.Close()
				if err != nil || n > backupSQLMax {
					return "@jobs.pack_damaged"
				}
				return ""
			}
			if filesZip == nil {
				if filesFile, filesZip, err = open(backupNames.Files); err != nil {
					return "@jobs.backup_not_stored"
				}
			}
			for _, f := range zr.File {
				// Only plain paths below the folder of WordPress, each once.
				if !archivePath(f.Name) || seen[f.Name] {
					note(lang.Render(lang.Ref("jobs.backup_entry_dropped", lang.Params{"name": truncateText(f.Name, 120)})))
					continue
				}
				seen[f.Name] = true
				if err := filesZip.Copy(f); err != nil {
					return "@jobs.backup_not_stored"
				}
				backup.Files++
			}
			return ""
		}()
		os.Remove(tmp)
		if merged != "" {
			return fail(merged)
		}
		next++
		if err := send("backup.done", map[string]any{"n": part.N}, &st); err != nil {
			return fail(err.Error())
		}
		if st.Status == "part" && st.Part != nil && st.Part.N == part.N {
			return fail("@command.unexpected")
		}
		if st.Phase == "db" && st.Tables > 0 {
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_db", lang.Params{"done": st.Table, "all": st.Tables})))
		} else if st.Files > 0 {
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_files", lang.Params{"done": st.Taken, "all": st.Files})))
		}
	}
	var gone map[string]any
	send("backup.cancel", map[string]any{}, &gone)

	readme := a.backupReadme(site, backup, st)
	finish := func(f *os.File, zw *zip.Writer, name string) (int64, string, bool) {
		if zw == nil {
			return 0, "", true
		}
		// The instructions for restoring by hand travel with each archive, and so does what the
		// backup is of, for uploading it into another instance.
		if w, err := zw.Create(lang.T("backup.readme_name", nil)); err != nil {
			return 0, "", false
		} else if _, err := io.WriteString(w, readme); err != nil {
			return 0, "", false
		}
		if writeManifest(zw, site, backup, st) != nil {
			return 0, "", false
		}
		if zw.Close() != nil || f.Close() != nil {
			return 0, "", false
		}
		in, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return 0, "", false
		}
		defer in.Close()
		hash := sha256.New()
		n, err := io.Copy(hash, in)
		return n, hex.EncodeToString(hash.Sum(nil)), err == nil
	}
	var ok1, ok2 bool
	backup.DBSize, backup.DBSHA256, ok1 = finish(dbFile, dbZip, backupNames.Database)
	backup.FilesSize, backup.FilesSHA256, ok2 = finish(filesFile, filesZip, backupNames.Files)
	dbFile, filesFile = nil, nil
	if !ok1 || !ok2 || (wantDB && dbZip == nil) {
		return fail("@jobs.backup_not_stored")
	}
	// The folder of the backup is usable without Lighthouse: the instructions and the checksums lie next to the archives.
	sums := ""
	if dbZip != nil {
		sums += backup.DBSHA256 + "  " + backupNames.Database + "\n"
	}
	if filesZip != nil {
		sums += backup.FilesSHA256 + "  " + backupNames.Files + "\n"
	}
	if os.WriteFile(filepath.Join(dir, lang.T("backup.readme_name", nil)), []byte(readme), 0o640) != nil || os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o640) != nil {
		return fail("@jobs.backup_not_stored")
	}
	for _, line := range st.Log {
		note(line)
	}
	if st.Views > 0 && wantDB {
		note(lang.Render(lang.Ref("jobs.backup_note_views", lang.Params{"count": st.Views})))
	}
	backup.Status, backup.Tables, backup.Rows, backup.LeftOut = "ok", st.Tables, st.Rows, st.LeftOut
	backup.SitePrefix, backup.SiteHome, backup.SiteRoot, backup.SiteWP = st.Site.Prefix, st.Site.Home, st.Site.Root, st.Site.WP
	backup.Notes, backup.FinishedAt = strings.Join(notes, "\n"), a.Clock().Unix()
	if err := a.Store.FinishBackup(backup); err != nil {
		os.RemoveAll(dir)
		return audit("failed", "@jobs.backup_not_stored")
	}
	// A site with encrypted backups keeps them as one file under its password.
	if settings := a.Store.SiteBackupSettings(site.ID); settings.Encrypt {
		password, err := a.SiteBackupPassword(site.ID)
		if err == nil {
			_, err = a.sealBackup(backup, password)
		}
		if err != nil {
			a.Store.DeleteBackup(backup.ID)
			os.RemoveAll(dir)
			return audit("failed", "@jobs.backup_not_encrypted")
		}
	}
	a.trimBackups(site)
	return audit("ok", lang.Ref("jobs.backup_done", lang.Params{"tables": backup.Tables, "files": backup.Files, "size": formatBytes(backup.DBSize + backup.FilesSize)}))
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
	if b.Folder != "" {
		os.RemoveAll(filepath.Join(a.backupDir(), filepath.Base(b.Folder)))
	}
	if err := a.Store.DeleteBackup(b.ID); err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "backup.delete", b.SiteName, lang.DateTime(time.Unix(b.CreatedAt, 0)))
	return nil
}

// PruneBackups removes backups that are older than their period, backups that never ended, and
// folders nobody knows any more.
func (a *App) PruneBackups(days int) {
	backups, err := a.Store.Backups("")
	if err != nil {
		return
	}
	known := map[string]bool{}
	now := a.Clock()
	for _, b := range backups {
		stale := b.Status == "running" && now.Unix()-b.CreatedAt > 13*3600
		if stale || (days != KeepForever && b.Status != "running" && b.CreatedAt < now.AddDate(0, 0, -days).Unix()) {
			os.RemoveAll(filepath.Join(a.backupDir(), filepath.Base(b.Folder)))
			a.Store.DeleteBackup(b.ID)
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
	for _, b := range backups {
		if b.Status != "ok" {
			continue
		}
		if kept++; kept > keep {
			os.RemoveAll(filepath.Join(a.backupDir(), filepath.Base(b.Folder)))
			a.Store.DeleteBackup(b.ID)
		}
	}
}
