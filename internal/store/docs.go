package store

import "database/sql"

// PluginDoc is a document attached to a repository plugin.
type PluginDoc struct {
	ID         int64  `json:"id"`
	PluginID   int64  `json:"plugin_id"`
	Filename   string `json:"filename"`
	Stored     string `json:"-"`
	Size       int64  `json:"size"`
	UploadedBy string `json:"uploaded_by"`
	UploadedAt int64  `json:"uploaded_at"`
}

const docCols = `id, plugin_id, filename, stored, size, uploaded_by, uploaded_at`

func scanDoc(r *sql.Rows) (PluginDoc, error) {
	var d PluginDoc
	err := r.Scan(&d.ID, &d.PluginID, &d.Filename, &d.Stored, &d.Size, &d.UploadedBy, &d.UploadedAt)
	return d, err
}

// PluginDocs lists the documents of a plugin, newest first.
func (s *Store) PluginDocs(pluginID int64) ([]PluginDoc, error) {
	return queryAll(s.db, scanDoc, `SELECT `+docCols+` FROM plugin_docs WHERE plugin_id=? ORDER BY uploaded_at DESC, id DESC`, pluginID)
}

// AllPluginDocs lists the documents of all plugins, newest first.
func (s *Store) AllPluginDocs() ([]PluginDoc, error) {
	return queryAll(s.db, scanDoc, `SELECT `+docCols+` FROM plugin_docs ORDER BY uploaded_at DESC, id DESC`)
}

// PluginDoc loads one document.
func (s *Store) PluginDoc(id int64) (PluginDoc, error) {
	return one(queryAll(s.db, scanDoc, `SELECT `+docCols+` FROM plugin_docs WHERE id=?`, id))
}

// CreatePluginDoc stores the record of an uploaded document.
func (s *Store) CreatePluginDoc(d PluginDoc) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO plugin_docs(plugin_id, filename, stored, size, uploaded_by, uploaded_at) VALUES(?,?,?,?,?,?)`,
		d.PluginID, d.Filename, d.Stored, d.Size, d.UploadedBy, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeletePluginDoc removes the record of a document.
func (s *Store) DeletePluginDoc(id int64) error {
	_, err := s.db.Exec(`DELETE FROM plugin_docs WHERE id=?`, id)
	return err
}
