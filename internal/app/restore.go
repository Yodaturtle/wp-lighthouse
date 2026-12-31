package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// BackupRestore is the job that plays a backup kept here onto a site.
const BackupRestore = "backup.restore"

// RestoreMinConnector is the first connector that takes a backup in.
const RestoreMinConnector = "0.47.0"

// RestoreNamesMinConnector is the first connector that reads a backup stored under the names
// of a new backup.
const RestoreNamesMinConnector = "0.52.0"

// RestoreOptionsMinConnector is the first connector that restores exactly or as a test copy.
const RestoreOptionsMinConnector = "0.48.0"

const (
	// restorePiece is how much of an archive travels in one command.
	restorePiece = 512 << 10
	// restorePoll is the pause between two steps of the site.
	restorePoll = 2 * time.Second
	// restoreTimeout is the longest a restore may take.
	restoreTimeout = 12 * time.Hour
)

// restoreStatus is what the connector reports about a restore under way.
type restoreStatus struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Phase      string `json:"phase"`
	Text       string `json:"text"`
	Files      int    `json:"files"`
	Skipped    int    `json:"skipped"`
	Tables     int    `json:"tables"`
	Statements int    `json:"statements"`
	Rewritten  int    `json:"rewritten"`
	Removed    int    `json:"removed"`
	Dropped    int    `json:"dropped"`
	// Extra: files of the site that the backup does not hold and that stayed (connector 1.8.1); -1 or 0: none known.
	Extra    int      `json:"extra"`
	Log      []string `json:"log"`
	Error    string   `json:"error"`
	Received int64    `json:"received"`
	Complete bool     `json:"complete"`
}

// restoreAllowed tells why a site cannot take a backup from here; empty when it can.
func restoreAllowed(site store.Site) string {
	switch {
	case site.RemoteID != 0:
		return "@jobs.reason_restore_remote"
	case !SiteHasCap(site, protocol.CapRestore):
		return "@jobs.reason_restore_off"
	case repo.CompareVersions(site.ConnectorVersion, RestoreMinConnector) < 0:
		return lang.Ref("jobs.reason_connector_min", lang.Params{"version": RestoreMinConnector})
	case site.Mode == "pull":
		return "@jobs.reason_not_in_pull"
	}
	return ""
}

// RestoreCheck tells whether a backup can be played onto a site at all: the backup is complete and
// its archives are here. The site may be the backed-up one itself or another one.
func (a *App) RestoreCheck(b store.Backup, site store.Site) error {
	if b.Status != "ok" {
		return Fail(http.StatusConflict, "STATE", "errors.restore_backup_incomplete")
	}
	if b.SitePrefix == "" {
		return Fail(http.StatusConflict, "STATE", "errors.restore_backup_old")
	}
	names := a.BackupNames(b)
	for _, name := range []string{names.Database, names.Files} {
		if !a.archivePresent(b, name) {
			return Fail(http.StatusConflict, "STATE", "errors.restore_archive_missing")
		}
	}
	return nil
}

// planRestore plans playing a backup onto a site.
func (a *App) planRestore(req JobRequest, site store.Site, actor string) ([]plannedItem, string) {
	if reason := restoreAllowed(site); reason != "" {
		return nil, reason
	}
	b, err := a.Store.Backup(req.BackupID)
	if err != nil {
		return nil, "@errors.backup_missing"
	}
	if err := a.RestoreCheck(b, site); err != nil {
		var ae *Error
		if errors.As(err, &ae) {
			return nil, "@" + ae.Key
		}
		return nil, "@errors.restore_backup_incomplete"
	}
	if req.Safety {
		if reason := backupAllowed(site); reason != "" {
			return nil, "@jobs.reason_restore_safety"
		}
	}
	// Removing what the backup does not hold is done only with the present state kept first.
	if req.Exact && !req.Safety {
		return nil, "@jobs.reason_restore_exact_safety"
	}
	if (req.Exact || req.TestCopy) && repo.CompareVersions(site.ConnectorVersion, RestoreOptionsMinConnector) < 0 {
		return nil, lang.Ref("jobs.reason_connector_min", lang.Params{"version": RestoreOptionsMinConnector})
	}
	if a.BackupNames(b) == backupNames && repo.CompareVersions(site.ConnectorVersion, RestoreNamesMinConnector) < 0 {
		return nil, lang.Ref("jobs.reason_connector_min", lang.Params{"version": RestoreNamesMinConnector})
	}
	items := []plannedItem{{site: site, level: auth.LevelManage, item: store.JobItem{SiteID: site.ID, SiteName: site.Name, Command: BackupRestore,
		Label: lang.Ref("jobs.label_restore", lang.Params{"site": b.SiteName, "date": lang.DateTime(time.Unix(b.CreatedAt, 0))}), Args: itemArgs(actor, map[string]any{"backup_id": b.ID, "safety": req.Safety, "exact": req.Exact, "testcopy": req.TestCopy})}}}
	// Afterwards to a new address: the move runs only when the restore before it succeeded.
	if req.NewURL != "" {
		move, reason := a.planMove(req, site, actor)
		if reason != "" {
			return nil, reason
		}
		move[0].item.Args = itemArgs(actor, map[string]any{"home": itemHome(move[0].item), "after_restore": true})
		items = append(items, move...)
	}
	return items, ""
}

// runRestore hands the archives of a backup to the site piece by piece and then lets the site
// unpack them step by step until it reports the restore complete.
func (a *App) runRestore(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	ctx, cancel := context.WithTimeout(a.itemContext(item.ID), restoreTimeout)
	defer cancel()
	audit := func(status, message string) (string, string) { return a.itemDone(item, site, actor, status, message) }
	id, _ := args["backup_id"].(float64)
	b, err := a.Store.Backup(int64(id))
	if err != nil {
		return audit("failed", "@errors.backup_missing")
	}
	if err := a.RestoreCheck(b, site); err != nil {
		var ae *Error
		if errors.As(err, &ae) {
			return audit("failed", "@"+ae.Key)
		}
		return audit("failed", "@errors.restore_backup_incomplete")
	}

	// A step that got lost on the way is asked for again: the site answers with where it stands.
	send := func(command string, cargs map[string]any, out any) error {
		var err error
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
			// While the site unpacks, a request may hit a half-written WordPress; the next one
			// finds it whole again. Pieces, however, must arrive in order: a lost answer is retried
			// only for a step.
			transient := ok && (ce.Code == "TRANSPORT" || ce.Code == "TIMEOUT" || ce.Code == "UNREACHABLE" || ce.Code == "UNAVAILABLE" || (command == "restore.apply" && ce.Code == "NO_SIGNATURE"))
			if !transient || command == "restore.start" || command == "restore.put" {
				return err
			}
			select {
			case <-a.stop:
				return &CommandError{"STOPPED", "@command.restarted"}
			case <-ctx.Done():
				return err
			case <-time.After(10 * time.Second):
			}
		}
		return err
	}
	var st restoreStatus
	applying := false // from here on the site is being changed
	fail := func(message string) (string, string) {
		a.tidySite(site, "restore.cancel", actor)
		if applying && a.active.cancelled(item.ID) {
			message = "@jobs.cancelled_restore"
		}
		return audit("failed", message)
	}

	// The present state of the site is kept first, as a backup of its own; without it nothing is touched.
	if safety, _ := args["safety"].(bool); safety {
		if reason := backupAllowed(site); reason != "" {
			return audit("failed", "@jobs.reason_restore_safety")
		}
		first := item
		first.Label = lang.Ref("jobs.label_backup_before_restore", nil)
		if status, message := a.runBackup(first, site, map[string]any{"database": true, "files": true}, actor); status != "ok" {
			return audit("failed", lang.Ref("jobs.restore_safety_failed", lang.Params{"error": lang.Render(message)}))
		}
	}

	start := map[string]any{"prefix": b.SitePrefix, "home": b.SiteHome, "root": b.SiteRoot}
	if exact, _ := args["exact"].(bool); exact {
		start["exact"] = true
	}
	if testCopy, _ := args["testcopy"].(bool); testCopy {
		start["testcopy"] = true
	}
	names := a.BackupNames(b)
	for name, archive := range map[string]string{"database": names.Database, "files": names.Files} {
		size, hash, ok := a.archiveFacts(b, archive)
		if !ok {
			// Contents that cannot be read are found out before the site is touched.
			if b.Format == 2 {
				if damaged, _ := a.CheckBackup(ctx, b, true); damaged {
					return audit("failed", "@errors.backup_damaged")
				}
			}
			return audit("failed", "@errors.restore_archive_missing")
		}
		start[name] = map[string]any{"size": size, "sha256": hash}
	}
	if err := send("restore.start", start, &st); err != nil {
		return audit("failed", err.Error())
	}
	restoreID := st.ID
	for _, name := range []string{"database", "files"} {
		archive := map[string]string{"database": names.Database, "files": names.Files}[name]
		f, size, err := a.OpenArchive(b, archive)
		if err != nil {
			return fail("@errors.restore_archive_missing")
		}
		var offset int64
		buf := make([]byte, restorePiece)
		for offset < size {
			select {
			case <-a.stop:
				f.Close()
				return fail("@command.restarted")
			case <-ctx.Done():
				f.Close()
				return fail("@command.timeout")
			default:
			}
			n, rerr := io.ReadFull(f, buf)
			if rerr != nil && rerr != io.ErrUnexpectedEOF {
				f.Close()
				return fail("@errors.restore_archive_missing")
			}
			last := offset+int64(n) >= size
			var piece restoreStatus
			cargs := map[string]any{"id": restoreID, "archive": name, "offset": offset, "data": base64.StdEncoding.EncodeToString(buf[:n]), "last": last}
			if err := send("restore.put", cargs, &piece); err != nil {
				f.Close()
				return fail(err.Error())
			}
			offset += int64(n)
			label := lang.Ref("jobs.restore_archive_files", nil)
			if name == "database" {
				label = lang.Ref("jobs.restore_archive_database", nil)
			}
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.restore_progress_send", lang.Params{"name": label, "done": formatBytes(offset), "all": formatBytes(size)})))
		}
		f.Close()
	}
	applying = true
	for {
		select {
		case <-a.stop:
			return fail("@command.restarted")
		case <-ctx.Done():
			return fail("@command.timeout")
		default:
		}
		if err := send("restore.apply", map[string]any{"id": restoreID}, &st); err != nil {
			return fail(err.Error())
		}
		switch st.Status {
		case "done":
			notes := append([]string{}, st.Log...)
			a.Store.Audit(actor, "", "backup.restored", site.Name, lang.Pair(item.Label, strings.Join(notes, " ")))
			if source, err := a.Store.Site(b.SiteID); err == nil {
				a.Store.Audit(actor, "", "backup.restored_from", source.Name, lang.Pair(item.Label, lang.Ref("jobs.restore_target", lang.Params{"site": site.Name})))
			}
			message := lang.Ref("jobs.restore_done", lang.Params{"files": st.Files, "tables": st.Tables, "rows": st.Rewritten})
			if exact, _ := args["exact"].(bool); exact {
				message = lang.Ref("jobs.restore_done_exact", lang.Params{"files": st.Files, "tables": st.Tables, "rows": st.Rewritten, "removed": st.Removed, "dropped": st.Dropped})
			}
			if exact, _ := args["exact"].(bool); !exact && st.Extra > 0 {
				message = lang.Ref("jobs.restore_done_extra", lang.Params{"result": lang.Render(message), "count": st.Extra})
			}
			if testCopy, _ := args["testcopy"].(bool); testCopy {
				message = lang.Ref("jobs.restore_done_testcopy", lang.Params{"result": lang.Render(message)})
			}
			return audit("ok", message)
		case "failed":
			// The site keeps the maintenance page up when it is half restored; what it reports is passed on.
			return audit("failed", lang.Ref("jobs.restore_failed", lang.Params{"error": reportText(st.Error, 300)}))
		case "applying":
			if st.Text != "" {
				a.Store.SetItemProgress(item.ID, reportText(st.Text, 200))
			}
		default:
			return fail("@command.unexpected")
		}
		select {
		case <-a.stop:
			return fail("@command.restarted")
		case <-ctx.Done():
			return fail("@command.timeout")
		case <-time.After(restorePoll):
		}
	}
}

// archiveFacts gives the size and the checksum of one archive of a backup as stored here.
func (a *App) archiveFacts(b store.Backup, archive string) (int64, string, bool) {
	if !a.archivePresent(b, archive) {
		return 0, "", false
	}
	if b.Format == 2 {
		built, err := a.builtArchives(b, archive)
		if err != nil {
			return 0, "", false
		}
		defer a.releaseBuilt(b.ID)
		if archive == backupNames.Files {
			return built.filesSize, built.filesSum, true
		}
		return built.dbSize, built.dbSum, true
	}
	size, hash := b.DBSize, b.DBSHA256
	if archive == a.BackupNames(b).Files {
		size, hash = b.FilesSize, b.FilesSHA256
	}
	if !b.Encrypted {
		info, err := os.Stat(a.BackupPath(b, archive))
		if err != nil {
			return 0, "", false
		}
		size = info.Size()
	}
	if hash == "" {
		return 0, "", false
	}
	return size, hash, true
}
