package app

import (
	"archive/zip"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	yzip "github.com/yeka/zip"

	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// BackupManifest is the file that tells what a backup is of; it travels in both archives.
const BackupManifest = "lighthouse-backup.json"

// MaxUploadPiece is the largest piece of an archive one request may carry.
const MaxUploadPiece = 16 << 20

// MaxUploadArchive is the largest archive that can be uploaded.
const MaxUploadArchive = 64 << 30

// backupManifest is what Lighthouse writes about a backup into its archives.
type backupManifest struct {
	Format    int             `json:"format"`
	Site      backupSiteFacts `json:"site"`
	Name      string          `json:"name"`
	URL       string          `json:"url"`
	CreatedAt int64           `json:"created_at"`
	Tables    int             `json:"tables"`
	Files     int             `json:"files"`
}

// writeManifest adds the manifest to an archive.
func writeManifest(zw *zip.Writer, site store.Site, b store.Backup, st backupStatus) error {
	w, err := zw.Create(BackupManifest)
	if err != nil {
		return err
	}
	data, _ := json.MarshalIndent(backupManifest{Format: 1, Site: st.Site, Name: site.Name, URL: site.URL, CreatedAt: b.CreatedAt, Tables: st.Tables, Files: st.Files}, "", "  ")
	_, err = w.Write(data)
	return err
}

// StartUpload opens a backup that arrives from elsewhere: its archives are uploaded piece by
// piece, then checked. Until then it counts as running and is pruned like one. A backup without
// a site is placed by what it says it is of when it is finished.
func (a *App) StartUpload(site store.Site, actor, ip string) (store.Backup, error) {
	b := store.Backup{SiteID: site.ID, SiteName: site.Name, SiteURL: site.URL, Status: "running", Origin: "upload", Folder: keys.RandomToken(16), CreatedBy: actor, CreatedAt: a.Clock().Unix()}
	dir := filepath.Join(a.backupDir(), b.Folder)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return b, err
	}
	id, err := a.Store.CreateBackup(b)
	if err != nil {
		os.RemoveAll(dir)
		return b, err
	}
	b.ID = id
	a.Store.Audit(actor, ip, "backup.upload_start", site.Name, "")
	return b, nil
}

// UploadPiece appends a piece to an archive of an uploaded backup. Pieces arrive in order: the
// offset must be the size the archive has so far.
func (a *App) UploadPiece(b store.Backup, archive string, offset int64, body io.Reader) (int64, error) {
	if b.Origin != "upload" || b.Status != "running" {
		return 0, Fail(http.StatusConflict, "STATE", "errors.upload_closed")
	}
	path := a.BackupPath(b, archive)
	var have int64
	if info, err := os.Stat(path); err == nil {
		have = info.Size()
	}
	if offset != have {
		return have, Fail(http.StatusConflict, "STATE", "errors.upload_order")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return have, err
	}
	n, err := io.Copy(f, io.LimitReader(body, MaxUploadPiece+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil || n > MaxUploadPiece || have+n > MaxUploadArchive {
		// A piece that did not arrive whole is taken back, so the next attempt fits.
		os.Truncate(path, have)
		if err == nil {
			return have, Invalid("errors.upload_too_large")
		}
		return have, err
	}
	return have + n, nil
}

// BackupUploadResult is a finished backup upload: the backup, and whether it was there already.
type BackupUploadResult struct {
	store.Backup
	// Duplicate: the same backup was there already; the upload was dropped for it.
	Duplicate bool `json:"duplicate"`
}

// FinishUpload checks the uploaded archives and makes the backup usable: both must be readable
// ZIP files, the database archive must hold a dump, and what the backup is of must be known. An
// encrypted one-file backup needs its password. A backup that is there already is not kept twice.
func (a *App) FinishUpload(b store.Backup, password, actor, ip string) (BackupUploadResult, error) {
	if b.Origin != "upload" || b.Status != "running" {
		return BackupUploadResult{Backup: b}, Fail(http.StatusConflict, "STATE", "errors.upload_closed")
	}
	// A backup that came as one file is taken apart first.
	cameEncrypted := ""
	if _, err := os.Stat(a.BackupPath(b, backupNames.Bundle)); err == nil {
		said, encrypted, err := a.inspectBundle(b)
		if err != nil {
			return BackupUploadResult{Backup: b}, err
		}
		if said != nil && said.DBContent != "" {
			if same, ok := a.sameBackup(b, said.URL, said.Site.Home, said.DBContent, said.FilesContent); ok {
				return a.dropDuplicate(b, same, actor, ip), nil
			}
		}
		if said != nil && said.DBSHA256 != "" {
			if same, ok := a.sameBackup(b, said.URL, said.Site.Home, said.DBSHA256, said.FilesSHA256); ok {
				return a.dropDuplicate(b, same, actor, ip), nil
			}
		}
		if encrypted && password == "" {
			return BackupUploadResult{Backup: b}, Fail(http.StatusBadRequest, "PASSWORD_REQUIRED", "errors.backup_password_required")
		}
		if err := a.unpackBundle(b, password); err != nil {
			return BackupUploadResult{Backup: b}, err
		}
		if encrypted {
			cameEncrypted = password
		}
	}
	res, err := a.finishArchives(b, cameEncrypted, actor, ip)
	return res, err
}

// finishArchives checks the two archives of an uploaded backup and makes it usable.
func (a *App) finishArchives(b store.Backup, cameEncrypted, actor, ip string) (BackupUploadResult, error) {
	res := BackupUploadResult{Backup: b}
	dbPath, filesPath := a.BackupPath(b, backupNames.Database), a.BackupPath(b, backupNames.Files)
	var facts *backupManifest
	var err error
	if b.DBSize, b.DBSHA256, err = archiveSum(dbPath); err != nil {
		return res, Invalid("errors.upload_database_missing")
	}
	if b.FilesSize, b.FilesSHA256, err = archiveSum(filesPath); err != nil {
		return res, Invalid("errors.upload_files_missing")
	}
	dbZip, err := zip.OpenReader(dbPath)
	if err != nil {
		return res, Invalid("errors.upload_not_zip")
	}
	defer dbZip.Close()
	filesZip, err := zip.OpenReader(filesPath)
	if err != nil {
		return res, Invalid("errors.upload_not_zip")
	}
	files := 0
	for _, f := range filesZip.File {
		if !strings.HasSuffix(f.Name, "/") && f.Name != BackupManifest && !slices.Contains(readmeNames(), f.Name) {
			files++
		}
	}
	facts = readManifest(&dbZip.Reader)
	if facts == nil {
		facts = readManifest(&filesZip.Reader)
	}
	filesZip.Close()
	var dump *zip.File
	for _, f := range dbZip.File {
		if f.Name == backupNames.Dump || f.Name == earlierBackupNames.Dump {
			dump = f
		}
	}
	if dump == nil {
		return res, Invalid("errors.upload_no_dump")
	}
	// Backups from before the manifest: the facts come from the head and the rows of the dump.
	if facts == nil || facts.Site.Prefix == "" {
		found, err := factsFromDump(dump)
		if err != nil {
			return res, Invalid("errors.upload_facts_missing")
		}
		facts = found
	}
	if !validPrefix.MatchString(facts.Site.Prefix) || facts.Site.Home == "" {
		return res, Invalid("errors.upload_facts_missing")
	}
	b.SitePrefix, b.SiteHome, b.SiteRoot, b.SiteWP = facts.Site.Prefix, facts.Site.Home, facts.Site.Root, facts.Site.WP
	b.Tables, b.Files = facts.Tables, files
	name := facts.Name
	if name == "" {
		if u, err := url.Parse(facts.Site.Home); err == nil {
			name = u.Host
		}
	}
	notes := []string{lang.Render(lang.Ref("jobs.backup_uploaded", lang.Params{"name": name, "home": facts.Site.Home}))}
	if facts.CreatedAt > 0 {
		notes = append(notes, lang.Render(lang.Ref("jobs.backup_uploaded_made", lang.Params{"date": lang.DateTime(time.Unix(facts.CreatedAt, 0))})))
	}
	b.SiteName, b.SiteURL = reportText(name, 200), reportText(facts.Site.Home, 300)
	b.Status, b.Notes, b.FinishedAt = "ok", strings.Join(notes, "\n"), a.Clock().Unix()
	dir := filepath.Dir(dbPath)
	sums := b.DBSHA256 + "  " + backupNames.Database + "\n" + b.FilesSHA256 + "  " + backupNames.Files + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sums), 0o640); err != nil {
		return res, err
	}
	// The same backup is kept once.
	if same, ok := a.sameBackup(b, facts.URL, facts.Site.Home, b.DBSHA256, b.FilesSHA256); ok {
		return a.dropDuplicate(b, same, actor, ip), nil
	}
	// A backup without a site goes to the site it is of, when that site is here.
	if b.SiteID == "" {
		if site, ok := a.siteAt(facts.URL, facts.Site.Home); ok {
			b.SiteID = site.ID
			b.SiteName, b.SiteURL = site.Name, site.URL
		}
	}
	if err := a.Store.FinishBackup(b); err != nil {
		return res, err
	}
	if b.SiteID != "" {
		a.Store.AssignBackup(b.ID, b.SiteID, b.SiteName, b.SiteURL)
	}
	a.Store.Audit(actor, ip, "backup.uploaded", b.SiteName, b.SiteURL)
	// It is kept the way its site keeps backups; one without a site stays as it came.
	sealWith := cameEncrypted
	if b.SiteID != "" {
		sealWith = ""
		if a.Store.SiteBackupSettings(b.SiteID).Encrypt {
			p, err := a.SiteBackupPassword(b.SiteID)
			if err != nil {
				return res, err
			}
			sealWith = p
		}
	}
	secret, err := a.sealedPassword(sealWith)
	if err != nil {
		a.Store.DeleteBackup(b.ID)
		os.RemoveAll(filepath.Dir(a.BackupPath(b, backupNames.Database)))
		return res, Fail(http.StatusInternalServerError, "INTERNAL", "jobs.backup_not_encrypted")
	}
	if current, err := a.Store.Backup(b.ID); err == nil {
		b = current
	}
	converted, err := a.convertBackup(b, sealWith != "", secret)
	if err != nil {
		a.Store.DeleteBackup(b.ID)
		os.RemoveAll(filepath.Dir(a.BackupPath(b, backupNames.Database)))
		return res, Fail(http.StatusInternalServerError, "INTERNAL", "jobs.backup_not_stored")
	}
	b = converted
	// The same content is kept once, however it arrived.
	for _, same := range a.Store.BackupsBySums(b.DBSHA256, b.FilesSHA256, b.ID) {
		if same.SiteID == b.SiteID || b.SiteID == "" {
			return a.dropDuplicate(b, same, actor, ip), nil
		}
	}
	res.Backup = b
	return res, nil
}

var validPrefix = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// archiveSum gives size and checksum of an archive.
func archiveSum(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, f)
	if err != nil || n == 0 {
		return 0, "", errors.New("empty")
	}
	return n, hex.EncodeToString(hash.Sum(nil)), nil
}

// readManifest reads the manifest of an archive, if it has one.
func readManifest(zr *zip.Reader) *backupManifest {
	for _, f := range zr.File {
		if f.Name != BackupManifest || f.UncompressedSize64 > 1<<20 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil
		}
		defer rc.Close()
		var m backupManifest
		if json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&m) != nil {
			return nil
		}
		return &m
	}
	return nil
}

var (
	dumpHead   = regexp.MustCompile(`^-- WordPress (\S+), table prefix ([A-Za-z0-9_]+)`)
	dumpInsert = regexp.MustCompile("^INSERT INTO `([^`]+)`")
	dumpOption = regexp.MustCompile(`\(\d+,\s*'(home|siteurl)',\s*'([^']*)'`)
)

// factsFromDump reads the table prefix and the WordPress version from the head of the dump and
// the address of the site from its options.
func factsFromDump(f *zip.File) (*backupManifest, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	m := &backupManifest{}
	sc := bufio.NewScanner(rc)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	lines, table := 0, ""
	for sc.Scan() {
		line := sc.Text()
		lines++
		if m.Site.Prefix == "" && lines < 50 {
			if g := dumpHead.FindStringSubmatch(line); g != nil {
				m.Site.WP, m.Site.Prefix = strings.TrimSuffix(g[1], ","), g[2]
			}
		}
		// Rows belong to the table the last INSERT named; only those of the options count.
		if g := dumpInsert.FindStringSubmatch(line); g != nil {
			table = g[1]
		}
		if m.Site.Prefix != "" && table == m.Site.Prefix+"options" {
			for _, g := range dumpOption.FindAllStringSubmatch(line, -1) {
				if g[1] == "home" && m.Site.Home == "" {
					m.Site.Home = strings.ReplaceAll(g[2], `\/`, "/")
				}
				if g[1] == "siteurl" && m.Site.SiteURL == "" {
					m.Site.SiteURL = strings.ReplaceAll(g[2], `\/`, "/")
				}
			}
		}
		if m.Site.Prefix != "" && m.Site.Home != "" && m.Site.SiteURL != "" {
			break
		}
	}
	if m.Site.Prefix == "" || m.Site.Home == "" {
		return nil, errors.New("facts missing")
	}
	return m, nil
}

// BundleName is the file name of the one-file download of a backup in a language; an encrypted
// one says so.
func BundleName(l *lang.Language, b store.Backup, encrypted bool) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 32
		}
		return '-'
	}, b.SiteName)
	name = strings.Trim(regexp.MustCompile(`-+`).ReplaceAllString(name, "-"), "-")
	if name == "" {
		name = l.T("formats.file_site", nil)
	}
	params := lang.Params{"site": name, "date": time.Unix(b.CreatedAt, 0).Format("2006-01-02-1504")}
	if encrypted {
		return l.T("backup.file_encrypted", params)
	}
	return l.T("backup.file_plain", params)
}

// unpackBundle takes the two archives out of an uploaded one-file backup, decrypted with the
// password if they are encrypted. Only the two archives are taken, under the names of a new
// backup or the earlier ones, each to its fixed place in the folder of the backup.
func (a *App) unpackBundle(b store.Backup, password string) error {
	bundle := a.BackupPath(b, backupNames.Bundle)
	zr, err := yzip.OpenReader(bundle)
	if err != nil {
		return Invalid("errors.upload_not_zip")
	}
	defer zr.Close()
	for _, f := range zr.File {
		target := ""
		switch f.Name {
		case backupNames.Database, earlierBackupNames.Database:
			target = backupNames.Database
		case backupNames.Files, earlierBackupNames.Files:
			target = backupNames.Files
		default:
			continue
		}
		if f.IsEncrypted() {
			f.SetPassword(password)
		}
		rc, err := f.Open()
		if errors.Is(err, yzip.ErrPassword) {
			return wrongBackupPassword()
		}
		if err != nil {
			return Invalid("errors.upload_not_zip")
		}
		out, err := os.OpenFile(a.BackupPath(b, target), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
		if err == nil {
			_, err = io.Copy(out, io.LimitReader(rc, MaxUploadArchive+1))
			if cerr := out.Close(); err == nil {
				err = cerr
			}
		}
		rc.Close()
		if errors.Is(err, yzip.ErrAuthentication) || errors.Is(err, yzip.ErrPassword) {
			os.Remove(a.BackupPath(b, target))
			return wrongBackupPassword()
		}
		if err != nil {
			return err
		}
	}
	zr.Close()
	return os.Remove(bundle)
}

func wrongBackupPassword() error {
	return Fail(http.StatusBadRequest, "WRONG_PASSWORD", "errors.backup_password_wrong")
}

// bundleFacts is what a one-file backup says about itself without its password.
type bundleFacts struct {
	backupManifest
	DBSHA256    string `json:"db_sha256"`
	FilesSHA256 string `json:"files_sha256"`
	// What the archives hold, as Lighthouse names the content of a backup.
	DBContent    string `json:"db_content"`
	FilesContent string `json:"files_content"`
}

// inspectBundle reads what an uploaded one-file backup says it is and whether its archives are
// encrypted.
func (a *App) inspectBundle(b store.Backup) (*bundleFacts, bool, error) {
	zr, err := yzip.OpenReader(a.BackupPath(b, backupNames.Bundle))
	if err != nil {
		return nil, false, Invalid("errors.upload_not_zip")
	}
	defer zr.Close()
	var facts *bundleFacts
	encrypted, archives := false, 0
	for _, f := range zr.File {
		switch f.Name {
		case backupNames.Database, backupNames.Files, earlierBackupNames.Database, earlierBackupNames.Files:
			archives++
			encrypted = encrypted || f.IsEncrypted()
		case BackupManifest:
			if f.IsEncrypted() || f.UncompressedSize64 > 1<<20 {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				continue
			}
			var m bundleFacts
			if json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&m) == nil {
				facts = &m
			}
			rc.Close()
		}
	}
	if archives == 0 {
		return nil, false, Invalid("errors.upload_database_missing")
	}
	return facts, encrypted, nil
}

// siteAt finds the own site at an address.
func (a *App) siteAt(addresses ...string) (store.Site, bool) {
	sites, err := a.Store.Sites()
	if err != nil {
		return store.Site{}, false
	}
	for _, address := range addresses {
		want := plainAddress(address)
		if want == "" {
			continue
		}
		for _, site := range sites {
			if site.RemoteID == 0 && plainAddress(site.URL) == want {
				return site, true
			}
		}
	}
	return store.Site{}, false
}

// plainAddress is an address without scheme, case and closing slash, for comparing.
func plainAddress(address string) string {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/")
}

// sameBackup finds a backup with the same archives that the upload would join: one of the site
// it goes to, or for an upload without a site one of the site it is of or one without a site.
func (a *App) sameBackup(b store.Backup, address, home, dbSum, filesSum string) (store.Backup, bool) {
	if dbSum == "" || filesSum == "" {
		return store.Backup{}, false
	}
	siteID, siteless := b.SiteID, b.SiteID == ""
	if siteless {
		if site, found := a.siteAt(address, home); found {
			siteID, siteless = site.ID, false
		}
	}
	for _, same := range a.Store.BackupsBySums(dbSum, filesSum, b.ID) {
		if !siteless && same.SiteID == siteID {
			return same, true
		}
		if _, err := a.Store.Site(same.SiteID); siteless && err != nil {
			return same, true
		}
	}
	return store.Backup{}, false
}

// dropDuplicate removes an upload that is there already and gives the backup that stays.
func (a *App) dropDuplicate(b, same store.Backup, actor, ip string) BackupUploadResult {
	a.dropBackup(b)
	if b.Format == 2 {
		a.collectPool(b.Pool)
	}
	a.Store.Audit(actor, ip, "backup.upload_duplicate", same.SiteName, lang.DateTime(time.Unix(same.CreatedAt, 0)))
	return BackupUploadResult{Backup: same, Duplicate: true}
}
