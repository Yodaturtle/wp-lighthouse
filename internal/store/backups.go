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
	// Format 2: the backup lies as a manifest and objects of its pool. NewBytes is the room it
	// added when it was made, SentBytes what the site handed over for it.
	Format    int    `json:"format"`
	Pool      string `json:"-"`
	NewBytes  int64  `json:"new_bytes"`
	SentBytes int64  `json:"sent_bytes"`
	Damaged   bool   `json:"damaged"`
	CheckedAt int64  `json:"checked_at"`
	// Place: '' here, 'pending' waiting for the transfer to its storage, 'remote' on its storage.
	Place      string `json:"place"`
	PlaceError string `json:"place_error"`
}

const backupCols = `id,site_id,site_name,site_url,status,folder,db_size,db_sha256,tables,row_count,files_size,files_sha256,files,left_out,notes,site_prefix,site_home,site_root,site_wp,origin,encrypted,secret,bundle_size,bundle_sha256,created_by,created_at,finished_at,format,pool,new_bytes,sent_bytes,damaged,checked_at,place,place_error`

func scanBackup(r interface{ Scan(...any) error }) (Backup, error) {
	var b Backup
	err := r.Scan(&b.ID, &b.SiteID, &b.SiteName, &b.SiteURL, &b.Status, &b.Folder, &b.DBSize, &b.DBSHA256, &b.Tables, &b.Rows, &b.FilesSize, &b.FilesSHA256,
		&b.Files, &b.LeftOut, &b.Notes, &b.SitePrefix, &b.SiteHome, &b.SiteRoot, &b.SiteWP, &b.Origin, &b.Encrypted, &b.Secret, &b.BundleSize, &b.BundleSHA256, &b.CreatedBy, &b.CreatedAt, &b.FinishedAt,
		&b.Format, &b.Pool, &b.NewBytes, &b.SentBytes, &b.Damaged, &b.CheckedAt, &b.Place, &b.PlaceError)
	return b, err
}

// CreateBackup notes a backup that begins and returns its id.
func (s *Store) CreateBackup(b Backup) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO backups(site_id,site_name,site_url,status,folder,origin,created_by,created_at,pool) VALUES(?,?,?,?,?,?,?,?,?)`,
		b.SiteID, b.SiteName, b.SiteURL, "running", b.Folder, b.Origin, b.CreatedBy, b.CreatedAt, b.Pool)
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

// StoreBackupObjects notes that a backup lies as a manifest and objects of a pool: its contents
// with their sizes and digests, whether its objects are sealed, and the room it added.
func (s *Store) StoreBackupObjects(b Backup) error {
	_, err := s.db.Exec(`UPDATE backups SET format=2, pool=?, encrypted=?, secret=?, bundle_size=0, bundle_sha256='', db_size=?, db_sha256=?, files_size=?, files_sha256=?, files=?, new_bytes=?, sent_bytes=?, damaged=0, checked_at=? WHERE id=?`,
		b.Pool, b.Encrypted, b.Secret, b.DBSize, b.DBSHA256, b.FilesSize, b.FilesSHA256, b.Files, b.NewBytes, b.SentBytes, b.CheckedAt, b.ID)
	if err == nil {
		s.changed("backups")
	}
	return err
}

// MarkBackupChecked notes the result of checking the objects of a backup.
func (s *Store) MarkBackupChecked(id int64, damaged bool, at int64) error {
	_, err := s.db.Exec(`UPDATE backups SET damaged=?, checked_at=? WHERE id=?`, damaged, at, id)
	if err == nil {
		s.changed("backups")
	}
	return err
}

// BackupsOfPool lists the backups whose objects lie in a pool.
func (s *Store) BackupsOfPool(pool string) ([]Backup, error) {
	rows, err := s.db.Query(`SELECT `+backupCols+` FROM backups WHERE pool=? ORDER BY id DESC`, pool)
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

// BackupObject is an object of a pool as this instance knows it.
type BackupObject struct {
	Hash   string
	Sealed bool
	Size   int64
	Stored int64
	// Remote: the object lies on the storage of its pool.
	Remote bool
}

// BackupObjectOf tells whether a pool holds an object.
func (s *Store) BackupObjectOf(pool, hash string, sealed bool) (BackupObject, bool) {
	o := BackupObject{Hash: hash, Sealed: sealed}
	err := s.db.QueryRow(`SELECT size, stored, remote FROM backup_objects WHERE pool=? AND sealed=? AND hash=?`, pool, sealed, hash).Scan(&o.Size, &o.Stored, &o.Remote)
	return o, err == nil
}

// AddBackupObject notes an object of a pool.
func (s *Store) AddBackupObject(pool string, o BackupObject) error {
	_, err := s.db.Exec(`INSERT INTO backup_objects(pool,sealed,hash,size,stored,created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(pool,sealed,hash) DO UPDATE SET size=excluded.size, stored=excluded.stored`, pool, o.Sealed, o.Hash, o.Size, o.Stored, now())
	return err
}

// RemoveBackupObject forgets an object of a pool.
func (s *Store) RemoveBackupObject(pool, hash string, sealed bool) error {
	_, err := s.db.Exec(`DELETE FROM backup_objects WHERE pool=? AND sealed=? AND hash=?`, pool, sealed, hash)
	return err
}

// BackupObjects calls fn for every object of a pool.
func (s *Store) BackupObjects(pool string, fn func(BackupObject)) error {
	rows, err := s.db.Query(`SELECT hash, sealed, size, stored, remote FROM backup_objects WHERE pool=?`, pool)
	if err != nil {
		return err
	}
	defer rows.Close()
	var all []BackupObject
	for rows.Next() {
		var o BackupObject
		if err := rows.Scan(&o.Hash, &o.Sealed, &o.Size, &o.Stored, &o.Remote); err != nil {
			return err
		}
		all = append(all, o)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range all {
		fn(o)
	}
	return nil
}

// PoolRoom gives the room the objects of each pool take.
func (s *Store) PoolRoom() map[string]int64 {
	out := map[string]int64{}
	rows, err := s.db.Query(`SELECT pool, SUM(stored) FROM backup_objects GROUP BY pool`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var pool string
		var n int64
		if rows.Scan(&pool, &n) == nil {
			out[pool] = n
		}
	}
	return out
}

// Pools lists every pool that holds objects or backups.
func (s *Store) Pools() []string {
	rows, err := s.db.Query(`SELECT pool FROM backup_objects UNION SELECT pool FROM backups WHERE pool<>'' UNION SELECT pool FROM backup_keys`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// BackupKey gives the sealed key of a pool; empty when it has none.
func (s *Store) BackupKey(pool string) string {
	var secret string
	s.db.QueryRow(`SELECT secret FROM backup_keys WHERE pool=?`, pool).Scan(&secret)
	return secret
}

// SetBackupKey stores the sealed key of a pool unless it has one; it returns the one in force.
func (s *Store) SetBackupKey(pool, secret string) (string, error) {
	if _, err := s.db.Exec(`INSERT INTO backup_keys(pool,secret,created_at) VALUES(?,?,?) ON CONFLICT(pool) DO NOTHING`, pool, secret, now()); err != nil {
		return "", err
	}
	return s.BackupKey(pool), nil
}

// DropPool forgets the objects, the key and the storage of a pool that holds no backup any more.
func (s *Store) DropPool(pool string) {
	s.db.Exec(`DELETE FROM backup_objects WHERE pool=?`, pool)
	s.db.Exec(`DELETE FROM backup_keys WHERE pool=?`, pool)
	s.db.Exec(`DELETE FROM backup_pools WHERE pool=?`, pool)
}

// MarkBackupObjectRemote notes that an object was handed over to the storage of its pool.
func (s *Store) MarkBackupObjectRemote(pool, hash string, sealed bool) error {
	_, err := s.db.Exec(`UPDATE backup_objects SET remote=1 WHERE pool=? AND sealed=? AND hash=?`, pool, sealed, hash)
	return err
}

// PendingBackupObjects lists the objects of a pool that are not on its storage yet.
func (s *Store) PendingBackupObjects(pool string) ([]BackupObject, error) {
	rows, err := s.db.Query(`SELECT hash, sealed, size, stored FROM backup_objects WHERE pool=? AND remote=0`, pool)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupObject
	for rows.Next() {
		var o BackupObject
		if err := rows.Scan(&o.Hash, &o.Sealed, &o.Size, &o.Stored); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// PoolPlace is a pool whose objects lie on a storage.
type PoolPlace struct {
	Pool      string
	StorageID string
	Remote    string
}

// PoolPlaceOf gives the storage of a pool; ok is false for a pool of this instance.
func (s *Store) PoolPlaceOf(pool string) (PoolPlace, bool) {
	p := PoolPlace{Pool: pool}
	err := s.db.QueryRow(`SELECT storage_id, remote FROM backup_pools WHERE pool=?`, pool).Scan(&p.StorageID, &p.Remote)
	return p, err == nil
}

// SetPoolPlace notes the storage of a pool unless it has one; it returns the one in force.
func (s *Store) SetPoolPlace(p PoolPlace) (PoolPlace, error) {
	if _, err := s.db.Exec(`INSERT INTO backup_pools(pool,storage_id,remote) VALUES(?,?,?) ON CONFLICT(pool) DO NOTHING`, p.Pool, p.StorageID, p.Remote); err != nil {
		return p, err
	}
	got, _ := s.PoolPlaceOf(p.Pool)
	return got, nil
}

// PoolsOfStorage lists the pools that lie on a storage.
func (s *Store) PoolsOfStorage(storageID string) []string {
	rows, err := s.db.Query(`SELECT pool FROM backup_pools WHERE storage_id=? ORDER BY pool`, storageID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// SetBackupPlace notes where a backup lies.
func (s *Store) SetBackupPlace(id int64, place, problem string) error {
	_, err := s.db.Exec(`UPDATE backups SET place=?, place_error=? WHERE id=?`, place, problem, id)
	if err == nil {
		s.changed("backups")
	}
	return err
}

// SetPoolBackupsPlace notes where the complete backups of a pool lie that wait for their transfer.
func (s *Store) SetPoolBackupsPlace(pool, place, problem string) error {
	_, err := s.db.Exec(`UPDATE backups SET place=?, place_error=? WHERE pool=? AND status='ok' AND place='pending'`, place, problem, pool)
	if err == nil {
		s.changed("backups")
	}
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
	Storage  string `json:"storage"` // group, local or the id of a storage
	Secret   string `json:"-"`       // password, sealed
	LastRun  int64  `json:"-"`
	Stored   bool   `json:"-"`
}

// SiteBackupSettings gives the backup settings of a site; a site without any follows its group,
// unencrypted.
func (s *Store) SiteBackupSettings(siteID string) BackupSettings {
	b := BackupSettings{SiteID: siteID, Schedule: "group", Weekday: -1, Hour: 3, Storage: "group"}
	err := s.db.QueryRow(`SELECT schedule,weekday,hour,keep,encrypt,storage,secret,last_run FROM site_backup_settings WHERE site_id=?`, siteID).
		Scan(&b.Schedule, &b.Weekday, &b.Hour, &b.Keep, &b.Encrypt, &b.Storage, &b.Secret, &b.LastRun)
	b.Stored = err == nil
	return b
}

// AllBackupSettings gives the stored backup settings of all sites by site.
func (s *Store) AllBackupSettings() map[string]BackupSettings {
	out := map[string]BackupSettings{}
	rows, err := s.db.Query(`SELECT site_id,schedule,weekday,hour,keep,encrypt,storage,secret,last_run FROM site_backup_settings`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var b BackupSettings
		if rows.Scan(&b.SiteID, &b.Schedule, &b.Weekday, &b.Hour, &b.Keep, &b.Encrypt, &b.Storage, &b.Secret, &b.LastRun) == nil {
			b.Stored = true
			out[b.SiteID] = b
		}
	}
	return out
}

// SetSiteBackupSettings stores the backup settings of a site.
func (s *Store) SetSiteBackupSettings(b BackupSettings) error {
	if b.Storage == "" {
		b.Storage = "group"
	}
	_, err := s.db.Exec(`INSERT INTO site_backup_settings(site_id,schedule,weekday,hour,keep,encrypt,storage,secret) VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET schedule=excluded.schedule, weekday=excluded.weekday, hour=excluded.hour, keep=excluded.keep, encrypt=excluded.encrypt, storage=excluded.storage, secret=excluded.secret`,
		b.SiteID, b.Schedule, b.Weekday, b.Hour, b.Keep, b.Encrypt, b.Storage, b.Secret)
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
