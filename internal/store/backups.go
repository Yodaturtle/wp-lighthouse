package store

// Backup is a backup of a site kept by this instance.
type Backup struct {
	ID          int64  `json:"id"`
	SiteID      string `json:"site_id"`
	SiteName    string `json:"site_name"`
	SiteURL     string `json:"site_url"`
	Status      string `json:"status"` // running, ok, failed
	Folder      string `json:"-"`      // name under the folder of backups
	DBSize      int64  `json:"db_size"`
	DBSHA256    string `json:"db_sha256"`
	Tables      int    `json:"tables"`
	Rows        int64  `json:"rows"`
	FilesSize   int64  `json:"files_size"`
	FilesSHA256 string `json:"files_sha256"`
	Files       int    `json:"files"`
	LeftOut     int    `json:"left_out"`
	// Notes: what the site and this instance noted while backing up, one per line.
	Notes string `json:"notes"`
	// Facts of the backed-up site for restoring the backup elsewhere.
	SitePrefix string `json:"site_prefix"`
	SiteHome   string `json:"site_home"`
	SiteRoot   string `json:"site_root"`
	SiteWP     string `json:"site_wp"`
	// Origin is "upload" for a backup that was uploaded here from elsewhere.
	Origin string `json:"origin"`
	// Encrypted: the backup lies as one encrypted file; Secret is its password, sealed.
	Encrypted    bool   `json:"encrypted"`
	Secret       string `json:"-"`
	BundleSize   int64  `json:"bundle_size"`
	BundleSHA256 string `json:"bundle_sha256"`
	CreatedBy    string `json:"created_by"`
	CreatedAt    int64  `json:"created_at"`
	FinishedAt   int64  `json:"finished_at"`
}

const backupCols = `id,site_id,site_name,site_url,status,folder,db_size,db_sha256,tables,row_count,files_size,files_sha256,files,left_out,notes,site_prefix,site_home,site_root,site_wp,origin,encrypted,secret,bundle_size,bundle_sha256,created_by,created_at,finished_at`

func scanBackup(r interface{ Scan(...any) error }) (Backup, error) {
	var b Backup
	err := r.Scan(&b.ID, &b.SiteID, &b.SiteName, &b.SiteURL, &b.Status, &b.Folder, &b.DBSize, &b.DBSHA256, &b.Tables, &b.Rows, &b.FilesSize, &b.FilesSHA256,
		&b.Files, &b.LeftOut, &b.Notes, &b.SitePrefix, &b.SiteHome, &b.SiteRoot, &b.SiteWP, &b.Origin, &b.Encrypted, &b.Secret, &b.BundleSize, &b.BundleSHA256, &b.CreatedBy, &b.CreatedAt, &b.FinishedAt)
	return b, err
}

// CreateBackup notes a backup that begins and returns its id.
func (s *Store) CreateBackup(b Backup) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO backups(site_id,site_name,site_url,status,folder,origin,created_by,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		b.SiteID, b.SiteName, b.SiteURL, "running", b.Folder, b.Origin, b.CreatedBy, b.CreatedAt)
	if err != nil {
		return 0, err
	}
	s.changed("backups")
	return res.LastInsertId()
}

// FinishBackup stores how a backup ended.
func (s *Store) FinishBackup(b Backup) error {
	_, err := s.db.Exec(`UPDATE backups SET status=?, db_size=?, db_sha256=?, tables=?, row_count=?, files_size=?, files_sha256=?, files=?, left_out=?, notes=?, site_prefix=?, site_home=?, site_root=?, site_wp=?, site_name=?, site_url=?, finished_at=? WHERE id=?`,
		b.Status, b.DBSize, b.DBSHA256, b.Tables, b.Rows, b.FilesSize, b.FilesSHA256, b.Files, b.LeftOut, b.Notes, b.SitePrefix, b.SiteHome, b.SiteRoot, b.SiteWP, b.SiteName, b.SiteURL, b.FinishedAt, b.ID)
	s.changed("backups")
	return err
}

// Backup returns one backup.
func (s *Store) Backup(id int64) (Backup, error) {
	return scanBackup(s.db.QueryRow(`SELECT `+backupCols+` FROM backups WHERE id=?`, id))
}

// Backups lists the backups of a site, or of all sites for an empty id, newest first.
func (s *Store) Backups(siteID string) ([]Backup, error) {
	rows, err := s.db.Query(`SELECT `+backupCols+` FROM backups WHERE ?='' OR site_id=? ORDER BY id DESC`, siteID, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Backup{}
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// DeleteBackup forgets a backup; its folder is removed by the caller.
func (s *Store) DeleteBackup(id int64) error {
	_, err := s.db.Exec(`DELETE FROM backups WHERE id=?`, id)
	s.changed("backups")
	return err
}

// SealBackup notes that a backup now lies as one encrypted file.
func (s *Store) SealBackup(id int64, secret string, size int64, sum string) error {
	_, err := s.db.Exec(`UPDATE backups SET encrypted=1, secret=?, bundle_size=?, bundle_sha256=? WHERE id=?`, secret, size, sum, id)
	if err == nil {
		s.changed("backups")
	}
	return err
}

// AssignBackup puts a backup to a site.
func (s *Store) AssignBackup(id int64, siteID, siteName, siteURL string) error {
	_, err := s.db.Exec(`UPDATE backups SET site_id=?, site_name=?, site_url=? WHERE id=?`, siteID, siteName, siteURL, id)
	if err == nil {
		s.changed("backups")
	}
	return err
}

// BackupsBySums lists the complete backups with these archives, apart from the one given.
func (s *Store) BackupsBySums(dbSum, filesSum string, except int64) []Backup {
	rows, err := s.db.Query(`SELECT `+backupCols+` FROM backups WHERE status='ok' AND db_sha256=? AND files_sha256=? AND id<>? ORDER BY id`, dbSum, filesSum, except)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Backup
	for rows.Next() {
		if b, err := scanBackup(rows); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// BackupSettings are the backup settings of a site.
type BackupSettings struct {
	SiteID   string `json:"site_id"`
	Schedule string `json:"schedule"` // group, off, own
	Weekday  int    `json:"weekday"`  // -1 every day
	Hour     int    `json:"hour"`
	Keep     int    `json:"keep"` // 0: as the group says
	Encrypt  bool   `json:"encrypt"`
	Secret   string `json:"-"` // password, sealed
	LastRun  int64  `json:"-"`
	Stored   bool   `json:"-"`
}

// SiteBackupSettings gives the backup settings of a site; a site without any follows its group,
// unencrypted.
func (s *Store) SiteBackupSettings(siteID string) BackupSettings {
	b := BackupSettings{SiteID: siteID, Schedule: "group", Weekday: -1, Hour: 3}
	err := s.db.QueryRow(`SELECT schedule,weekday,hour,keep,encrypt,secret,last_run FROM site_backup_settings WHERE site_id=?`, siteID).
		Scan(&b.Schedule, &b.Weekday, &b.Hour, &b.Keep, &b.Encrypt, &b.Secret, &b.LastRun)
	b.Stored = err == nil
	return b
}

// AllBackupSettings gives the stored backup settings of all sites by site.
func (s *Store) AllBackupSettings() map[string]BackupSettings {
	out := map[string]BackupSettings{}
	rows, err := s.db.Query(`SELECT site_id,schedule,weekday,hour,keep,encrypt,secret,last_run FROM site_backup_settings`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var b BackupSettings
		if rows.Scan(&b.SiteID, &b.Schedule, &b.Weekday, &b.Hour, &b.Keep, &b.Encrypt, &b.Secret, &b.LastRun) == nil {
			b.Stored = true
			out[b.SiteID] = b
		}
	}
	return out
}

// SetSiteBackupSettings stores the backup settings of a site.
func (s *Store) SetSiteBackupSettings(b BackupSettings) error {
	_, err := s.db.Exec(`INSERT INTO site_backup_settings(site_id,schedule,weekday,hour,keep,encrypt,secret) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET schedule=excluded.schedule, weekday=excluded.weekday, hour=excluded.hour, keep=excluded.keep, encrypt=excluded.encrypt, secret=excluded.secret`,
		b.SiteID, b.Schedule, b.Weekday, b.Hour, b.Keep, b.Encrypt, b.Secret)
	if err == nil {
		s.changed("sites")
	}
	return err
}

// ClaimSiteBackup marks the own backup schedule of a site as started for a slot; false if it was already.
func (s *Store) ClaimSiteBackup(siteID string, slot int64) bool {
	res, err := s.db.Exec(`UPDATE site_backup_settings SET last_run=? WHERE site_id=? AND last_run<?`, max(now(), slot), siteID, slot)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// DeleteSiteBackupSettings removes the backup settings of a site that is gone.
func (s *Store) DeleteSiteBackupSettings(siteID string) {
	s.db.Exec(`DELETE FROM site_backup_settings WHERE site_id=?`, siteID)
}
