package store

import "database/sql"

// Storage is a place outside this instance where backups lie. GroupID 0 marks a central
// storage, any other one belongs to that site group. Config holds the settings as JSON without
// secrets, Secret the secrets, sealed with the key of the instance.
type Storage struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	GroupID    int64  `json:"group_id"`
	Config     string `json:"-"`
	Secret     string `json:"-"`
	Repository bool   `json:"repository"`
	CheckedAt  int64  `json:"checked_at"`
	CheckError string `json:"check_error"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  int64  `json:"created_at"`
	// Pools: how many pools lie on the storage.
	Pools int `json:"pools"`
}

const storageCols = `id, name, kind, group_id, config, secret, repository, checked_at, check_error, created_by, created_at,
 (SELECT COUNT(*) FROM backup_pools p WHERE p.storage_id=storages.id)`

func scanStorage(r *sql.Rows) (Storage, error) {
	var st Storage
	err := r.Scan(&st.ID, &st.Name, &st.Kind, &st.GroupID, &st.Config, &st.Secret, &st.Repository, &st.CheckedAt, &st.CheckError, &st.CreatedBy, &st.CreatedAt, &st.Pools)
	return st, err
}

// Storages lists all storages by name.
func (s *Store) Storages() ([]Storage, error) {
	return queryAll(s.db, scanStorage, `SELECT `+storageCols+` FROM storages ORDER BY name COLLATE NOCASE`)
}

// Storage loads one storage.
func (s *Store) Storage(id string) (Storage, error) {
	return one(queryAll(s.db, scanStorage, `SELECT `+storageCols+` FROM storages WHERE id=?`, id))
}

// CreateStorage stores a new storage.
func (s *Store) CreateStorage(st Storage) error {
	_, err := s.db.Exec(`INSERT INTO storages(id, name, kind, group_id, config, secret, created_by, created_at) VALUES(?,?,?,?,?,?,?,?)`,
		st.ID, st.Name, st.Kind, st.GroupID, st.Config, st.Secret, st.CreatedBy, now())
	if err == nil {
		s.changed("storages")
	}
	return err
}

// UpdateStorage changes name, settings and secrets of a storage; the result of its last test is forgotten.
func (s *Store) UpdateStorage(st Storage) error {
	_, err := s.db.Exec(`UPDATE storages SET name=?, config=?, secret=?, checked_at=0, check_error='' WHERE id=?`, st.Name, st.Config, st.Secret, st.ID)
	if err == nil {
		s.changed("storages")
	}
	return err
}

// SetStorageSecret replaces the sealed secrets of a storage, as when a token was renewed.
func (s *Store) SetStorageSecret(id, secret string) error {
	_, err := s.db.Exec(`UPDATE storages SET secret=? WHERE id=?`, secret, id)
	return err
}

// SetStorageCheck notes the result of the last test of a storage.
func (s *Store) SetStorageCheck(id, problem string) {
	if _, err := s.db.Exec(`UPDATE storages SET checked_at=?, check_error=? WHERE id=?`, now(), problem, id); err == nil {
		s.changed("storages")
	}
}

// SetRepositoryStorage makes a central storage the one that keeps a copy of the repository; empty: none.
func (s *Store) SetRepositoryStorage(id string) error {
	err := s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE storages SET repository=0 WHERE repository=1`); err != nil {
			return err
		}
		if id == "" {
			return nil
		}
		_, err := tx.Exec(`UPDATE storages SET repository=1 WHERE id=? AND group_id=0`, id)
		return err
	})
	if err == nil {
		s.changed("storages")
	}
	return err
}

// RepositoryStorage gives the storage that keeps a copy of the repository.
func (s *Store) RepositoryStorage() (Storage, bool) {
	st, err := one(queryAll(s.db, scanStorage, `SELECT `+storageCols+` FROM storages WHERE repository=1 AND group_id=0`))
	return st, err == nil
}

// StorageUse tells what refers to a storage: groups and sites that send their backups there.
func (s *Store) StorageUse(id string) (groups, sites int) {
	s.db.QueryRow(`SELECT COUNT(*) FROM site_groups WHERE backup_storage=?`, id).Scan(&groups)
	s.db.QueryRow(`SELECT COUNT(*) FROM site_backup_settings WHERE storage=?`, id).Scan(&sites)
	return
}

// DeleteStorage removes a storage.
func (s *Store) DeleteStorage(id string) error {
	_, err := s.db.Exec(`DELETE FROM storages WHERE id=?`, id)
	if err == nil {
		s.changed("storages")
	}
	return err
}

// GroupStorages counts the storages of a group.
func (s *Store) GroupStorages(groupID int64) int {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM storages WHERE group_id=?`, groupID).Scan(&n)
	return n
}

// SetGroupBackupStorage sets the storage the backups of a group go to.
func (s *Store) SetGroupBackupStorage(groupID int64, storageID string) error {
	_, err := s.db.Exec(`UPDATE site_groups SET backup_storage=? WHERE id=?`, storageID, groupID)
	if err == nil {
		s.changed("sites")
	}
	return err
}
