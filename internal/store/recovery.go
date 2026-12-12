package store

import "database/sql"

// RecoveryKey is the recovery key of a site. Secret holds the key encrypted with the key of the
// installation; the site itself only knows a hash of it.
type RecoveryKey struct {
	SiteID      string
	Secret      string
	Fingerprint string
	CreatedAt   int64
	CreatedBy   string
	UsedAt      int64
	UsedBy      string
}

// RecoveryKey returns the recovery key of a site; ok is false when the site has none.
func (s *Store) RecoveryKey(siteID string) (RecoveryKey, bool) {
	var k RecoveryKey
	err := s.db.QueryRow(`SELECT site_id, secret, fingerprint, created_at, created_by, used_at, used_by FROM site_recovery WHERE site_id=?`, siteID).
		Scan(&k.SiteID, &k.Secret, &k.Fingerprint, &k.CreatedAt, &k.CreatedBy, &k.UsedAt, &k.UsedBy)
	if err == sql.ErrNoRows || err != nil {
		return RecoveryKey{}, false
	}
	return k, true
}

// SaveRecoveryKey stores a new recovery key of a site and forgets the use of the former one.
func (s *Store) SaveRecoveryKey(siteID, secret, fingerprint, by string) error {
	_, err := s.db.Exec(`INSERT INTO site_recovery(site_id, secret, fingerprint, created_at, created_by) VALUES(?,?,?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET secret=excluded.secret, fingerprint=excluded.fingerprint, created_at=excluded.created_at,
		created_by=excluded.created_by, used_at=0, used_by=''`, siteID, secret, fingerprint, now(), by)
	if err == nil {
		s.changed("sites")
	}
	return err
}

// MarkRecoveryUsed notes that the key was entered on the site.
func (s *Store) MarkRecoveryUsed(siteID string, at int64, by string) {
	if _, err := s.db.Exec(`UPDATE site_recovery SET used_at=?, used_by=? WHERE site_id=?`, at, by, siteID); err == nil {
		s.changed("sites")
	}
}
