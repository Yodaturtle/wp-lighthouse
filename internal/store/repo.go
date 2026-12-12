package store

import (
	"database/sql"
)

// Category groups repository plugins.
type Category struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Categories lists all categories.
func (s *Store) Categories() ([]Category, error) {
	return queryAll(s.db, func(r *sql.Rows) (Category, error) {
		var c Category
		err := r.Scan(&c.ID, &c.Name)
		return c, err
	}, `SELECT id, name FROM categories ORDER BY name COLLATE NOCASE`)
}

// EnsureCategory returns the id of the category with the given name, creating it when needed.
func (s *Store) EnsureCategory(name string) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT id FROM categories WHERE name=? COLLATE NOCASE`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	res, err := s.db.Exec(`INSERT INTO categories(name) VALUES(?)`, name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteCategory removes a category; its plugins become uncategorised.
func (s *Store) DeleteCategory(id int64) error {
	_, err := s.db.Exec(`DELETE FROM categories WHERE id=?`, id)
	return err
}

// Plugin is an entry of the repository.
type Plugin struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	Author        string `json:"author"`
	CategoryID    *int64 `json:"category_id"`
	CategoryName  string `json:"category_name"`
	Tags          string `json:"tags"`
	Notes         string `json:"notes"`
	CreatedAt     int64  `json:"created_at"`
	VersionCount  int    `json:"version_count"`
	LatestVersion string `json:"latest_version"`
	LatestStable  string `json:"latest_stable"`
	LastUploadAt  int64  `json:"last_upload_at"`
	InstallCount  int    `json:"install_count"`
	// RemoteID: 0 for a plugin of the own repository, otherwise the coupled instance whose
	// repository it comes from. Such a plugin is maintained there and only used here.
	RemoteID   int64  `json:"remote_id"`
	RemoteName string `json:"remote_name"`
	// ReceivedFrom names the coupling access over which another instance last handed over a
	// version of this plugin; the plugin belongs to this repository all the same.
	ReceivedFrom string `json:"received_from"`
	// ArchivedAt: when the plugin was put into the archive; 0 for a plugin in use. An archived
	// plugin is kept with its versions and documents but no longer handed to any site.
	ArchivedAt int64  `json:"archived_at"`
	ArchivedBy string `json:"archived_by"`
	// SuccessorID: the plugin that takes the place of this one; 0 when there is none. Slug
	// and name of the successor come with it for display.
	SuccessorID   int64  `json:"successor_id"`
	SuccessorAt   int64  `json:"successor_at"`
	SuccessorBy   string `json:"successor_by"`
	SuccessorSlug string `json:"successor_slug"`
	SuccessorName string `json:"successor_name"`
	// Replaces lists the plugins whose place this one takes; filled by the caller.
	Replaces []PluginRef `json:"replaces,omitempty"`
	// Kind is KindPlugin or KindTheme. Plugins and themes share the repository; a slug is one or the other.
	Kind string `json:"kind"`
}

// Kinds of packages in the repository.
const (
	KindPlugin = "plugin"
	KindTheme  = "theme"
)

// PluginRef names a plugin of the repository.
type PluginRef struct {
	ID   int64  `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

const pluginCols = `p.id, p.slug, p.name, p.description, p.author, p.category_id, COALESCE(c.name,''), p.tags, p.notes, p.created_at,
 (SELECT COUNT(*) FROM plugin_versions v WHERE v.plugin_id=p.id),
 COALESCE((SELECT MAX(uploaded_at) FROM plugin_versions v WHERE v.plugin_id=p.id),0),
 CASE WHEN p.kind='theme' THEN (SELECT COUNT(*) FROM site_themes st WHERE st.slug=p.slug) ELSE (SELECT COUNT(*) FROM site_plugins sp WHERE sp.slug=p.slug) END, p.remote_id, COALESCE((SELECT r.name FROM remote_instances r WHERE r.id=p.remote_id),''), p.received_from, p.archived_at, p.archived_by,
 p.successor_id, p.successor_at, p.successor_by, COALESCE((SELECT n.slug FROM plugins n WHERE n.id=p.successor_id),''), COALESCE((SELECT n.name FROM plugins n WHERE n.id=p.successor_id),''), p.kind`

func scanPlugin(r *sql.Rows) (Plugin, error) {
	var p Plugin
	err := r.Scan(&p.ID, &p.Slug, &p.Name, &p.Description, &p.Author, &p.CategoryID, &p.CategoryName, &p.Tags, &p.Notes, &p.CreatedAt,
		&p.VersionCount, &p.LastUploadAt, &p.InstallCount, &p.RemoteID, &p.RemoteName, &p.ReceivedFrom, &p.ArchivedAt, &p.ArchivedBy,
		&p.SuccessorID, &p.SuccessorAt, &p.SuccessorBy, &p.SuccessorSlug, &p.SuccessorName, &p.Kind)
	return p, err
}

// Plugins lists all repository plugins. Latest versions are filled by the caller,
// because version ordering follows WordPress rules rather than SQL ordering.
func (s *Store) Plugins() ([]Plugin, error) {
	return queryAll(s.db, scanPlugin, `SELECT `+pluginCols+` FROM plugins p LEFT JOIN categories c ON c.id=p.category_id ORDER BY p.name COLLATE NOCASE`)
}

// Plugin loads a repository plugin by id.
func (s *Store) Plugin(id int64) (Plugin, error) {
	return one(queryAll(s.db, scanPlugin, `SELECT `+pluginCols+` FROM plugins p LEFT JOIN categories c ON c.id=p.category_id WHERE p.id=?`, id))
}

// PluginBySlug loads a repository plugin by slug.
func (s *Store) PluginBySlug(slug string) (Plugin, error) {
	return one(queryAll(s.db, scanPlugin, `SELECT `+pluginCols+` FROM plugins p LEFT JOIN categories c ON c.id=p.category_id WHERE p.slug=?`, slug))
}

// CreatePlugin inserts a repository plugin.
func (s *Store) CreatePlugin(slug, name, description, author, kind string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO plugins(slug,name,description,author,created_at,kind) VALUES(?,?,?,?,?,?)`, slug, name, description, author, now(), kindOf(kind))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdatePluginHeader refreshes the descriptive fields from the newest upload.
func (s *Store) UpdatePluginHeader(id int64, name, description, author string) error {
	_, err := s.db.Exec(`UPDATE plugins SET name=?, description=?, author=? WHERE id=?`, name, description, author, id)
	return err
}

// UpdatePluginMeta changes the organisational fields of a plugin.
func (s *Store) UpdatePluginMeta(id int64, categoryID *int64, tags, notes string) error {
	_, err := s.db.Exec(`UPDATE plugins SET category_id=?, tags=?, notes=? WHERE id=?`, categoryID, tags, notes, id)
	return err
}

// SetPluginArchived puts a plugin into the archive or, with at 0, takes it out again.
func (s *Store) SetPluginArchived(id, at int64, by string) error {
	_, err := s.db.Exec(`UPDATE plugins SET archived_at=?, archived_by=? WHERE id=?`, at, by, id)
	if err == nil {
		s.changed("plugins")
	}
	return err
}

// PluginPredecessors lists the plugins whose place the given one takes.
func (s *Store) PluginPredecessors(id int64) ([]PluginRef, error) {
	return queryAll(s.db, func(r *sql.Rows) (PluginRef, error) {
		var p PluginRef
		return p, r.Scan(&p.ID, &p.Slug, &p.Name)
	}, `SELECT id, slug, name FROM plugins WHERE successor_id=? ORDER BY name COLLATE NOCASE`, id)
}

// SetPluginSuccessor names the plugin that takes the place of another or, with successor 0,
// takes the note back.
func (s *Store) SetPluginSuccessor(id, successor, at int64, by string) error {
	_, err := s.db.Exec(`UPDATE plugins SET successor_id=?, successor_at=?, successor_by=? WHERE id=?`, successor, at, by, id)
	if err == nil {
		s.changed("plugins")
	}
	return err
}

// RemotePlugins lists the plugins taken from the repository of one coupled instance.
func (s *Store) RemotePlugins(remoteID int64) ([]Plugin, error) {
	return queryAll(s.db, scanPlugin, `SELECT `+pluginCols+` FROM plugins p LEFT JOIN categories c ON c.id=p.category_id WHERE p.remote_id=? ORDER BY p.slug`, remoteID)
}

// CreateRemotePlugin inserts a plugin that lives in the repository of a coupled instance.
func (s *Store) CreateRemotePlugin(remoteID int64, slug, name, description, author, kind string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO plugins(slug,name,description,author,created_at,remote_id,kind) VALUES(?,?,?,?,?,?,?)`, slug, name, description, author, now(), remoteID, kindOf(kind))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SaveRemoteVersion creates or refreshes a version from the repository of a coupled instance.
// The release state and the times are those of the other instance.
func (s *Store) SaveRemoteVersion(id int64, v PluginVersion) error {
	if id == 0 {
		_, err := s.db.Exec(`INSERT INTO plugin_versions(plugin_id,version,filename,sha256,size,signature,requires_wp,requires_php,changelog,stage,uploaded_by,uploaded_at,released_by,released_at,name,remote_version_id)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			v.PluginID, v.Version, v.Filename, v.SHA256, v.Size, v.Signature, v.RequiresWP, v.RequiresPHP, v.Changelog, v.Stage, v.UploadedBy, v.UploadedAt, v.ReleasedBy, v.ReleasedAt, v.Name, v.RemoteVersionID)
		return err
	}
	_, err := s.db.Exec(`UPDATE plugin_versions SET filename=?, sha256=?, size=?, signature=?, requires_wp=?, requires_php=?, changelog=?, stage=?, uploaded_by=?, uploaded_at=?, released_by=?, released_at=?, name=?, remote_version_id=? WHERE id=?`,
		v.Filename, v.SHA256, v.Size, v.Signature, v.RequiresWP, v.RequiresPHP, v.Changelog, v.Stage, v.UploadedBy, v.UploadedAt, v.ReleasedBy, v.ReleasedAt, v.Name, v.RemoteVersionID, id)
	return err
}

// DeletePlugin removes a plugin with all its versions.
func (s *Store) DeletePlugin(id int64) error {
	s.db.Exec(`DELETE FROM remote_push_plugins WHERE plugin_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM plugins WHERE id=?`, id)
	if err == nil {
		// A plugin that is gone is nobody's successor any more.
		s.db.Exec(`UPDATE plugins SET successor_id=0, successor_at=0, successor_by='' WHERE successor_id=?`, id)
	}
	return err
}

// PluginVersion is one uploaded package of a repository plugin.
type PluginVersion struct {
	ID          int64  `json:"id"`
	PluginID    int64  `json:"plugin_id"`
	Slug        string `json:"slug"`
	Version     string `json:"version"`
	Filename    string `json:"filename"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Signature   string `json:"-"`
	RequiresWP  string `json:"requires_wp"`
	RequiresPHP string `json:"requires_php"`
	Changelog   string `json:"changelog"`
	Name        string `json:"name"`
	Stage       string `json:"stage"`
	UploadedBy  string `json:"uploaded_by"`
	UploadedAt  int64  `json:"uploaded_at"`
	ReleasedBy  string `json:"released_by"`
	ReleasedAt  int64  `json:"released_at"`
	// WithdrawnAt: when the release of the version was taken back; 0 for a version that is
	// released or never was. Such a version is on the test channel again but cannot be replaced.
	WithdrawnAt int64  `json:"withdrawn_at"`
	WithdrawnBy string `json:"withdrawn_by"`
	// Kind is the kind of the package, taken from its plugin.
	Kind string `json:"kind"`
	// RemoteID and RemoteVersionID: for a version from the repository of a coupled instance,
	// that instance and the id of the version there. The package is fetched when it is first needed.
	RemoteID        int64 `json:"remote_id"`
	RemoteVersionID int64 `json:"-"`
}

const versionCols = `v.id, v.plugin_id, p.slug, v.version, v.filename, v.sha256, v.size, v.signature, v.requires_wp, v.requires_php, v.changelog, v.stage, v.uploaded_by, v.uploaded_at, v.released_by, v.released_at, v.name, p.remote_id, v.remote_version_id, v.withdrawn_at, v.withdrawn_by, p.kind`

func scanVersion(r *sql.Rows) (PluginVersion, error) {
	var v PluginVersion
	err := r.Scan(&v.ID, &v.PluginID, &v.Slug, &v.Version, &v.Filename, &v.SHA256, &v.Size, &v.Signature, &v.RequiresWP, &v.RequiresPHP,
		&v.Changelog, &v.Stage, &v.UploadedBy, &v.UploadedAt, &v.ReleasedBy, &v.ReleasedAt, &v.Name, &v.RemoteID, &v.RemoteVersionID, &v.WithdrawnAt, &v.WithdrawnBy, &v.Kind)
	return v, err
}

// Versions lists the versions of one plugin (unordered; the caller sorts by version).
func (s *Store) Versions(pluginID int64) ([]PluginVersion, error) {
	return queryAll(s.db, scanVersion, `SELECT `+versionCols+` FROM plugin_versions v JOIN plugins p ON p.id=v.plugin_id WHERE v.plugin_id=?`, pluginID)
}

// AllVersions lists every version in the repository.
func (s *Store) AllVersions() ([]PluginVersion, error) {
	return queryAll(s.db, scanVersion, `SELECT `+versionCols+` FROM plugin_versions v JOIN plugins p ON p.id=v.plugin_id`)
}

// Version loads one version.
func (s *Store) Version(id int64) (PluginVersion, error) {
	return one(queryAll(s.db, scanVersion, `SELECT `+versionCols+` FROM plugin_versions v JOIN plugins p ON p.id=v.plugin_id WHERE v.id=?`, id))
}

// VersionOf returns the version of a plugin of the own repository by slug and version number.
func (s *Store) VersionOf(slug, version string) (PluginVersion, error) {
	return one(queryAll(s.db, scanVersion, `SELECT `+versionCols+` FROM plugin_versions v JOIN plugins p ON p.id=v.plugin_id WHERE p.slug=? AND v.version=? AND p.remote_id=0`, slug, version))
}

// CreateVersion inserts a version.
func (s *Store) CreateVersion(v PluginVersion) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO plugin_versions(plugin_id,version,filename,sha256,size,signature,requires_wp,requires_php,changelog,stage,uploaded_by,uploaded_at,name)
		VALUES(?,?,?,?,?,?,?,?,?,'test',?,?,?)`,
		v.PluginID, v.Version, v.Filename, v.SHA256, v.Size, v.Signature, v.RequiresWP, v.RequiresPHP, v.Changelog, v.UploadedBy, now(), v.Name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ReplaceVersionFile swaps the package of a version that has not been released yet.
func (s *Store) ReplaceVersionFile(id int64, v PluginVersion) error {
	_, err := s.db.Exec(`UPDATE plugin_versions SET sha256=?, size=?, signature=?, requires_wp=?, requires_php=?, changelog=?, uploaded_by=?, uploaded_at=?, name=? WHERE id=? AND stage='test'`,
		v.SHA256, v.Size, v.Signature, v.RequiresWP, v.RequiresPHP, v.Changelog, v.UploadedBy, now(), v.Name, id)
	return err
}

// SetVersionSignature stores a new signature for a package.
func (s *Store) SetVersionSignature(id int64, signature string) error {
	_, err := s.db.Exec(`UPDATE plugin_versions SET signature=? WHERE id=?`, signature, id)
	return err
}

// ReleaseVersion marks a version as stable.
func (s *Store) ReleaseVersion(id int64, by string) error {
	_, err := s.db.Exec(`UPDATE plugin_versions SET stage='stable', released_by=?, released_at=?, withdrawn_at=0, withdrawn_by='' WHERE id=? AND stage='test'`, by, now(), id)
	return err
}

// WithdrawVersion takes the release of a version back: it is on the test channel again.
func (s *Store) WithdrawVersion(id int64, by string) error {
	_, err := s.db.Exec(`UPDATE plugin_versions SET stage='test', withdrawn_by=?, withdrawn_at=? WHERE id=? AND stage='stable'`, by, now(), id)
	return err
}

// DeleteVersion removes a version.
func (s *Store) DeleteVersion(id int64) error {
	s.db.Exec(`DELETE FROM remote_pushed WHERE version_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM plugin_versions WHERE id=?`, id)
	return err
}

// CreateDownloadToken stores the hash of a download token bound to a site and a version.
func (s *Store) CreateDownloadToken(tokenHash, siteID string, versionID, expiresAt int64) error {
	_, err := s.db.Exec(`INSERT INTO download_tokens(token_hash, site_id, version_id, expires_at) VALUES(?,?,?,?)`, tokenHash, siteID, versionID, expiresAt)
	return err
}

// UseDownloadToken validates a token and counts its use. A token works a few times
// within its lifetime because WordPress may retry a download.
func (s *Store) UseDownloadToken(tokenHash string) (versionID int64, siteID string, ok bool) {
	err := s.tx(func(tx *sql.Tx) error {
		var uses int
		var exp int64
		if err := tx.QueryRow(`SELECT site_id, version_id, expires_at, uses FROM download_tokens WHERE token_hash=?`, tokenHash).Scan(&siteID, &versionID, &exp, &uses); err != nil {
			return err
		}
		if exp < now() || uses >= 3 {
			return ErrNotFound
		}
		_, err := tx.Exec(`UPDATE download_tokens SET uses=uses+1 WHERE token_hash=?`, tokenHash)
		return err
	})
	return versionID, siteID, err == nil
}

// SetPluginReceivedFrom notes over which coupling access another instance handed a plugin over.
func (s *Store) SetPluginReceivedFrom(id int64, from string) error {
	_, err := s.db.Exec(`UPDATE plugins SET received_from=? WHERE id=?`, from, id)
	return err
}

// kindOf turns an unknown or empty kind into a plugin, which is what every older entry is.
func kindOf(kind string) string {
	if kind == KindTheme {
		return KindTheme
	}
	return KindPlugin
}
