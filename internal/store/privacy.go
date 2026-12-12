package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
)

// PrivacyReport is the privacy report of a plugin of a site, as Lighthouse read it last.
// Structure names the report structure ("privacy-report/1"); Content then holds the report as
// JSON. Without a structure Content holds the laid out sections of the privacy tab the plugin
// shows in its settings. Problems says what did not fit the structure.
type PrivacyReport struct {
	SiteID    string `json:"site_id"`
	Slug      string `json:"slug"`
	Title     string `json:"title"`
	Version   string `json:"version"`
	Content   string `json:"-"`
	Structure string `json:"structure"`
	Problems  string `json:"problems"`
	Hash      string `json:"hash"`
	// HashOf is what counts as the content when a change is looked for; empty means Content.
	// A structured report names the moment it was built, which is no change of the report.
	HashOf    string `json:"-"`
	FetchedAt int64  `json:"fetched_at"`
	ChangedAt int64  `json:"changed_at"`
}

// PrivacyFetch is the last attempt to read the privacy reports of a site.
type PrivacyFetch struct {
	TriedAt int64  `json:"tried_at"`
	OKAt    int64  `json:"ok_at"`
	Error   string `json:"error"`
}

// SavePrivacyReports replaces the stored privacy reports of a site with those just read. A
// report whose content did not change keeps the moment it last changed.
func (s *Store) SavePrivacyReports(siteID string, reports []PrivacyReport) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	at := now()
	old := map[string][2]any{}
	rows, err := tx.Query(`SELECT slug, hash, changed_at FROM site_privacy WHERE site_id=?`, siteID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var slug, hash string
		var changed int64
		if err := rows.Scan(&slug, &hash, &changed); err != nil {
			rows.Close()
			return err
		}
		old[slug] = [2]any{hash, changed}
	}
	rows.Close()
	if _, err := tx.Exec(`DELETE FROM site_privacy WHERE site_id=?`, siteID); err != nil {
		return err
	}
	for _, r := range reports {
		sum := sha256.Sum256([]byte(r.Title + "\x00" + r.Version + "\x00" + r.Structure + "\x00" + r.HashOf))
		if r.HashOf == "" {
			sum = sha256.Sum256([]byte(r.Title + "\x00" + r.Version + "\x00" + r.Structure + "\x00" + r.Content))
		}
		hash := hex.EncodeToString(sum[:])
		changed := at
		if o, ok := old[r.Slug]; ok && o[0].(string) == hash {
			changed = o[1].(int64)
		}
		if _, err := tx.Exec(`INSERT INTO site_privacy(site_id, slug, title, version, content, hash, fetched_at, changed_at, structure, problems) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			siteID, r.Slug, r.Title, r.Version, r.Content, hash, at, changed, r.Structure, r.Problems); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO site_privacy_fetch(site_id, tried_at, ok_at, error) VALUES(?,?,?, '')
		ON CONFLICT(site_id) DO UPDATE SET tried_at=excluded.tried_at, ok_at=excluded.ok_at, error=''`, siteID, at, at); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed("privacy")
	return nil
}

// SetPrivacyFetchError notes a failed attempt; the reports read before stay.
func (s *Store) SetPrivacyFetchError(siteID, message string) {
	if _, err := s.db.Exec(`INSERT INTO site_privacy_fetch(site_id, tried_at, error) VALUES(?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET tried_at=excluded.tried_at, error=excluded.error`, siteID, now(), message); err == nil {
		s.changed("privacy")
	}
}

// PrivacyReports lists all stored privacy reports without their content.
func (s *Store) PrivacyReports() ([]PrivacyReport, error) {
	return queryAll(s.db, func(r *sql.Rows) (PrivacyReport, error) {
		var p PrivacyReport
		return p, r.Scan(&p.SiteID, &p.Slug, &p.Title, &p.Version, &p.Hash, &p.FetchedAt, &p.ChangedAt, &p.Structure, &p.Problems)
	}, `SELECT site_id, slug, title, version, hash, fetched_at, changed_at, structure, problems FROM site_privacy ORDER BY site_id, title`)
}

// PrivacyReport returns one stored privacy report with its content.
func (s *Store) PrivacyReport(siteID, slug string) (PrivacyReport, bool) {
	var p PrivacyReport
	err := s.db.QueryRow(`SELECT site_id, slug, title, version, content, hash, fetched_at, changed_at, structure, problems FROM site_privacy WHERE site_id=? AND slug=?`, siteID, slug).
		Scan(&p.SiteID, &p.Slug, &p.Title, &p.Version, &p.Content, &p.Hash, &p.FetchedAt, &p.ChangedAt, &p.Structure, &p.Problems)
	return p, err == nil
}

// PrivacyFetches returns the last attempt per site.
func (s *Store) PrivacyFetches() (map[string]PrivacyFetch, error) {
	rows, err := s.db.Query(`SELECT site_id, tried_at, ok_at, error FROM site_privacy_fetch`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PrivacyFetch{}
	for rows.Next() {
		var id string
		var f PrivacyFetch
		if err := rows.Scan(&id, &f.TriedAt, &f.OKAt, &f.Error); err != nil {
			return nil, err
		}
		out[id] = f
	}
	return out, rows.Err()
}
