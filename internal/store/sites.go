package store

import (
	"database/sql"
	"encoding/json"
	"strconv"
)

// SiteGroup bundles sites for permissions and rollouts.
type SiteGroup struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	SiteCount int    `json:"site_count"`
	// AutoScope is the automatic update policy: "" (off), "repo", "all" or "all_core".
	AutoScope string `json:"auto_scope"`
	// Backups on a schedule: the day (-1: every day) and hour, and how many backups of a site
	// are kept (0: as long as their period).
	BackupOn      bool  `json:"backup_on"`
	BackupWeekday int   `json:"backup_weekday"`
	BackupHour    int   `json:"backup_hour"`
	BackupLastRun int64 `json:"backup_last_run"`
	BackupKeep    int   `json:"backup_keep"`
	// BackupStorage: the storage the backups of the group go to; empty: this instance.
	BackupStorage string `json:"backup_storage"`
	// NotifyTo: further recipients of the notifications about the sites of the group.
	NotifyTo    string `json:"notify_to"`
	AutoWeekday int    `json:"auto_weekday"` // -1 = every day, 0 = Sunday … 6 = Saturday
	AutoHour    int    `json:"auto_hour"`
	AutoLastRun int64  `json:"auto_last_run"`
	// SecurityOn and VulnsOn: whether the security check and the matching against vulnerability
	// reports run for the sites of the group.
	SecurityOn bool `json:"security_on"`
	VulnsOn    bool `json:"vulns_on"`
}

const groupCols = `g.id, g.name, (SELECT COUNT(*) FROM sites WHERE group_id=g.id), g.auto_scope, g.auto_weekday, g.auto_hour, g.auto_last_run,
 g.backup_on, g.backup_weekday, g.backup_hour, g.backup_last_run, g.backup_keep, g.notify_to, g.backup_storage, g.security_on, g.vulns_on`

func scanGroup(r *sql.Rows) (SiteGroup, error) {
	var g SiteGroup
	err := r.Scan(&g.ID, &g.Name, &g.SiteCount, &g.AutoScope, &g.AutoWeekday, &g.AutoHour, &g.AutoLastRun,
		&g.BackupOn, &g.BackupWeekday, &g.BackupHour, &g.BackupLastRun, &g.BackupKeep, &g.NotifyTo, &g.BackupStorage, &g.SecurityOn, &g.VulnsOn)
	return g, err
}

// Groups lists all site groups with their site count.
func (s *Store) Groups() ([]SiteGroup, error) {
	return queryAll(s.db, scanGroup, `SELECT `+groupCols+` FROM site_groups g ORDER BY g.name COLLATE NOCASE`)
}

// Group loads one site group.
func (s *Store) Group(id int64) (SiteGroup, error) {
	return one(queryAll(s.db, scanGroup, `SELECT `+groupCols+` FROM site_groups g WHERE g.id=?`, id))
}

// SetGroupPolicy stores the automatic update policy. The last run is set to now so that
// a slot earlier on the same day does not fire right after saving.
func (s *Store) SetGroupPolicy(id int64, scope string, weekday, hour int) error {
	_, err := s.db.Exec(`UPDATE site_groups SET auto_scope=?, auto_weekday=?, auto_hour=?, auto_last_run=? WHERE id=?`, scope, weekday, hour, now(), id)
	return err
}

// ClaimGroupRun marks the slot as handled and reports whether this caller got it.
// SetGroupBackup stores the backup schedule of a site group. The slot that is passed already
// counts as done, so a new schedule first runs at its next time.
func (s *Store) SetGroupBackup(id int64, on bool, weekday, hour, keep int) error {
	_, err := s.db.Exec(`UPDATE site_groups SET backup_on=?, backup_weekday=?, backup_hour=?, backup_keep=?, backup_last_run=? WHERE id=?`, on, weekday, hour, keep, now(), id)
	return err
}

// ClaimGroupBackup marks the backups of a group as started for a slot; false if they were already.
func (s *Store) ClaimGroupBackup(id, slot int64) bool {
	res, err := s.db.Exec(`UPDATE site_groups SET backup_last_run=? WHERE id=? AND backup_last_run<?`, max(now(), slot), id, slot)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

func (s *Store) ClaimGroupRun(id, slot int64) bool {
	res, err := s.db.Exec(`UPDATE site_groups SET auto_last_run=? WHERE id=? AND auto_last_run<?`, max(now(), slot), id, slot)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// SetGroupSecurity stores whether the security check and the matching against vulnerability
// reports run for the sites of a group.
func (s *Store) SetGroupSecurity(id int64, security, vulns bool) error {
	_, err := s.db.Exec(`UPDATE site_groups SET security_on=?, vulns_on=? WHERE id=?`, security, vulns, id)
	if err == nil {
		s.changed("sites")
	}
	return err
}

// SetGroupNotify stores the further recipients of the notifications about the sites of a group.
func (s *Store) SetGroupNotify(id int64, to string) error {
	_, err := s.db.Exec(`UPDATE site_groups SET notify_to=? WHERE id=?`, to, id)
	return err
}

// CreateGroup inserts a site group.
func (s *Store) CreateGroup(name string) (int64, error) {
	var id int64
	err := s.tx(func(tx *sql.Tx) error {
		// Rights name a group by its id. An id is therefore never given out twice: a new group
		// gets a number above every number a group ever had, also above those of deleted groups.
		var highest, issued int64
		if err := tx.QueryRow(`SELECT COALESCE(MAX(id),0) FROM site_groups`).Scan(&highest); err != nil {
			return err
		}
		var raw string
		if err := tx.QueryRow(`SELECT value FROM settings WHERE key=?`, groupSequenceKey).Scan(&raw); err == nil {
			issued, _ = strconv.ParseInt(raw, 10, 64)
		}
		id = max(highest, issued) + 1
		if _, err := tx.Exec(`INSERT INTO site_groups(id, name, created_at) VALUES(?,?,?)`, id, name, now()); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO settings(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, groupSequenceKey, strconv.FormatInt(id, 10))
		return err
	})
	s.forgetSettings()
	return id, err
}

// groupSequenceKey names the setting with the highest id a site group ever had.
const groupSequenceKey = "group_sequence"

// RenameGroup changes the name of a site group.
func (s *Store) RenameGroup(id int64, name string) error {
	_, err := s.db.Exec(`UPDATE site_groups SET name=? WHERE id=?`, name, id)
	return err
}

// DeleteGroup removes an empty site group.
func (s *Store) DeleteGroup(id int64) error {
	// The number of the group stays taken, see CreateGroup.
	if issued, _ := strconv.ParseInt(s.Setting(groupSequenceKey, "0"), 10, 64); id > issued {
		s.SetSetting(groupSequenceKey, strconv.FormatInt(id, 10))
	}
	_, err := s.db.Exec(`DELETE FROM site_groups WHERE id=?`, id)
	if err == nil {
		s.db.Exec(`DELETE FROM hidden_items WHERE kind='group' AND ref=?`, strconv.FormatInt(id, 10))
	}
	return err
}

// Site is a managed WordPress installation.
type Site struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	URL              string   `json:"url"`
	Endpoint         string   `json:"-"`
	GroupID          int64    `json:"group_id"`
	GroupName        string   `json:"group_name"`
	Channel          string   `json:"channel"`
	Status           string   `json:"status"`
	Mode             string   `json:"mode"`
	SiteKey          string   `json:"-"`
	PairingCodeHash  string   `json:"-"`
	PairingExpiresAt int64    `json:"pairing_expires_at"`
	RequestedCaps    []string `json:"requested_caps"`
	HideTechUser     bool     `json:"hide_tech_user"`
	Caps             []string `json:"caps"`
	WPVersion        string   `json:"wp_version"`
	PHPVersion       string   `json:"php_version"`
	ConnectorVersion string   `json:"connector_version"`
	Report           string   `json:"-"`
	ReportAt         int64    `json:"report_at"`
	LastSeenAt       int64    `json:"last_seen_at"`
	LastError        string   `json:"last_error"`
	LastErrorAt      int64    `json:"last_error_at"`
	Notes            string   `json:"notes"`
	CreatedAt        int64    `json:"created_at"`
	CreatedBy        string   `json:"created_by"`
	PluginCount      int      `json:"plugin_count"`
	UpdateCount      int      `json:"update_count"`
	CoreUpdate       string   `json:"core_update"`
	Translations     int      `json:"translation_updates"`
	SecurityFindings int      `json:"security_findings"`
	// Reachability of the public address: HTTPState is "" (not checked yet), "up" or "down".
	HTTPState     string `json:"http_state"`
	HTTPStatus    int    `json:"http_status"`
	HTTPError     string `json:"http_error"`
	HTTPMillis    int    `json:"http_ms"`
	HTTPFails     int    `json:"-"`
	HTTPSince     int64  `json:"http_since"`
	HTTPCheckedAt int64  `json:"http_checked_at"`
	CertExpiresAt int64  `json:"cert_expires_at"`
	CertWarnedFor int64  `json:"-"`
	// A site with a RemoteID belongs to a coupled instance; the row is a copy kept up to date by the sync.
	RemoteID     int64  `json:"remote_id"`
	RemoteSiteID string `json:"-"`
	RemoteName   string `json:"remote_name"`
	RemoteLevel  int    `json:"-"`
	RemoteLogin  bool   `json:"-"`
	// Pull mode: the time of the last poll and the mode the connector reported.
	LastPollAt int64  `json:"last_poll_at"`
	SiteMode   string `json:"site_mode"`
	// RemotePackages: whether the owning instance of a copy accepts packages from here.
	RemotePackages int `json:"remote_packages"`
	// ProbeMode: how this site is looked at from outside; empty follows the setting of the instance.
	ProbeMode string `json:"probe_mode"`
	// ProbeKeyword is a word the public address has to show; empty asks for none.
	ProbeKeyword string `json:"probe_keyword"`
	// The newest backup a backup plugin of the site records, the plugin, and how many backup
	// plugins the connector can read there (-1: the connector does not report them).
	BackupAt    int64  `json:"backup_at"`
	BackupBy    string `json:"backup_by"`
	BackupTools int    `json:"backup_tools"`
	// SiteUID is the identity the connector reports for the site, the same for every instance.
	SiteUID string `json:"site_uid"`
	// InventoryHours is the own period of the site for reading its inventory again: -1 follows
	// the general setting, 0 never, anything else is the age in hours.
	InventoryHours int `json:"inventory_hours"`
	// Route: how Lighthouse reaches the site: "" directly, "gw:<id>" through a gateway,
	// "auto:<id>" directly and through the gateway when the site refuses the connection.
	Route string `json:"route"`
	// SecurityOn and VulnsOn: whether the security check and the matching against vulnerability
	// reports run for this site; GroupSecurityOn and GroupVulnsOn: the same for its group.
	SecurityOn      bool `json:"security_on"`
	VulnsOn         bool `json:"vulns_on"`
	GroupSecurityOn bool `json:"group_security_on"`
	GroupVulnsOn    bool `json:"group_vulns_on"`
	// Comments: the comments of the site in numbers; nil while its connector does not report them.
	Comments *SiteComments `json:"comments"`
}

// SiteComments are the comments of a site by status and whether new ones are accepted.
type SiteComments struct {
	Hold    int `json:"hold"`
	Approve int `json:"approve"`
	Spam    int `json:"spam"`
	Trash   int `json:"trash"`
	// Off: comments are switched off for the whole site.
	Off bool `json:"off"`
	// OpenPosts counts the published entries that accept comments; Default: new entries do.
	OpenPosts int  `json:"open_posts"`
	Default   bool `json:"default"`
}

// maxComments bounds the numbers a site may report.
const maxComments = 100_000_000

// encode gives the numbers as they are stored, within sensible bounds; empty for nil.
func (c *SiteComments) encode() string {
	if c == nil {
		return ""
	}
	clean := *c
	for _, n := range []*int{&clean.Hold, &clean.Approve, &clean.Spam, &clean.Trash, &clean.OpenPosts} {
		*n = min(max(*n, 0), maxComments)
	}
	out, _ := json.Marshal(clean)
	return string(out)
}

// SetSiteComments stores the numbers of comments of a site after a change made through Lighthouse.
func (s *Store) SetSiteComments(id string, c *SiteComments) error {
	text := c.encode()
	res, err := s.db.Exec(`UPDATE sites SET comments=? WHERE id=? AND comments<>?`, text, id, text)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.changed("sites")
	}
	return nil
}

// pluginIgnored and themeIgnored tell in a query whether the update of row p or t is ignored.
const (
	pluginIgnored = `EXISTS (SELECT 1 FROM update_ignores i WHERE i.kind='plugin' AND i.slug=p.slug AND i.slug<>'' AND (i.site_id='' OR i.site_id=p.site_id) AND (i.version='' OR i.version=p.update_version))`
	themeIgnored  = `EXISTS (SELECT 1 FROM update_ignores i WHERE i.kind='theme' AND i.slug=t.slug AND (i.site_id='' OR i.site_id=t.site_id) AND (i.version='' OR i.version=t.update_version))`
)

const siteCols = `s.id, s.name, s.url, s.endpoint, s.group_id, g.name, s.channel, s.status, s.mode, s.site_key,
 s.pairing_code_hash, s.pairing_expires_at, s.requested_caps, s.hide_tech_user, s.caps, s.wp_version, s.php_version,
 s.connector_version, s.report, s.report_at, s.last_seen_at, s.last_error, s.last_error_at, s.notes, s.created_at, s.created_by,
 (SELECT COUNT(*) FROM site_plugins p WHERE p.site_id=s.id),
 (SELECT COUNT(*) FROM site_plugins p WHERE p.site_id=s.id AND p.update_version<>'' AND NOT ` + pluginIgnored + `) + (SELECT COUNT(*) FROM site_themes t WHERE t.site_id=s.id AND t.update_version<>'' AND NOT ` + themeIgnored + `)
  + (CASE WHEN s.core_update<>'' THEN 1 ELSE 0 END),
 s.core_update, s.translation_updates, s.security_findings,
 s.http_state, s.http_status, s.http_error, s.http_ms, s.http_fails, s.http_since, s.http_checked_at, s.cert_expires_at, s.cert_warned_for,
 s.remote_id, s.remote_site_id, COALESCE((SELECT r.name FROM remote_instances r WHERE r.id=s.remote_id), ''), s.remote_level, s.remote_login,
 s.last_poll_at, s.site_mode, COALESCE((SELECT MAX(o.packages) FROM remote_instances r JOIN remote_instances o ON o.id=r.id OR (o.remote_instance_id<>'' AND o.remote_instance_id=r.remote_instance_id) WHERE r.id=s.remote_id), 0), s.probe_mode,
 s.backup_at, s.backup_by, s.backup_tools, s.site_uid, s.inventory_hours, s.route, s.probe_keyword,
 s.security_on, s.vulns_on, g.security_on, g.vulns_on, s.comments`

func scanSite(r *sql.Rows) (Site, error) {
	var si Site
	var reqCaps, caps, comments string
	err := r.Scan(&si.ID, &si.Name, &si.URL, &si.Endpoint, &si.GroupID, &si.GroupName, &si.Channel, &si.Status, &si.Mode, &si.SiteKey,
		&si.PairingCodeHash, &si.PairingExpiresAt, &reqCaps, &si.HideTechUser, &caps, &si.WPVersion, &si.PHPVersion,
		&si.ConnectorVersion, &si.Report, &si.ReportAt, &si.LastSeenAt, &si.LastError, &si.LastErrorAt, &si.Notes, &si.CreatedAt, &si.CreatedBy,
		&si.PluginCount, &si.UpdateCount, &si.CoreUpdate, &si.Translations, &si.SecurityFindings,
		&si.HTTPState, &si.HTTPStatus, &si.HTTPError, &si.HTTPMillis, &si.HTTPFails, &si.HTTPSince, &si.HTTPCheckedAt, &si.CertExpiresAt, &si.CertWarnedFor,
		&si.RemoteID, &si.RemoteSiteID, &si.RemoteName, &si.RemoteLevel, &si.RemoteLogin,
		&si.LastPollAt, &si.SiteMode, &si.RemotePackages, &si.ProbeMode,
		&si.BackupAt, &si.BackupBy, &si.BackupTools, &si.SiteUID, &si.InventoryHours, &si.Route, &si.ProbeKeyword,
		&si.SecurityOn, &si.VulnsOn, &si.GroupSecurityOn, &si.GroupVulnsOn, &comments)
	si.RequestedCaps, si.Caps = []string{}, []string{}
	json.Unmarshal([]byte(reqCaps), &si.RequestedCaps)
	json.Unmarshal([]byte(caps), &si.Caps)
	if comments != "" {
		si.Comments = &SiteComments{}
		if json.Unmarshal([]byte(comments), si.Comments) != nil {
			si.Comments = nil
		}
	}
	return si, err
}

// Sites lists all sites.
func (s *Store) Sites() ([]Site, error) {
	return queryAll(s.db, scanSite, `SELECT `+siteCols+` FROM sites s JOIN site_groups g ON g.id=s.group_id ORDER BY s.name COLLATE NOCASE`)
}

// Site loads one site.
func (s *Store) Site(id string) (Site, error) {
	return one(queryAll(s.db, scanSite, `SELECT `+siteCols+` FROM sites s JOIN site_groups g ON g.id=s.group_id WHERE s.id=?`, id))
}

// CreateSite inserts a site in the pending state.
func (s *Store) CreateSite(si Site) error {
	reqCaps, _ := json.Marshal(si.RequestedCaps)
	mode := si.Mode
	if mode != "pull" {
		mode = "push"
	}
	_, err := s.db.Exec(`INSERT INTO sites(id,name,url,group_id,channel,status,mode,requested_caps,hide_tech_user,pairing_code_hash,pairing_expires_at,notes,created_at,created_by)
		VALUES(?,?,?,?,?,'pending',?,?,?,?,?,?,?,?)`,
		si.ID, si.Name, si.URL, si.GroupID, si.Channel, mode, string(reqCaps), si.HideTechUser, si.PairingCodeHash, si.PairingExpiresAt, si.Notes, now(), si.CreatedBy)
	return err
}

// UpdateSiteMeta changes the administrative properties of a site.
// SetSiteProbeKeyword stores the word the public address of a site has to show.
func (s *Store) SetSiteProbeKeyword(id, keyword string) error {
	_, err := s.db.Exec(`UPDATE sites SET probe_keyword=? WHERE id=?`, keyword, id)
	return err
}

// SetSiteSecurity stores whether the security check and the matching against vulnerability
// reports run for a site.
func (s *Store) SetSiteSecurity(id string, security, vulns bool) error {
	_, err := s.db.Exec(`UPDATE sites SET security_on=?, vulns_on=? WHERE id=?`, security, vulns, id)
	if err == nil {
		s.changed("sites")
	}
	return err
}

// SetSiteProbeMode stores how a site is looked at from outside ("" follows the instance).
func (s *Store) SetSiteProbeMode(id, mode string) error {
	_, err := s.db.Exec(`UPDATE sites SET probe_mode=? WHERE id=?`, mode, id)
	return err
}

func (s *Store) UpdateSiteMeta(id, name, url string, groupID int64, channel, mode, notes string) error {
	_, err := s.db.Exec(`UPDATE sites SET name=?, url=?, group_id=?, channel=?, mode=?, notes=? WHERE id=?`, name, url, groupID, channel, mode, notes, id)
	return err
}

// SetPairingCode stores a fresh one-time pairing code and resets the pairing state.
func (s *Store) SetPairingCode(id, codeHash string, expiresAt int64, requestedCaps []string, hideTechUser bool) error {
	reqCaps, _ := json.Marshal(requestedCaps)
	_, err := s.db.Exec(`UPDATE sites SET pairing_code_hash=?, pairing_expires_at=?, requested_caps=?, hide_tech_user=?, status='pending', site_key='', endpoint='' WHERE id=?`,
		codeHash, expiresAt, string(reqCaps), hideTechUser, id)
	return err
}

// SetPairAuto notes whether Lighthouse confirms the pairing of the site itself.
func (s *Store) SetPairAuto(id string, auto bool) error {
	_, err := s.db.Exec(`UPDATE sites SET pair_auto=? WHERE id=?`, auto, id)
	return err
}

// PairAuto reports whether Lighthouse confirms the pairing of the site itself.
func (s *Store) PairAuto(id string) bool {
	var auto bool
	s.db.QueryRow(`SELECT pair_auto FROM sites WHERE id=?`, id).Scan(&auto)
	return auto
}

// SetRequestedCaps remembers the capabilities Lighthouse set on a paired site.
func (s *Store) SetRequestedCaps(id string, caps []string, hideTechUser bool) error {
	raw, _ := json.Marshal(caps)
	_, err := s.db.Exec(`UPDATE sites SET requested_caps=?, hide_tech_user=? WHERE id=?`, string(raw), hideTechUser, id)
	return err
}

// SetHideTechUser notes whether a site hides its technical user in the list of users.
func (s *Store) SetHideTechUser(id string, hidden bool) error {
	_, err := s.db.Exec(`UPDATE sites SET hide_tech_user=? WHERE id=?`, hidden, id)
	return err
}

// CompletePairing stores the public key of a site and invalidates the pairing code.
// It only succeeds while the site is pending and the code matches, so a code works once.
func (s *Store) CompletePairing(id, codeHash, siteKey, endpoint, connectorVersion string) (bool, error) {
	res, err := s.db.Exec(`UPDATE sites SET site_key=?, endpoint=?, connector_version=?, status='unconfirmed', pairing_code_hash='', pairing_expires_at=0, last_seen_at=?
		WHERE id=? AND status='pending' AND pairing_code_hash=? AND pairing_code_hash<>'' AND pairing_expires_at>=?`,
		siteKey, endpoint, connectorVersion, now(), id, codeHash, now())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// SetSiteStatus changes the pairing status of a site.
func (s *Store) SetSiteStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE sites SET status=? WHERE id=?`, status, id)
	return err
}

// SaveReachability stores the result of a check of the public address.
func (s *Store) SaveReachability(si Site) {
	s.db.Exec(`UPDATE sites SET http_state=?, http_status=?, http_error=?, http_ms=?, http_fails=?, http_since=?, http_checked_at=?, cert_expires_at=?, cert_warned_for=? WHERE id=?`,
		si.HTTPState, si.HTTPStatus, si.HTTPError, si.HTTPMillis, si.HTTPFails, si.HTTPSince, si.HTTPCheckedAt, si.CertExpiresAt, si.CertWarnedFor, si.ID)
}

// ClearReachability forgets all results of the reachability check.
func (s *Store) ClearReachability() {
	s.db.Exec(`UPDATE sites SET http_state='', http_status=0, http_error='', http_ms=0, http_fails=0, http_since=0, http_checked_at=0, cert_expires_at=0`)
}

// SetSiteError records the last communication error of a site. An empty message clears it.
func (s *Store) SetSiteError(id, msg string) {
	if msg == "" {
		s.db.Exec(`UPDATE sites SET last_error='', last_error_at=0, last_seen_at=? WHERE id=?`, now(), id)
		return
	}
	// A site that ended the connection itself stays marked as such: later attempts to reach it
	// fail as a matter of course and would only replace the reason with its consequence.
	s.db.Exec(`UPDATE sites SET last_error=?, last_error_at=? WHERE id=? AND last_error NOT IN (?, ?, ?, ?)`, msg, now(), id, GoodbyeUnpaired, GoodbyeRemoved, goodbyeUnpairedOld, goodbyeRemovedOld)
}

// GoodbyeUnpaired and GoodbyeRemoved are what a site is shown with after it ended the connection itself.
const (
	GoodbyeUnpaired = "@command.goodbye_unpaired"
	GoodbyeRemoved  = "@command.goodbye_removed"
	// The same notes as stored before the language pack.
	goodbyeUnpairedOld = "Die Verbindung wurde auf der Seite getrennt."
	goodbyeRemovedOld  = "Der Connector wurde von der Seite entfernt."
)

// SetSiteGoodbye records that the site ended the connection on its side.
func (s *Store) SetSiteGoodbye(id, msg string) {
	s.db.Exec(`UPDATE sites SET last_error=?, last_error_at=? WHERE id=?`, msg, now(), id)
}

// DeleteSite removes a site and everything that belongs to it.
func (s *Store) DeleteSite(id string) error {
	_, err := s.db.Exec(`DELETE FROM sites WHERE id=?`, id)
	if err == nil {
		s.db.Exec(`DELETE FROM scan_exceptions WHERE site_id=?`, id)
		s.db.Exec(`DELETE FROM update_ignores WHERE site_id=?`, id)
		s.db.Exec(`DELETE FROM hidden_items WHERE kind='site' AND ref=?`, id)
		s.db.Exec(`DELETE FROM site_backup_settings WHERE site_id=?`, id)
		s.db.Exec(`DELETE FROM site_activity_state WHERE site_id=?`, id)
		s.db.Exec(`DELETE FROM activity_rule_remote WHERE site_id=?`, id)
	}
	return err
}

// SitePlugin is a plugin installed on a site.
type SitePlugin struct {
	SiteID        string `json:"site_id,omitempty"`
	File          string `json:"file"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Active        bool   `json:"active"`
	UpdateVersion string `json:"update_version"`
	// UpdateIgnored: the offered update is left out of "all updates" and of automatic runs.
	UpdateIgnored bool   `json:"update_ignored"`
	Source        string `json:"source"`
	// ModifiedAt is when the files of the plugin were last replaced, as the site reports it;
	// 0 when the site does not say.
	ModifiedAt int64 `json:"modified_at"`
	// URI is the page the plugin names for itself; empty when it names none.
	URI string `json:"uri"`
}

// SiteTheme is a theme installed on a site.
type SiteTheme struct {
	SiteID        string `json:"site_id,omitempty"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Version       string `json:"version"`
	Active        bool   `json:"active"`
	UpdateVersion string `json:"update_version"`
	UpdateIgnored bool   `json:"update_ignored"`
	// Source is "repository" for a theme of the own repository, "foreign" for one another
	// instance of the site delivered, and empty otherwise.
	Source string `json:"source"`
}

// ReportMeta carries the scalar facts of an inventory report.
type ReportMeta struct {
	WPVersion        string
	PHPVersion       string
	ConnectorVersion string
	Caps             []string
	CoreUpdate       string
	Translations     int
	SecurityFindings int
	BackupAt         int64
	BackupBy         string
	BackupTools      int
	SiteUID          string
	Comments         *SiteComments
}

// SaveReport stores an inventory report and replaces the plugin and theme lists of the site.
func (s *Store) SaveReport(id, rawReport string, m ReportMeta, plugins []SitePlugin, themes []SiteTheme) error {
	capsJSON, _ := json.Marshal(m.Caps)
	err := s.tx(func(tx *sql.Tx) error {
		var previous int64
		if err := tx.QueryRow(`SELECT report_at FROM sites WHERE id=?`, id).Scan(&previous); err != nil && err != sql.ErrNoRows {
			return err
		}
		if _, err := tx.Exec(`UPDATE sites SET report=?, report_at=?, last_seen_at=?, wp_version=?, php_version=?, connector_version=?, caps=?,
			core_update=?, translation_updates=?, security_findings=?, backup_at=?, backup_by=?, backup_tools=?, site_uid=?, comments=?, last_error='', last_error_at=0 WHERE id=?`,
			rawReport, now(), now(), m.WPVersion, m.PHPVersion, m.ConnectorVersion, string(capsJSON),
			m.CoreUpdate, m.Translations, m.SecurityFindings, m.BackupAt, m.BackupBy, m.BackupTools, m.SiteUID, m.Comments.encode(), id); err != nil {
			return err
		}
		if err := replaceSitePlugins(tx, id, plugins, previous); err != nil {
			return err
		}
		if err := trackVersions(tx, id, versionItems(m.WPVersion, m.PHPVersion, themes), previous); err != nil {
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

func scanSitePlugin(r *sql.Rows) (SitePlugin, error) {
	var p SitePlugin
	err := r.Scan(&p.SiteID, &p.File, &p.Slug, &p.Name, &p.Version, &p.Active, &p.UpdateVersion, &p.Source, &p.ModifiedAt, &p.URI, &p.UpdateIgnored)
	p.UpdateIgnored = p.UpdateIgnored && p.UpdateVersion != ""
	return p, err
}

// SitePlugins lists the plugins of one site.
func (s *Store) SitePlugins(siteID string) ([]SitePlugin, error) {
	return queryAll(s.db, scanSitePlugin, `SELECT site_id,file,slug,name,version,active,update_version,source, modified_at, uri, `+pluginIgnored+`
		FROM site_plugins p WHERE site_id=? ORDER BY name COLLATE NOCASE`, siteID)
}

// AllSitePlugins lists the plugins of all sites.
func (s *Store) AllSitePlugins() ([]SitePlugin, error) {
	return queryAll(s.db, scanSitePlugin, `SELECT site_id,file,slug,name,version,active,update_version,source, modified_at, uri, `+pluginIgnored+`
		FROM site_plugins p ORDER BY name COLLATE NOCASE`)
}

// SetRepoUpdateVersions marks installed plugins that have a newer repository version.
// It is called after reports and after uploads so the update counters stay accurate.
func (s *Store) SetPluginUpdateVersion(siteID, file, version, source string) {
	s.db.Exec(`UPDATE site_plugins SET update_version=?, source=? WHERE site_id=? AND file=?`, version, source, siteID, file)
}

func scanSiteTheme(r *sql.Rows) (SiteTheme, error) {
	var t SiteTheme
	err := r.Scan(&t.SiteID, &t.Slug, &t.Name, &t.Version, &t.Active, &t.UpdateVersion, &t.Source, &t.UpdateIgnored)
	t.UpdateIgnored = t.UpdateIgnored && t.UpdateVersion != ""
	return t, err
}

// SiteThemes lists the themes of one site.
func (s *Store) SiteThemes(siteID string) ([]SiteTheme, error) {
	return queryAll(s.db, scanSiteTheme, `SELECT site_id,slug,name,version,active,update_version,source, `+themeIgnored+` FROM site_themes t WHERE site_id=? ORDER BY name COLLATE NOCASE`, siteID)
}

// AllSiteThemes lists the themes of every site.
func (s *Store) AllSiteThemes() ([]SiteTheme, error) {
	return queryAll(s.db, scanSiteTheme, `SELECT site_id,slug,name,version,active,update_version,source, `+themeIgnored+` FROM site_themes t ORDER BY name COLLATE NOCASE`)
}

// SetThemeUpdateVersion stores the update a theme of the repository has on a site.
func (s *Store) SetThemeUpdateVersion(siteID, slug, version, source string) {
	s.db.Exec(`UPDATE site_themes SET update_version=?, source=? WHERE site_id=? AND slug=?`, version, source, siteID, slug)
}

// UseNonce records a nonce of a site message and reports whether it was fresh.
func (s *Store) UseNonce(siteID, nonce string, expiresAt int64) bool {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO seen_nonces(site_id, nonce, expires_at) VALUES(?,?,?)`, siteID, nonce, expiresAt)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// MoveSite takes over the new address of a site and the address of its connector there.
func (s *Store) MoveSite(id, url, endpoint string) error {
	_, err := s.db.Exec(`UPDATE sites SET url=?, endpoint=? WHERE id=?`, url, endpoint, id)
	if err == nil {
		s.changed("sites")
	}
	return err
}
