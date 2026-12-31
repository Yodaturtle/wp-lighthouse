package api

import (
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// backupTicket lets one account fetch one archive of one backup once, shortly after it asked.
type backupTicket struct {
	backupID int64
	archive  string
	plain    bool
	userID   int64
	expires  time.Time
	// While the archives are put together the ticket waits; problem is what went wrong.
	preparing bool
	problem   error
}

// How long a ticket is good for: from the last sign of the browser that waits for it.
const backupTicketLife = time.Minute

var backupTickets = struct {
	sync.Mutex
	items map[string]*backupTicket
}{items: map[string]*backupTicket{}}

// backupAllowed tells whether the account may have a backup: it manages the site the backup is
// of, or the site is gone and the account is a system administrator.
func (s *Server) backupAllowed(c *reqCtx, b store.Backup) bool {
	if c.remote {
		return false
	}
	site, err := s.app.Store.Site(b.SiteID)
	if err != nil {
		return c.grants.Sysadmin
	}
	return s.visible(c, site) && s.viewSite(c, site).Level >= auth.LevelManage
}

// siteBackups lists the backups of a site.
func (s *Server) siteBackups(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if c.remote || s.viewSite(c, site).Level < auth.LevelManage {
		return nil, forbidden()
	}
	list, err := s.app.Store.Backups(site.ID)
	if err != nil {
		return nil, err
	}
	checking := s.app.CheckingBackup()
	names := s.app.PoolStorageNames()
	out := make([]siteBackupView, 0, len(list))
	for _, b := range list {
		out = append(out, siteBackupView{Backup: b, Checking: b.ID == checking, Storage: names[b.Pool]})
	}
	return out, nil
}

// siteBackupView is a backup in the list of a site; Checking: its contents are being checked.
// Storage names the storage it lies on; empty: this instance.
type siteBackupView struct {
	store.Backup
	Checking bool   `json:"checking"`
	Storage  string `json:"storage"`
}

// backupView is a backup in the list of all backups, with what the list needs of its site.
type backupView struct {
	store.Backup
	// SiteGone: the site was removed from Lighthouse; the backup stays until it is deleted.
	SiteGone  bool   `json:"site_gone"`
	GroupName string `json:"group_name"`
	Storage   string `json:"storage"`
}

// backupSiteView is a site in the list of all backups: what it has and whether it may be backed up.
type backupSiteView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	GroupName string `json:"group_name"`
	Allowed   bool   `json:"allowed"`
	Count     int    `json:"count"`
	Size      int64  `json:"size"`
	// Stored: the room the backups of the site take; content shared by several lies once.
	Stored    int64 `json:"stored"`
	LastAt    int64 `json:"last_at"`
	Scheduled bool  `json:"scheduled"`
}

// allBackups lists the backups of every site the account manages, and those sites with what they
// have. Backups of sites that are gone are for system administrators.
func (s *Server) allBackups(c *reqCtx) (any, error) {
	if c.remote {
		return nil, forbidden()
	}
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	groups, _ := s.app.Store.Groups()
	scheduled := map[int64]bool{}
	for _, g := range groups {
		scheduled[g.ID] = g.BackupOn
	}
	byID := map[string]store.Site{}
	for _, site := range sites {
		byID[site.ID] = site
	}
	list, err := s.app.Store.Backups("")
	if err != nil {
		return nil, err
	}
	out := []backupView{}
	names := s.app.PoolStorageNames()
	perSite := map[string]*backupSiteView{}
	siteList := []*backupSiteView{}
	for _, site := range sites {
		if site.RemoteID != 0 || s.viewSite(c, site).Level < auth.LevelManage {
			continue
		}
		v := &backupSiteView{ID: site.ID, Name: site.Name, URL: site.URL, GroupName: site.GroupName, Allowed: app.SiteHasCap(site, protocol.CapBackup), Scheduled: s.app.BackupScheduled(site, scheduled[site.GroupID])}
		perSite[site.ID] = v
		siteList = append(siteList, v)
	}
	for _, b := range list {
		site, ok := byID[b.SiteID]
		if !ok {
			if c.grants.Sysadmin {
				out = append(out, backupView{Backup: b, SiteGone: true, Storage: names[b.Pool]})
			}
			continue
		}
		v := perSite[site.ID]
		if v == nil {
			continue
		}
		out = append(out, backupView{Backup: b, GroupName: site.GroupName, Storage: names[b.Pool]})
		if b.Status == "ok" {
			v.Count++
			v.Size += b.DBSize + b.FilesSize
			v.LastAt = max(v.LastAt, b.CreatedAt)
			if b.Format != 2 {
				v.Stored += max(b.BundleSize, b.DBSize+b.FilesSize)
			}
		}
	}
	room := s.app.Store.PoolRoom()
	// A site has one pool here and one per storage its backups went to.
	for pool, n := range room {
		if v := perSite[pool]; v != nil {
			v.Stored += n
		} else if i := strings.LastIndex(pool, "-"); i > 0 && perSite[pool[:i]] != nil {
			perSite[pool[:i]].Stored += n
		}
	}
	var stored int64
	for _, v := range siteList {
		stored += v.Stored
	}
	// Backups of sites that are gone take room as well; system administrators see them.
	if c.grants.Sysadmin {
		pools := map[string]bool{}
		for _, b := range out {
			if !b.SiteGone || b.Status != "ok" {
				continue
			}
			if b.Format != 2 {
				stored += max(b.BundleSize, b.DBSize+b.FilesSize)
			} else if !pools[b.Pool] {
				pools[b.Pool] = true
				stored += room[b.Pool]
			}
		}
	}
	return map[string]any{"backups": out, "sites": siteList, "stored": stored, "checking": s.app.CheckingBackup()}, nil
}

func (s *Server) loadBackup(c *reqCtx) (store.Backup, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return store.Backup{}, err
	}
	b, err := s.app.Store.Backup(id)
	if err != nil || !s.backupAllowed(c, b) {
		return b, notFound()
	}
	if err := s.requireStepUp(c); err != nil {
		return b, err
	}
	return b, nil
}

// backupTicketCreate issues the ticket for one archive of a backup.
func (s *Server) backupTicketCreate(c *reqCtx) (any, error) {
	b, err := s.loadBackup(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		Archive string `json:"archive"`
		// Plain: an encrypted backup decrypted; this takes its password.
		Plain    bool   `json:"plain"`
		Password string `json:"password"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	names := s.app.BackupNames(b)
	archive := map[string]string{"all": names.Bundle, "database": names.Database, "files": names.Files}[in.Archive]
	if archive == "" || b.Status != "ok" {
		return nil, notFound()
	}
	plain := b.Encrypted && (in.Plain || archive != names.Bundle)
	if plain {
		if in.Password == "" {
			return nil, app.Fail(http.StatusBadRequest, "PASSWORD_REQUIRED", "errors.backup_password_required")
		}
		if !s.app.CheckBackupPassword(b, in.Password) {
			s.app.Store.Audit(c.actor(), c.ip, "backup.password_wrong", b.SiteName, lang.DateTime(time.Unix(b.CreatedAt, 0)))
			return nil, app.Fail(http.StatusBadRequest, "WRONG_PASSWORD", "errors.backup_password_wrong")
		}
	}
	token := keys.RandomToken(32)
	backupTickets.Lock()
	for k, t := range backupTickets.items {
		if !t.preparing && t.expires.Before(time.Now()) {
			delete(backupTickets.items, k)
		}
	}
	preparing := s.app.NeedsPreparation(b)
	ticket := &backupTicket{backupID: b.ID, archive: archive, plain: plain, userID: c.user.ID, expires: time.Now().Add(backupTicketLife), preparing: preparing}
	backupTickets.items[token] = ticket
	backupTickets.Unlock()
	if preparing {
		s.app.Go(func() {
			err := s.app.PrepareArchives(b, archive)
			backupTickets.Lock()
			ticket.preparing, ticket.problem = false, err
			ticket.expires = time.Now().Add(backupTicketLife)
			backupTickets.Unlock()
		})
	}
	return map[string]any{"ticket": token, "ready": !preparing}, nil
}

// backupTicketState tells the browser how far the preparation of its download is.
func (s *Server) backupTicketState(c *reqCtx) (any, error) {
	backupTickets.Lock()
	ticket := backupTickets.items[c.r.PathValue("ticket")]
	if ticket == nil || ticket.userID != c.user.ID || (!ticket.preparing && ticket.expires.Before(time.Now())) {
		backupTickets.Unlock()
		return nil, notFound()
	}
	ticket.expires = time.Now().Add(backupTicketLife)
	preparing, problem, id := ticket.preparing, ticket.problem, ticket.backupID
	backupTickets.Unlock()
	if problem != nil {
		return nil, problem
	}
	done, total, _ := s.app.ArchiveProgress(id)
	return map[string]any{"ready": !preparing, "done": done, "total": total}, nil
}

// backupDownload hands out an archive of a backup as a file to save.
func (s *Server) backupDownload(c *reqCtx) (any, error) {
	token := c.r.URL.Query().Get("ticket")
	backupTickets.Lock()
	held, ok := backupTickets.items[token]
	delete(backupTickets.items, token)
	var ticket backupTicket // as it stands now; the preparation may still write to the other
	if ok {
		ticket = *held
	}
	backupTickets.Unlock()
	if !ok || ticket.userID != c.user.ID || (!ticket.preparing && ticket.expires.Before(time.Now())) {
		return nil, notFound()
	}
	b, err := s.app.Store.Backup(ticket.backupID)
	if err != nil || !s.backupAllowed(c, b) {
		return nil, notFound()
	}
	stamp := time.Unix(b.CreatedAt, 0)
	if ticket.archive == s.app.BackupNames(b).Bundle {
		// Both archives with checksums and instructions in one file, put together while sending.
		s.app.Store.Audit(c.actor(), c.ip, "backup.download", b.SiteName, ticket.archive)
		name := app.BundleName(c.language(), b, b.Encrypted && !ticket.plain)
		c.w.Header().Set("Content-Type", "application/zip")
		c.w.Header().Set("X-Content-Type-Options", "nosniff")
		c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		s.app.SendBundle(c.w, b, ticket.plain)
		return nil, errHandled
	}
	s.app.Store.Audit(c.actor(), c.ip, "backup.download", b.SiteName, ticket.archive)
	archiveFileKey := "backup.file_database"
	if ticket.archive == s.app.BackupNames(b).Files {
		archiveFileKey = "backup.file_files"
	}
	if b.Encrypted || b.Format == 2 {
		rc, size, err := s.app.OpenArchive(b, ticket.archive)
		if err != nil {
			return nil, notFound()
		}
		defer rc.Close()
		name := c.language().T(archiveFileKey, lang.Params{"date": stamp.Format("2006-01-02-1504")})
		c.w.Header().Set("Content-Type", "application/zip")
		c.w.Header().Set("X-Content-Type-Options", "nosniff")
		c.w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		io.Copy(c.w, rc)
		return nil, errHandled
	}
	file, err := os.Open(s.app.BackupPath(b, ticket.archive))
	if err != nil {
		return nil, notFound()
	}
	defer file.Close()
	name := c.language().T(archiveFileKey, lang.Params{"date": stamp.Format("2006-01-02-1504")})
	c.w.Header().Set("Content-Type", "application/zip")
	c.w.Header().Set("X-Content-Type-Options", "nosniff")
	c.w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	http.ServeContent(c.w, c.r, "", stamp, file)
	return nil, errHandled
}

// backupCheck reads every content of a backup in the background and compares it with its hash;
// the list shows the result when it is done.
func (s *Server) backupCheck(c *reqCtx) (any, error) {
	b, err := s.loadBackup(c)
	if err != nil {
		return nil, err
	}
	if b.Format != 2 || b.Status != "ok" {
		return nil, app.Fail(http.StatusConflict, "STATE", "errors.backup_not_checkable")
	}
	if !s.app.StartBackupCheck(b) {
		return nil, app.Fail(http.StatusConflict, "BUSY", "errors.backup_check_running")
	}
	s.app.Store.Audit(c.actor(), c.ip, "backup.check", b.SiteName, lang.DateTime(time.Unix(b.CreatedAt, 0)))
	return map[string]bool{"started": true}, nil
}

func (s *Server) backupDelete(c *reqCtx) (any, error) {
	b, err := s.loadBackup(c)
	if err != nil {
		return nil, err
	}
	if err := s.app.RemoveBackup(b, c.actor(), c.ip); err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

// backupRestore plays a backup onto another site of this instance, as a job.
func (s *Server) backupRestore(c *reqCtx) (any, error) {
	b, err := s.loadBackup(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		SiteID   string `json:"site_id"`
		Safety   bool   `json:"safety"`
		Exact    bool   `json:"exact"`
		TestCopy bool   `json:"test_copy"`
		NewURL   string `json:"new_url"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	target, err := s.app.Store.Site(in.SiteID)
	if err != nil || !s.visible(c, target) {
		return nil, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.restore_target_missing")
	}
	if s.viewSite(c, target).Level < auth.LevelManage {
		return nil, forbidden()
	}
	if err := s.app.RestoreCheck(b, target); err != nil {
		return nil, err
	}
	plan, err := s.app.PlanJob(app.JobRequest{Action: app.BackupRestore, SiteIDs: []string{target.ID}, BackupID: b.ID, Safety: in.Safety, Exact: in.Exact, TestCopy: in.TestCopy, NewURL: in.NewURL}, c.actor(), c.grants)
	if err != nil {
		return nil, err
	}
	id, err := s.app.CreateJob(plan, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "skipped": plan.Skipped}, nil
}

// backupUploadStart opens the upload of a backup from elsewhere into the backups of a site.
func (s *Server) backupUploadStart(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if c.remote || s.viewSite(c, site).Level < auth.LevelManage {
		return nil, forbidden()
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	b, err := s.app.StartUpload(site, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": b.ID, "piece": app.MaxUploadPiece}, nil
}

// uploadingBackup is a backup being uploaded by the user who started it.
func (s *Server) uploadingBackup(c *reqCtx) (store.Backup, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return store.Backup{}, err
	}
	b, err := s.app.Store.Backup(id)
	if err != nil || !s.backupAllowed(c, b) || b.Origin != "upload" || b.CreatedBy != c.actor() {
		return b, notFound()
	}
	return b, nil
}

// backupUploadPiece appends one piece to an archive of an uploaded backup.
func (s *Server) backupUploadPiece(c *reqCtx) (any, error) {
	b, err := s.uploadingBackup(c)
	if err != nil {
		return nil, err
	}
	names := s.app.BackupNames(b)
	archive := map[string]string{"all": names.Bundle, "database": names.Database, "files": names.Files}[c.r.PathValue("archive")]
	if archive == "" {
		return nil, notFound()
	}
	offset, err := strconv.ParseInt(c.r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		return nil, app.Invalid("errors.upload_order")
	}
	size, err := s.app.UploadPiece(b, archive, offset, c.r.Body)
	if err != nil {
		return nil, err
	}
	return map[string]any{"size": size}, nil
}

// backupUploadFinish checks the uploaded archives and makes the backup usable; an encrypted
// backup needs its password.
func (s *Server) backupUploadFinish(c *reqCtx) (any, error) {
	b, err := s.uploadingBackup(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	return s.app.FinishUpload(b, in.Password, c.actor(), c.ip)
}

// backupUploadFree opens the upload of a backup that is placed by what it says it is of; it may
// be of a site that is not here. For system administrators.
func (s *Server) backupUploadFree(c *reqCtx) (any, error) {
	if c.remote || !c.grants.Sysadmin {
		return nil, forbidden()
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	b, err := s.app.StartUpload(store.Site{}, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": b.ID, "piece": app.MaxUploadPiece}, nil
}
