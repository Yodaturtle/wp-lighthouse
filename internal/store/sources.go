package store

import "database/sql"

// PluginSource is the address a plugin of the repository is fetched from, with what is known
// about the file there.
type PluginSource struct {
	PluginID int64  `json:"plugin_id"`
	URL      string `json:"url"`
	// Auto: the address is looked at regularly; otherwise only on request.
	Auto bool `json:"auto"`
	// LimitMB bounds what a regular look loads when the server does not say whether the file changed.
	LimitMB int `json:"limit_mb"`
	// ETag, Modified and Size are what the server said about the file when it was last loaded.
	ETag     string `json:"-"`
	Modified string `json:"-"`
	Size     int64  `json:"size"`
	SHA256   string `json:"-"`
	// CheckedAt: the last look; FetchedAt: the last time the file was loaded.
	CheckedAt int64 `json:"checked_at"`
	FetchedAt int64 `json:"fetched_at"`
	// State: "" in order, "check" a regular look could not tell and left the file alone,
	// "failed" the last look did not succeed.
	State     string `json:"state"`
	Message   string `json:"message"`
	CreatedAt int64  `json:"created_at"`
	CreatedBy string `json:"created_by"`
}

const sourceCols = `plugin_id, url, auto, limit_mb, etag, modified, size, sha256, checked_at, fetched_at, state, message, created_at, created_by`

func scanSource(r *sql.Rows) (PluginSource, error) {
	var p PluginSource
	err := r.Scan(&p.PluginID, &p.URL, &p.Auto, &p.LimitMB, &p.ETag, &p.Modified, &p.Size, &p.SHA256, &p.CheckedAt, &p.FetchedAt, &p.State, &p.Message, &p.CreatedAt, &p.CreatedBy)
	return p, err
}

// PluginSource returns the source of a plugin; ErrNotFound when it has none.
func (s *Store) PluginSource(pluginID int64) (PluginSource, error) {
	return one(queryAll(s.db, scanSource, `SELECT `+sourceCols+` FROM plugin_sources WHERE plugin_id=?`, pluginID))
}

// AutoSources lists the sources that are looked at regularly.
func (s *Store) AutoSources() ([]PluginSource, error) {
	return queryAll(s.db, scanSource, `SELECT `+sourceCols+` FROM plugin_sources WHERE auto=1 ORDER BY checked_at`)
}

// SourceURLs returns the address of every plugin that has a source.
func (s *Store) SourceURLs() (map[int64]string, error) {
	rows, err := s.db.Query(`SELECT plugin_id, url FROM plugin_sources`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var url string
		if err := rows.Scan(&id, &url); err != nil {
			return nil, err
		}
		out[id] = url
	}
	return out, rows.Err()
}

// SaveSource stores the source of a plugin with everything known about it.
func (s *Store) SaveSource(p PluginSource) error {
	if p.CreatedAt == 0 {
		p.CreatedAt = now()
	}
	_, err := s.db.Exec(`INSERT INTO plugin_sources(`+sourceCols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(plugin_id) DO UPDATE SET url=excluded.url, auto=excluded.auto, limit_mb=excluded.limit_mb, etag=excluded.etag, modified=excluded.modified,
		size=excluded.size, sha256=excluded.sha256, checked_at=excluded.checked_at, fetched_at=excluded.fetched_at, state=excluded.state, message=excluded.message`,
		p.PluginID, p.URL, p.Auto, p.LimitMB, p.ETag, p.Modified, p.Size, p.SHA256, p.CheckedAt, p.FetchedAt, p.State, p.Message, p.CreatedAt, p.CreatedBy)
	return err
}

// DeleteSource detaches a plugin from its address. Its versions stay in the repository.
func (s *Store) DeleteSource(pluginID int64) error {
	_, err := s.db.Exec(`DELETE FROM plugin_sources WHERE plugin_id=?`, pluginID)
	return err
}
