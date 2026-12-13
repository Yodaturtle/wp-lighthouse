package app

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/objstore"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// IncrementalMinConnector is the first connector that lists its files for an incremental backup
// and leaves out the tables that did not change.
const IncrementalMinConnector = "1.2.0"

// listPageMax bounds the entries of one page of the file list.
const listPageMax = 5000

// listedFile is a file the site listed for an incremental backup.
type listedFile struct {
	path  string
	size  int64
	mtime int64
	mode  uint32
}

// runBackup lets the site build its backup part by part and takes what arrives into the pool of
// the site: the dump of the database in pieces, the files one by one, each content once. A site
// with a connector that supports it first lists its files; only what changed since the backup
// before is sent, and so are only the tables that changed. Every part is checked against the size
// and hash the site named; nothing of it is unpacked to disk.
func (a *App) runBackup(item store.JobItem, site store.Site, args map[string]any, actor string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Hour)
	defer cancel()
	settings := a.Store.SiteBackupSettings(site.ID)
	sealed := settings.Encrypt
	backup := store.Backup{SiteID: site.ID, SiteName: site.Name, SiteURL: site.URL, Folder: keys.RandomToken(16), CreatedBy: actor, CreatedAt: a.Clock().Unix()}
	pool := poolOf(site.ID, backup.Folder)
	storageID, targetOK := a.backupTarget(site)
	if storageID != "" {
		var remote string
		pool, remote = a.remotePoolOf(site.ID, storageID)
		if _, err := a.Store.SetPoolPlace(store.PoolPlace{Pool: pool, StorageID: storageID, Remote: remote}); err != nil {
			pool, storageID = poolOf(site.ID, backup.Folder), ""
		}
	}
	backup.Pool = pool
	audit := func(status, message string) (string, string) {
		action := "job.item_ok"
		if status != "ok" {
			action = "job.item_failed"
		}
		a.Store.Audit(actor, "", action, site.Name, lang.Pair(item.Label, message))
		return status, message
	}
	lock := a.poolLock(pool)
	lock.Lock()
	locked := true
	unlock := func() {
		if locked {
			lock.Unlock()
			locked = false
		}
	}
	defer unlock()
	id, err := a.Store.CreateBackup(backup)
	if err != nil {
		return audit("failed", "@jobs.backup_not_stored")
	}
	backup.ID = id
	secret := ""
	if sealed {
		password, err := a.SiteBackupPassword(site.ID)
		if err == nil {
			secret, err = a.sealedPassword(password)
		}
		if err != nil {
			backup.Status, backup.FinishedAt = "failed", a.Clock().Unix()
			a.Store.FinishBackup(backup)
			return audit("failed", "@jobs.backup_not_encrypted")
		}
	}
	in, err := a.newIngest(ctx, pool, sealed)
	if err != nil {
		backup.Status, backup.FinishedAt = "failed", a.Clock().Unix()
		a.Store.FinishBackup(backup)
		return audit("failed", "@jobs.backup_not_stored")
	}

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
			if !ok || (ce.Code != "TRANSPORT" && ce.Code != "TIMEOUT") || command == "backup.start" || command == "backup.want" {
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

	notes := []string{}
	note := func(line string) {
		if len(notes) < backupNotesMax {
			notes = append(notes, reportText(line, 300))
		}
	}
	if !targetOK {
		note(lang.Render("@jobs.backup_storage_unusable"))
	}
	// The dump of a table arrives in parts; they are put together in a file of the work folder.
	var seg *os.File
	segName := ""
	dropSeg := func() {
		if seg != nil {
			seg.Close()
			os.Remove(seg.Name())
			seg = nil
		}
		segName = ""
	}
	defer dropSeg()
	fail := func(message string) (string, string) {
		var gone map[string]any
		send("backup.cancel", map[string]any{}, &gone)
		dropSeg()
		backup.Status, backup.Notes, backup.FinishedAt = "failed", strings.Join(append(notes, lang.Render(message)), "\n"), a.Clock().Unix()
		a.Store.FinishBackup(backup)
		unlock()
		a.collectPool(pool)
		return audit("failed", message)
	}

	incremental := repo.CompareVersions(site.ConnectorVersion, IncrementalMinConnector) >= 0
	var ref *reference
	if incremental {
		ref = a.referenceOf(ctx, pool, sealed)
	}
	wantDB, wantFiles := args["database"] != false, args["files"] != false
	startArgs := map[string]any{"database": wantDB, "files": wantFiles}
	if incremental {
		known := map[string]string{}
		if ref != nil {
			for name, e := range ref.tables {
				known[name] = e.Check
			}
		}
		startArgs["incremental"] = true
		startArgs["known"] = known
	}
	var st backupStatus
	if err := send("backup.start", startArgs, &st); err != nil {
		return fail(err.Error())
	}

	segments := map[string]objstore.Entry{}
	files := map[string]objstore.Entry{}
	var arrived []string
	var listing []listedFile
	listed := map[string]int{}
	wanted := map[int]bool{}
	var sent int64
	closeSeg := func(check string) string {
		if seg == nil {
			return ""
		}
		if err := seg.Close(); err != nil {
			return "@jobs.backup_not_stored"
		}
		hash, size, err := in.putFile(seg.Name())
		os.Remove(seg.Name())
		seg = nil
		if err != nil {
			return "@jobs.backup_not_stored"
		}
		segments[segName] = objstore.Entry{Kind: "s", Name: segName, Hash: hash, Size: size, Check: check}
		segName = ""
		return ""
	}
	progress := func() {
		if st.Phase == "db" && st.Tables > 0 {
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_db", lang.Params{"done": st.Table, "all": st.Tables})))
		} else if st.Files > 0 {
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_files", lang.Params{"done": st.Taken, "all": st.Files})))
		}
	}

	next := 0
	for st.Status != "done" {
		select {
		case <-a.stop:
			return fail("@command.restarted")
		case <-ctx.Done():
			return fail("@command.timeout")
		default:
		}
		if st.Status == "list" && incremental && listing == nil {
			// The site has listed its files: the list is read page by page, what did not change
			// since the backup before is taken over, and the rest is asked for.
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_list", lang.Params{"count": st.Count})))
			listing = []listedFile{}
			for from := 0; from >= 0; {
				var page struct {
					Entries [][]any `json:"entries"`
					Next    int     `json:"next"`
				}
				if err := send("backup.list", map[string]any{"from": from}, &page); err != nil {
					return fail(err.Error())
				}
				if len(page.Entries) > listPageMax || (page.Next >= 0 && page.Next != from+len(page.Entries)) || (page.Next >= 0 && len(page.Entries) == 0) {
					return fail("@command.unexpected")
				}
				for _, raw := range page.Entries {
					f, ok := listEntry(raw)
					if !ok {
						return fail("@command.unexpected")
					}
					listing = append(listing, f)
				}
				from = page.Next
				if len(listing) > 2_000_000 {
					return fail("@command.unexpected")
				}
			}
			var ranges [][2]int
			for i, f := range listing {
				if !archivePath(f.path) {
					continue
				}
				if _, dup := listed[f.path]; dup {
					continue
				}
				listed[f.path] = i
				if ref != nil {
					if e, ok := ref.files[f.path]; ok && e.Size == f.size && e.Time == f.mtime {
						e.Mode = f.mode
						files[f.path] = e
						continue
					}
				}
				wanted[i] = true
				if n := len(ranges); n > 0 && ranges[n-1][1] == i {
					ranges[n-1][1] = i + 1
				} else {
					ranges = append(ranges, [2]int{i, i + 1})
				}
			}
			if ranges == nil {
				ranges = [][2]int{}
			}
			if err := send("backup.want", map[string]any{"ranges": ranges}, &st); err != nil {
				return fail(err.Error())
			}
			continue
		}
		if st.Status != "part" || st.Part == nil {
			if st.Status != "working" {
				return fail("@command.unexpected")
			}
			if err := send("backup.step", map[string]any{}, &st); err != nil {
				return fail(err.Error())
			}
			progress()
			continue
		}
		part := *st.Part
		if part.N != next || part.Size <= 0 || part.Size > backupPartMax || !packHash.MatchString(part.SHA256) || (part.Kind != "db" && part.Kind != "files") {
			return fail("@command.unexpected")
		}
		// Room for the part and for what it adds to the pool, with a reserve.
		var disk SystemStatus
		readPlatform(&disk, a.Cfg.DataDir)
		if disk.DiskTotal > 0 && disk.DiskFree < uint64(2*part.Size+(256<<20)) {
			return fail("@jobs.backup_disk_full")
		}
		tmp, err := os.CreateTemp(a.backupWorkDir(), "part-")
		if err != nil {
			return fail("@jobs.backup_not_stored")
		}
		tmpName := tmp.Name()
		hash := sha256.New()
		var offset int64
		for offset < part.Size {
			var piece struct {
				Offset int64  `json:"offset"`
				Data   string `json:"data"`
			}
			if err := send("backup.read", map[string]any{"n": part.N, "offset": offset}, &piece); err != nil {
				tmp.Close()
				os.Remove(tmpName)
				return fail(err.Error())
			}
			data, derr := base64.StdEncoding.DecodeString(piece.Data)
			if derr != nil || piece.Offset != offset || len(data) == 0 || len(data) > packMaxPiece || offset+int64(len(data)) > part.Size {
				tmp.Close()
				os.Remove(tmpName)
				return fail("@command.unexpected")
			}
			if _, err := tmp.Write(data); err != nil {
				tmp.Close()
				os.Remove(tmpName)
				return fail("@jobs.backup_not_stored")
			}
			hash.Write(data)
			offset += int64(len(data))
		}
		sent += part.Size
		if err := tmp.Close(); err != nil || hex.EncodeToString(hash.Sum(nil)) != part.SHA256 {
			os.Remove(tmpName)
			return fail("@jobs.pack_damaged")
		}
		zr, err := zip.OpenReader(tmpName)
		if err != nil {
			os.Remove(tmpName)
			return fail("@jobs.pack_damaged")
		}
		merged := func() string {
			defer zr.Close()
			if part.Kind == "db" {
				if len(zr.File) != 1 || zr.File[0].Name != "part.sql" || zr.File[0].UncompressedSize64 > backupSQLMax {
					return "@command.unexpected"
				}
				name := "#all"
				if incremental {
					if part.Table == "" || len(part.Table) > 200 || strings.ContainsAny(part.Table, "\x00\n") {
						return "@command.unexpected"
					}
					name = part.Table
					if _, done := segments[name]; done {
						return "@command.unexpected"
					}
				}
				if seg != nil && segName != name {
					if incremental {
						return "@command.unexpected"
					}
				}
				if seg == nil {
					f, err := os.CreateTemp(a.backupWorkDir(), "sql-")
					if err != nil {
						return "@jobs.backup_not_stored"
					}
					seg, segName = f, name
				}
				rc, err := zr.File[0].Open()
				if err != nil {
					return "@jobs.pack_damaged"
				}
				n, err := io.Copy(seg, io.LimitReader(rc, backupSQLMax+1))
				rc.Close()
				if err != nil || n > backupSQLMax {
					return "@jobs.pack_damaged"
				}
				if incremental && part.End {
					return closeSeg(reportText(part.Check, 200))
				}
				return ""
			}
			for _, f := range zr.File {
				// Only plain paths below the folder of WordPress, each once.
				if _, have := files[f.Name]; !archivePath(f.Name) || have {
					note(lang.Render(lang.Ref("jobs.backup_entry_dropped", lang.Params{"name": truncateText(f.Name, 120)})))
					continue
				}
				if incremental {
					if i, ok := listed[f.Name]; !ok || !wanted[i] {
						note(lang.Render(lang.Ref("jobs.backup_entry_dropped", lang.Params{"name": truncateText(f.Name, 120)})))
						continue
					}
				}
				rc, err := f.Open()
				if err != nil {
					return "@jobs.pack_damaged"
				}
				hash, size, err := in.put(rc, 0)
				rc.Close()
				if err != nil {
					return "@jobs.backup_not_stored"
				}
				e := objstore.Entry{Kind: "f", Name: f.Name, Hash: hash, Size: size, Time: f.Modified.Unix(), Mode: uint32(f.Mode().Perm())}
				if i, ok := listed[f.Name]; ok {
					e.Time, e.Mode = listing[i].mtime, listing[i].mode
				}
				files[f.Name] = e
				arrived = append(arrived, f.Name)
			}
			return ""
		}()
		os.Remove(tmpName)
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
		progress()
	}
	var gone map[string]any
	send("backup.cancel", map[string]any{}, &gone)

	// The pieces of the dump in their order: sent ones as they arrived, the others as before.
	var db []objstore.Entry
	if incremental && wantDB {
		if seg != nil {
			return fail("@command.unexpected")
		}
		for _, o := range st.DBOrder {
			if o.Same {
				e, ok := ref.tableEntry(o.N, o.Check)
				if !ok {
					return fail("@command.unexpected")
				}
				db = append(db, e)
				continue
			}
			e, ok := segments[o.N]
			if !ok {
				return fail("@command.unexpected")
			}
			db = append(db, e)
		}
		if len(db) != len(segments)+countSame(st) {
			return fail("@command.unexpected")
		}
	} else if wantDB && seg != nil {
		// A whole dump is cut into its tables like the one of an incremental backup.
		path := seg.Name()
		if err := seg.Close(); err != nil {
			return fail("@jobs.backup_not_stored")
		}
		seg = nil
		f, err := os.Open(path)
		if err != nil {
			os.Remove(path)
			return fail("@jobs.backup_not_stored")
		}
		pieces, err := in.putDump(f)
		f.Close()
		os.Remove(path)
		if err != nil {
			return fail("@jobs.backup_not_stored")
		}
		db = pieces
	}
	if wantDB && len(db) == 0 {
		return fail("@jobs.backup_not_stored")
	}
	// The files in the order the site listed them; without a list in the order they arrived.
	var fileList []objstore.Entry
	if listing != nil {
		for i, f := range listing {
			if listed[f.path] != i {
				continue
			}
			if e, ok := files[f.path]; ok {
				fileList = append(fileList, e)
			}
		}
	} else {
		for _, name := range arrived {
			fileList = append(fileList, files[name])
		}
	}
	if missing := in.confirm(append(slices.Clone(db), fileList...)); len(missing) > 0 {
		return fail("@jobs.backup_objects_missing")
	}
	header := objstore.Header{Name: site.Name, URL: site.URL, Created: backup.CreatedAt, DB: len(db) > 0, Files: len(fileList) > 0,
		Tables: st.Tables, Rows: st.Rows, Views: st.Views, LeftOut: st.LeftOut,
		Home: st.Site.Home, SiteURL: st.Site.SiteURL, Prefix: st.Site.Prefix, WP: st.Site.WP, PHP: st.Site.PHP, DBInfo: st.Site.DB,
		Charset: st.Site.Charset, Collate: st.Site.Collate, Root: st.Site.Root, Tech: st.Site.Tech}
	if err := in.writePoint(backup.Folder, header, db, fileList); err != nil {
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
	backup.Format, backup.Pool, backup.Encrypted, backup.Secret = 2, pool, sealed, secret
	backup.DBSize, backup.DBSHA256 = sumSizes(db), contentDigest(db, false)
	backup.FilesSize, backup.FilesSHA256, backup.Files = sumSizes(fileList), contentDigest(fileList, true), len(fileList)
	backup.NewBytes, backup.SentBytes, backup.CheckedAt = in.added, sent, a.Clock().Unix()
	if err := a.Store.FinishBackup(backup); err != nil {
		in.st.RemoveManifest(ctx, backup.Folder)
		return fail("@jobs.backup_not_stored")
	}
	if err := a.Store.StoreBackupObjects(backup); err != nil {
		in.st.RemoveManifest(ctx, backup.Folder)
		return fail("@jobs.backup_not_stored")
	}
	done := lang.Ref("jobs.backup_done_incremental", lang.Params{"tables": backup.Tables, "files": backup.Files,
		"size": formatBytes(backup.DBSize + backup.FilesSize), "sent": formatBytes(sent), "new": formatBytes(in.added)})
	if storageID != "" {
		// The backup is complete here; now it goes to its storage.
		a.Store.SetBackupPlace(backup.ID, "pending", "")
		name := a.storageName(pool)
		err := a.syncPool(ctx, pool, func(n, total int) {
			a.Store.SetItemProgress(item.ID, lang.Render(lang.Ref("jobs.backup_progress_transfer", lang.Params{"storage": name, "done": n, "total": total})))
		})
		if err != nil {
			done = lang.Pair(done, a.transferText(pool, err))
		}
	}
	unlock()
	a.trimBackups(site)
	return audit("ok", done)
}

// listEntry reads one entry of the file list: path, size, modification time and mode.
func listEntry(raw []any) (listedFile, bool) {
	if len(raw) != 4 {
		return listedFile{}, false
	}
	path, ok := raw[0].(string)
	size, ok2 := raw[1].(float64)
	mtime, ok3 := raw[2].(float64)
	mode, ok4 := raw[3].(float64)
	if !ok || !ok2 || !ok3 || !ok4 || size < 0 || size > 1<<44 || mode < 0 || mode > 0o7777 || len(path) > 1000 {
		return listedFile{}, false
	}
	return listedFile{path: path, size: int64(size), mtime: int64(mtime), mode: uint32(mode) & 0o777}, true
}

// tableEntry gives the piece of the dump of a table from the backup before, when the site says
// the table is as it was then.
func (r *reference) tableEntry(name, check string) (objstore.Entry, bool) {
	if r == nil {
		return objstore.Entry{}, false
	}
	e, ok := r.tables[name]
	if !ok || check == "" || e.Check != check {
		return objstore.Entry{}, false
	}
	return e, true
}

func countSame(st backupStatus) int {
	n := 0
	for _, o := range st.DBOrder {
		if o.Same {
			n++
		}
	}
	return n
}
