package store

import "database/sql"

// BundleItem is one plugin of a bundle: where it comes from ("repo" or "wporg"), its slug and,
// when the bundle pins it, the version.
type BundleItem struct {
	Source  string `json:"source"`
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Bundle is a named set of plugins that go to a site together.
type Bundle struct {
	ID        int64        `json:"id"`
	Name      string       `json:"name"`
	Note      string       `json:"note"`
	Items     []BundleItem `json:"items"`
	CreatedAt int64        `json:"created_at"`
	CreatedBy string       `json:"created_by"`
	UpdatedAt int64        `json:"updated_at"`
	UpdatedBy string       `json:"updated_by"`
}

func scanBundle(r *sql.Rows) (Bundle, error) {
	var b Bundle
	err := r.Scan(&b.ID, &b.Name, &b.Note, &b.CreatedAt, &b.CreatedBy, &b.UpdatedAt, &b.UpdatedBy)
	return b, err
}

// withBundleItems fills the plugins of the given bundles with one query.
func (s *Store) withBundleItems(list []Bundle) error {
	at := map[int64]int{}
	for i := range list {
		list[i].Items = []BundleItem{}
		at[list[i].ID] = i
	}
	if len(list) == 0 {
		return nil
	}
	rows, err := s.db.Query(`SELECT bundle_id, source, slug, name, version FROM bundle_items ORDER BY bundle_id, position`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var it BundleItem
		if err := rows.Scan(&id, &it.Source, &it.Slug, &it.Name, &it.Version); err != nil {
			return err
		}
		if i, ok := at[id]; ok {
			list[i].Items = append(list[i].Items, it)
		}
	}
	return rows.Err()
}

// Bundles lists all bundles by name, each with its plugins.
func (s *Store) Bundles() ([]Bundle, error) {
	list, err := queryAll(s.db, scanBundle, `SELECT id, name, note, created_at, created_by, updated_at, updated_by FROM bundles ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	return list, s.withBundleItems(list)
}

// Bundle returns one bundle with its plugins.
func (s *Store) Bundle(id int64) (Bundle, error) {
	list, err := queryAll(s.db, scanBundle, `SELECT id, name, note, created_at, created_by, updated_at, updated_by FROM bundles WHERE id=?`, id)
	if err != nil {
		return Bundle{}, err
	}
	if len(list) == 0 {
		return Bundle{}, ErrNotFound
	}
	return list[0], s.withBundleItems(list)
}

// SaveBundle creates the bundle (ID 0) or replaces its name, note and plugins. A name that
// another bundle has returns ErrConflict.
func (s *Store) SaveBundle(b Bundle, actor string) (int64, error) {
	var taken int64
	if err := s.db.QueryRow(`SELECT COALESCE((SELECT id FROM bundles WHERE name=? COLLATE NOCASE AND id<>?),0)`, b.Name, b.ID).Scan(&taken); err != nil {
		return 0, err
	}
	if taken != 0 {
		return 0, ErrConflict
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	id := b.ID
	if id == 0 {
		res, err := tx.Exec(`INSERT INTO bundles(name, note, created_at, created_by) VALUES(?,?,?,?)`, b.Name, b.Note, now(), actor)
		if err != nil {
			return 0, err
		}
		id, _ = res.LastInsertId()
	} else {
		res, err := tx.Exec(`UPDATE bundles SET name=?, note=?, updated_at=?, updated_by=? WHERE id=?`, b.Name, b.Note, now(), actor, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return 0, ErrNotFound
		}
		if _, err := tx.Exec(`DELETE FROM bundle_items WHERE bundle_id=?`, id); err != nil {
			return 0, err
		}
	}
	for i, it := range b.Items {
		if _, err := tx.Exec(`INSERT INTO bundle_items(bundle_id, position, source, slug, name, version) VALUES(?,?,?,?,?,?)`, id, i, it.Source, it.Slug, it.Name, it.Version); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// DeleteBundle removes a bundle. What it installed stays where it is.
func (s *Store) DeleteBundle(id int64) error {
	res, err := s.db.Exec(`DELETE FROM bundles WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
