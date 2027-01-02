package store

import (
	"database/sql"
	"encoding/json"
)

// AccessToken lets another Lighthouse instance work with the sites of this one.
type AccessToken struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	TokenHash  string  `json:"-"`
	Level      int     `json:"level"`
	Login      bool    `json:"login"`
	GroupIDs   []int64 `json:"group_ids"` // empty: all site groups
	ExpiresAt  int64   `json:"expires_at"`
	CreatedAt  int64   `json:"created_at"`
	CreatedBy  string  `json:"created_by"`
	LastUsedAt int64   `json:"last_used_at"`
	LastUsedIP string  `json:"last_used_ip"`
	// Packages: 0 no packages, 1 packages arrive as test versions, 2 the release of the sending instance counts too.
	Packages int `json:"packages"`
	// Sites: the access shows sites at all (with Level, Login and GroupIDs as its scope).
	Sites bool `json:"sites"`
	// Repo: the access may read the own repository of this instance: list the packages and fetch them.
	Repo bool `json:"repo"`
}

const tokenCols = `id, name, token_hash, level, login, group_ids, expires_at, created_at, created_by, last_used_at, last_used_ip, packages, sites, repo`

func scanToken(r *sql.Rows) (AccessToken, error) {
	var t AccessToken
	var groups string
	err := r.Scan(&t.ID, &t.Name, &t.TokenHash, &t.Level, &t.Login, &groups, &t.ExpiresAt, &t.CreatedAt, &t.CreatedBy, &t.LastUsedAt, &t.LastUsedIP, &t.Packages, &t.Sites, &t.Repo)
	t.GroupIDs = []int64{}
	json.Unmarshal([]byte(groups), &t.GroupIDs)
	return t, err
}

// AccessTokens lists all coupling accesses.
func (s *Store) AccessTokens() ([]AccessToken, error) {
	return queryAll(s.db, scanToken, `SELECT `+tokenCols+` FROM access_tokens ORDER BY name COLLATE NOCASE`)
}

// AccessTokenByHash finds a coupling access by the hash of its token.
func (s *Store) AccessTokenByHash(hash string) (AccessToken, error) {
	return one(queryAll(s.db, scanToken, `SELECT `+tokenCols+` FROM access_tokens WHERE token_hash=?`, hash))
}

// CreateAccessToken stores a new coupling access.
func (s *Store) CreateAccessToken(t AccessToken) (int64, error) {
	groups, _ := json.Marshal(t.GroupIDs)
	res, err := s.db.Exec(`INSERT INTO access_tokens(name, token_hash, level, login, group_ids, expires_at, created_at, created_by, packages, sites, repo) VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		t.Name, t.TokenHash, t.Level, t.Login, string(groups), t.ExpiresAt, now(), t.CreatedBy, t.Packages, t.Sites, t.Repo)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteAccessToken revokes a coupling access.
func (s *Store) DeleteAccessToken(id int64) (string, error) {
	var name string
	if err := s.db.QueryRow(`SELECT name FROM access_tokens WHERE id=?`, id).Scan(&name); err != nil {
		return "", ErrNotFound
	}
	_, err := s.db.Exec(`DELETE FROM access_tokens WHERE id=?`, id)
	return name, err
}

// AccessToken loads one coupling access.
func (s *Store) AccessToken(id int64) (AccessToken, error) {
	return one(queryAll(s.db, scanToken, `SELECT `+tokenCols+` FROM access_tokens WHERE id=?`, id))
}

// SetAccessTokenScope changes what a coupling access covers.
func (s *Store) SetAccessTokenScope(id int64, sites, repo bool, packages int) error {
	_, err := s.db.Exec(`UPDATE access_tokens SET sites=?, repo=?, packages=? WHERE id=?`, sites, repo, packages, id)
	return err
}

// TouchAccessToken records the use of a coupling access, at most once a minute.
func (s *Store) TouchAccessToken(id int64, ip string) {
	s.db.Exec(`UPDATE access_tokens SET last_used_at=?, last_used_ip=? WHERE id=? AND last_used_at<?`, now(), ip, id, now()-60)
}

// RemoteInstance is another Lighthouse instance whose sites are shown here.
type RemoteInstance struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	URL              string `json:"url"`
	Token            string `json:"-"` // encrypted
	GroupID          int64  `json:"group_id"`
	GroupName        string `json:"group_name"`
	RemoteInstanceID string `json:"remote_instance_id"`
	RemoteName       string `json:"remote_name"`
	RemoteVersion    string `json:"remote_version"`
	SyncedAt         int64  `json:"synced_at"`
	LastError        string `json:"last_error"`
	CreatedAt        int64  `json:"created_at"`
	// Packages is what the other instance accepts from here (see AccessToken.Packages).
	Packages  int `json:"packages"`
	SiteCount int `json:"site_count"`
	// UseSites and UseRepo: what this instance wants from the other one. GrantSites and GrantRepo:
	// what the access of the other instance allows. Used is only what both say.
	UseSites   bool `json:"use_sites"`
	UseRepo    bool `json:"use_repo"`
	GrantSites bool `json:"grant_sites"`
	GrantRepo  bool `json:"grant_repo"`
	// RepoNote names packages of the other instance that were not taken over, and why.
	RepoNote    string `json:"repo_note"`
	PluginCount int    `json:"plugin_count"`
	// PushMode: which plugins of the own repository are handed over to the other instance
	// (0 none, 1 all, 2 the ones in PushPluginIDs). PushNote names what did not arrive.
	PushMode      int     `json:"push_mode"`
	PushNote      string  `json:"push_note"`
	PushPluginIDs []int64 `json:"push_plugin_ids"`
	// Skipped names the sites of the other instance that are not listed here, because this
	// instance is connected to them directly.
	Skipped []string `json:"skipped"`
}

const remoteCols = `r.id, r.name, r.url, r.token, r.group_id, g.name, r.remote_instance_id, r.remote_name, r.remote_version, r.synced_at, r.last_error, r.created_at,
 (SELECT COUNT(*) FROM sites s WHERE s.remote_id=r.id), r.packages, r.use_sites, r.use_repo, r.grant_sites, r.grant_repo, r.repo_note,
 (SELECT COUNT(*) FROM plugins p WHERE p.remote_id=r.id), r.push_mode, r.push_note, r.skipped`

func scanRemote(r *sql.Rows) (RemoteInstance, error) {
	var ri RemoteInstance
	var skipped string
	err := r.Scan(&ri.ID, &ri.Name, &ri.URL, &ri.Token, &ri.GroupID, &ri.GroupName, &ri.RemoteInstanceID, &ri.RemoteName, &ri.RemoteVersion, &ri.SyncedAt, &ri.LastError, &ri.CreatedAt, &ri.SiteCount, &ri.Packages, &ri.UseSites, &ri.UseRepo, &ri.GrantSites, &ri.GrantRepo, &ri.RepoNote, &ri.PluginCount, &ri.PushMode, &ri.PushNote, &skipped)
	ri.PushPluginIDs, ri.Skipped = []int64{}, []string{}
	if skipped != "" {
		json.Unmarshal([]byte(skipped), &ri.Skipped)
	}
	return ri, err
}

// RemoteInstances lists the coupled instances.
func (s *Store) RemoteInstances() ([]RemoteInstance, error) {
	return queryAll(s.db, scanRemote, `SELECT `+remoteCols+` FROM remote_instances r JOIN site_groups g ON g.id=r.group_id ORDER BY r.name COLLATE NOCASE`)
}

// RemoteInstance loads one coupled instance.
func (s *Store) RemoteInstance(id int64) (RemoteInstance, error) {
	return one(queryAll(s.db, scanRemote, `SELECT `+remoteCols+` FROM remote_instances r JOIN site_groups g ON g.id=r.group_id WHERE r.id=?`, id))
}

// CreateRemoteInstance stores a coupled instance.
func (s *Store) CreateRemoteInstance(ri RemoteInstance) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO remote_instances(name, url, token, group_id, remote_instance_id, remote_name, remote_version, created_at, use_sites, use_repo) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		ri.Name, ri.URL, ri.Token, ri.GroupID, ri.RemoteInstanceID, ri.RemoteName, ri.RemoteVersion, now(), ri.UseSites, ri.UseRepo)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateRemoteInstance changes name, site group and, when given, the token of a coupled instance.
func (s *Store) UpdateRemoteInstance(id int64, name string, groupID int64, token string, useSites, useRepo bool) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE remote_instances SET name=?, group_id=?, use_sites=?, use_repo=? WHERE id=?`, name, groupID, useSites, useRepo, id); err != nil {
			return err
		}
		if token != "" {
			if _, err := tx.Exec(`UPDATE remote_instances SET token=? WHERE id=?`, token, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`UPDATE sites SET group_id=? WHERE remote_id=?`, groupID, id)
		return err
	})
}

// SetRemoteSync records the outcome of a synchronisation.
// SetRemotePackages stores what a coupled instance accepts in terms of packages.
func (s *Store) SetRemotePackages(id int64, packages int) {
	s.db.Exec(`UPDATE remote_instances SET packages=? WHERE id=?`, packages, id)
}

func (s *Store) SetRemoteSync(id int64, remoteInstanceID, remoteName, remoteVersion, lastError string) {
	if lastError != "" {
		s.db.Exec(`UPDATE remote_instances SET last_error=? WHERE id=?`, lastError, id)
		return
	}
	s.db.Exec(`UPDATE remote_instances SET remote_instance_id=?, remote_name=?, remote_version=?, synced_at=?, last_error='' WHERE id=?`,
		remoteInstanceID, remoteName, remoteVersion, now(), id)
}

// SetRemoteGrants stores what the access of a coupled instance allows.
func (s *Store) SetRemoteGrants(id int64, sites, repo bool) {
	s.db.Exec(`UPDATE remote_instances SET grant_sites=?, grant_repo=? WHERE id=?`, sites, repo, id)
}

// SetRemoteRepoNote stores which packages of a coupled instance were not taken over.
func (s *Store) SetRemoteRepoNote(id int64, note string) {
	s.db.Exec(`UPDATE remote_instances SET repo_note=? WHERE id=?`, note, id)
}

// SetRemotePush stores which own plugins are handed over to a coupled instance.
func (s *Store) SetRemotePush(id int64, mode int, pluginIDs []int64) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE remote_instances SET push_mode=? WHERE id=?`, mode, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM remote_push_plugins WHERE remote_id=?`, id); err != nil {
			return err
		}
		for _, pid := range pluginIDs {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO remote_push_plugins(remote_id, plugin_id) VALUES(?,?)`, id, pid); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemotePushPlugins lists the plugins selected for a coupled instance.
func (s *Store) RemotePushPlugins(id int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT plugin_id FROM remote_push_plugins WHERE remote_id=? ORDER BY plugin_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var pid int64
		if err := rows.Scan(&pid); err != nil {
			return nil, err
		}
		ids = append(ids, pid)
	}
	return ids, rows.Err()
}

// SetRemotePushNote stores what could not be handed over to a coupled instance.
func (s *Store) SetRemotePushNote(id int64, note string) {
	s.db.Exec(`UPDATE remote_instances SET push_note=? WHERE id=?`, note, id)
}

// Pushed is the last attempt to hand a version over to a coupled instance: the release state
// it had then, and the error if it did not arrive.
type Pushed struct {
	Stage string
	Error string
	At    int64
}

// RemotePushed returns the attempts for a coupled instance by version.
func (s *Store) RemotePushed(id int64) (map[int64]Pushed, error) {
	rows, err := s.db.Query(`SELECT version_id, stage, error, at FROM remote_pushed WHERE remote_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]Pushed{}
	for rows.Next() {
		var vid int64
		var p Pushed
		if err := rows.Scan(&vid, &p.Stage, &p.Error, &p.At); err != nil {
			return nil, err
		}
		out[vid] = p
	}
	return out, rows.Err()
}

// SaveRemotePushed records an attempt to hand a version over.
func (s *Store) SaveRemotePushed(id, versionID int64, stage, errText string, at int64) {
	s.db.Exec(`INSERT INTO remote_pushed(remote_id, version_id, stage, error, at) VALUES(?,?,?,?,?)
		ON CONFLICT(remote_id, version_id) DO UPDATE SET stage=excluded.stage, error=excluded.error, at=excluded.at`, id, versionID, stage, errText, at)
}

// ForgetPushed drops what is known about a version at coupled instances, e.g. after its file was replaced.
func (s *Store) ForgetPushed(versionID int64) {
	s.db.Exec(`DELETE FROM remote_pushed WHERE version_id=?`, versionID)
}

// DeleteRemoteInstance removes a coupled instance together with the copies of its sites
// and the entries of its repository.
func (s *Store) DeleteRemoteInstance(id int64) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM sites WHERE remote_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM plugin_versions WHERE plugin_id IN (SELECT id FROM plugins WHERE remote_id=?)`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM plugins WHERE remote_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM remote_push_plugins WHERE remote_id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM remote_pushed WHERE remote_id=?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM remote_instances WHERE id=?`, id)
		return err
	})
}

// RemoteSites lists the local copies of the sites of a coupled instance.
func (s *Store) RemoteSites(remoteID int64) ([]Site, error) {
	return queryAll(s.db, scanSite, `SELECT `+siteCols+` FROM sites s JOIN site_groups g ON g.id=s.group_id WHERE s.remote_id=? ORDER BY s.name COLLATE NOCASE`, remoteID)
}

// UpsertRemoteSite creates or refreshes the local copy of a remote site. si.ID is used for a new row only.
func (s *Store) UpsertRemoteSite(si Site) (string, error) {
	reqCaps, _ := json.Marshal(si.RequestedCaps)
	caps, _ := json.Marshal(si.Caps)
	var id string
	err := s.tx(func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT id FROM sites WHERE remote_id=? AND remote_site_id=?`, si.RemoteID, si.RemoteSiteID).Scan(&id)
		if err == sql.ErrNoRows {
			id = si.ID
			if _, err := tx.Exec(`INSERT INTO sites(id, name, url, group_id, remote_id, remote_site_id, created_at, created_by) VALUES(?,?,?,?,?,?,?,?)`,
				id, si.Name, si.URL, si.GroupID, si.RemoteID, si.RemoteSiteID, si.CreatedAt, si.CreatedBy); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE sites SET name=?, url=?, group_id=?, channel=?, status=?, requested_caps=?, hide_tech_user=?, caps=?, wp_version=?, php_version=?,
			connector_version=?, report_at=?, last_seen_at=?, last_error=?, last_error_at=?, notes=?, core_update=?, translation_updates=?, security_findings=?,
			http_state=?, http_status=?, http_error=?, http_ms=?, http_since=?, http_checked_at=?, cert_expires_at=?, remote_level=?, remote_login=?,
			backup_at=?, backup_by=?, backup_tools=?, site_uid=?, comments=? WHERE id=?`,
			si.Name, si.URL, si.GroupID, si.Channel, si.Status, string(reqCaps), si.HideTechUser, string(caps), si.WPVersion, si.PHPVersion,
			si.ConnectorVersion, si.ReportAt, si.LastSeenAt, si.LastError, si.LastErrorAt, si.Notes, si.CoreUpdate, si.Translations, si.SecurityFindings,
			si.HTTPState, si.HTTPStatus, si.HTTPError, si.HTTPMillis, si.HTTPSince, si.HTTPCheckedAt, si.CertExpiresAt, si.RemoteLevel, si.RemoteLogin,
			si.BackupAt, si.BackupBy, si.BackupTools, si.SiteUID, si.Comments.encode(), id)
		return err
	})
	if err == nil {
		s.changed("sites")
	}
	return id, err
}

// SaveRemoteInventory replaces the report and the plugin and theme lists of a site copy exactly as the owning instance sees them.
// previous is the inventory the copy showed before.
func (s *Store) SaveRemoteInventory(id, rawReport string, plugins []SitePlugin, themes []SiteTheme, previous int64) error {
	err := s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE sites SET report=? WHERE id=?`, rawReport, id); err != nil {
			return err
		}
		if err := replaceSitePlugins(tx, id, plugins, previous); err != nil {
			return err
		}
		var wp, php string
		if err := tx.QueryRow(`SELECT wp_version, php_version FROM sites WHERE id=?`, id).Scan(&wp, &php); err != nil && err != sql.ErrNoRows {
			return err
		}
		if err := trackVersions(tx, id, versionItems(wp, php, themes), previous); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM site_themes WHERE site_id=?`, id); err != nil {
			return err
		}
		for _, t := range themes {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO site_themes(site_id,slug,name,version,active,update_version,source) VALUES(?,?,?,?,?,?,?)`,
				id, t.Slug, t.Name, t.Version, t.Active, t.UpdateVersion, t.Source); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed("sites")
	}
	return err
}
