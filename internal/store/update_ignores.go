package store

import "time"

// UpdateIgnore takes the updates of one plugin or theme out of "all updates" and of automatic
// runs: on one site or on all (SiteID empty), one version or every version (Version empty).
type UpdateIgnore struct {
	ID        int64  `json:"id"`
	SiteID    string `json:"site_id"`
	Kind      string `json:"kind"`
	Slug      string `json:"slug"`
	Version   string `json:"version"`
	Note      string `json:"note"`
	CreatedBy string `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
}

// AddUpdateIgnore stores a rule; one that exists already keeps its place and takes the new note.
func (s *Store) AddUpdateIgnore(u UpdateIgnore) error {
	_, err := s.db.Exec(`INSERT INTO update_ignores(site_id,kind,slug,version,note,created_by,created_at) VALUES(?,?,?,?,?,?,?)
		ON CONFLICT(site_id,kind,slug,version) DO UPDATE SET note=excluded.note`, u.SiteID, u.Kind, u.Slug, u.Version, u.Note, u.CreatedBy, time.Now().Unix())
	if err == nil {
		s.changed("sites")
	}
	return err
}

// UpdateIgnores lists all rules, newest first.
func (s *Store) UpdateIgnores() ([]UpdateIgnore, error) {
	rows, err := s.db.Query(`SELECT id,site_id,kind,slug,version,note,created_by,created_at FROM update_ignores ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UpdateIgnore{}
	for rows.Next() {
		var u UpdateIgnore
		if err := rows.Scan(&u.ID, &u.SiteID, &u.Kind, &u.Slug, &u.Version, &u.Note, &u.CreatedBy, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// DeleteUpdateIgnore removes one rule.
func (s *Store) DeleteUpdateIgnore(id int64) error {
	_, err := s.db.Exec(`DELETE FROM update_ignores WHERE id=?`, id)
	if err == nil {
		s.changed("sites")
	}
	return err
}
