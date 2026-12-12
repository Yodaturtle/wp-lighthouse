package store

import (
	"database/sql"
	"encoding/json"
)

// SiteSecurity is the stored security state of a site: the evaluated findings and the raw
// results of the checks from outside (probe) and on the site (scan).
type SiteSecurity struct {
	SiteID      string
	Findings    string // JSON list, see app.Finding
	Passed      int
	Probe       string
	ProbeAt     int64
	ScanAt      int64  // time of the file check the site reported, kept for copies of coupled instances
	PassedList  string // JSON list of the checks that found nothing
	Covered     string // JSON list of advisories that apply but are fixed by the installed versions
	EvaluatedAt int64
}

// SiteSecurity returns the security state of a site; a site without one gets an empty state.
func (s *Store) SiteSecurity(siteID string) SiteSecurity {
	sec := SiteSecurity{SiteID: siteID, Findings: "[]", PassedList: "[]", Covered: "[]"}
	s.db.QueryRow(`SELECT findings, passed, probe, probe_at, scan_at, evaluated_at, passed_list, covered FROM site_security WHERE site_id=?`, siteID).
		Scan(&sec.Findings, &sec.Passed, &sec.Probe, &sec.ProbeAt, &sec.ScanAt, &sec.EvaluatedAt, &sec.PassedList, &sec.Covered)
	return sec
}

// AllSiteSecurity returns the security state of every site by site ID.
func (s *Store) AllSiteSecurity() (map[string]SiteSecurity, error) {
	rows, err := s.db.Query(`SELECT site_id, findings, passed, probe, probe_at, scan_at, evaluated_at, passed_list, covered FROM site_security`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]SiteSecurity{}
	for rows.Next() {
		var sec SiteSecurity
		if err := rows.Scan(&sec.SiteID, &sec.Findings, &sec.Passed, &sec.Probe, &sec.ProbeAt, &sec.ScanAt, &sec.EvaluatedAt, &sec.PassedList, &sec.Covered); err != nil {
			return nil, err
		}
		out[sec.SiteID] = sec
	}
	return out, rows.Err()
}

func (s *Store) ensureSecurity(siteID string) {
	s.db.Exec(`INSERT OR IGNORE INTO site_security(site_id) VALUES(?)`, siteID)
}

// SaveProbe stores the result of the checks from outside.
func (s *Store) SaveProbe(siteID, probe string, at ...int64) error {
	s.ensureSecurity(siteID)
	when := now()
	if len(at) > 0 {
		when = at[0]
	}
	_, err := s.db.Exec(`UPDATE site_security SET probe=?, probe_at=? WHERE site_id=?`, probe, when, siteID)
	return err
}

// TouchProbe notes an attempt, so a site that cannot be checked is not asked again at once.
func (s *Store) TouchProbe(siteID string, at ...int64) {
	s.ensureSecurity(siteID)
	when := now()
	if len(at) > 0 {
		when = at[0]
	}
	s.db.Exec(`UPDATE site_security SET probe_at=? WHERE site_id=?`, when, siteID)
}

// SaveFindings stores the evaluated findings of a site and the number of open ones.
func (s *Store) SaveFindings(siteID, findings, passedList, covered string, open, passed int, scanAt int64) error {
	s.ensureSecurity(siteID)
	err := s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE site_security SET findings=?, passed=?, passed_list=?, covered=?, scan_at=?, evaluated_at=? WHERE site_id=?`, findings, passed, passedList, covered, scanAt, now(), siteID); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE sites SET security_findings=? WHERE id=?`, open, siteID)
		return err
	})
	if err == nil {
		s.changed("sites")
	}
	return err
}

// SaveRemoteFindings stores the findings a coupled instance evaluated for one of its sites.
func (s *Store) SaveRemoteFindings(siteID, findings, passedList, covered string, passed int, probeAt, scanAt int64) error {
	clean := func(v string) string {
		if v == "" || !json.Valid([]byte(v)) {
			return "[]"
		}
		return v
	}
	s.ensureSecurity(siteID)
	_, err := s.db.Exec(`UPDATE site_security SET findings=?, passed=?, passed_list=?, covered=?, probe_at=?, scan_at=?, evaluated_at=? WHERE site_id=?`,
		clean(findings), passed, clean(passedList), clean(covered), probeAt, scanAt, now(), siteID)
	return err
}

// FindingState is what Lighthouse remembers about a finding of a site.
type FindingState struct {
	Key        string
	FirstSeen  int64
	Decision   string // "", accepted, irrelevant or confirmed
	AcceptedAt int64  // time of the decision
	AcceptedBy string
	Note       string
	// Basis: for findings that list files, the files the decision was made for.
	Basis string
}

// FindingStates returns the remembered findings of a site by key.
func (s *Store) FindingStates(siteID string) (map[string]FindingState, error) {
	rows, err := s.db.Query(`SELECT key, first_seen, decision, accepted_at, accepted_by, note, basis FROM site_findings WHERE site_id=?`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FindingState{}
	for rows.Next() {
		var f FindingState
		if err := rows.Scan(&f.Key, &f.FirstSeen, &f.Decision, &f.AcceptedAt, &f.AcceptedBy, &f.Note, &f.Basis); err != nil {
			return nil, err
		}
		out[f.Key] = f
	}
	return out, rows.Err()
}

// SyncFindingStates remembers new findings and forgets the ones that are gone, including
// their acceptance: a finding that comes back is new again.
func (s *Store) SyncFindingStates(siteID string, keys []string) error {
	return s.tx(func(tx *sql.Tx) error {
		keep := map[string]bool{}
		for _, k := range keys {
			keep[k] = true
			if _, err := tx.Exec(`INSERT OR IGNORE INTO site_findings(site_id, key, first_seen) VALUES(?,?,?)`, siteID, k, now()); err != nil {
				return err
			}
		}
		rows, err := tx.Query(`SELECT key FROM site_findings WHERE site_id=?`, siteID)
		if err != nil {
			return err
		}
		var gone []string
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				rows.Close()
				return err
			}
			if !keep[k] {
				gone = append(gone, k)
			}
		}
		rows.Close()
		for _, k := range gone {
			if _, err := tx.Exec(`DELETE FROM site_findings WHERE site_id=? AND key=?`, siteID, k); err != nil {
				return err
			}
		}
		return nil
	})
}

// DecideFinding stores the decision about a finding of a site; an empty decision opens it again.
func (s *Store) DecideFinding(siteID, key, decision, by, note, basis string) error {
	at := now()
	if decision == "" {
		at, by, note, basis = 0, "", "", ""
	}
	res, err := s.db.Exec(`UPDATE site_findings SET decision=?, accepted_at=?, accepted_by=?, note=?, basis=? WHERE site_id=? AND key=?`, decision, at, by, note, basis, siteID, key)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// WPOrgStatus is what WordPress.org says about a plugin: when it was last updated and
// whether it has been closed.
type WPOrgStatus struct {
	Slug        string
	LastUpdated int64
	Closed      bool
	Reason      string
	CheckedAt   int64
}

// WPOrgStatuses returns the known states by slug.
func (s *Store) WPOrgStatuses() (map[string]WPOrgStatus, error) {
	rows, err := s.db.Query(`SELECT slug, last_updated, closed, reason, checked_at FROM wporg_status`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]WPOrgStatus{}
	for rows.Next() {
		var w WPOrgStatus
		if err := rows.Scan(&w.Slug, &w.LastUpdated, &w.Closed, &w.Reason, &w.CheckedAt); err != nil {
			return nil, err
		}
		out[w.Slug] = w
	}
	return out, rows.Err()
}

// SaveWPOrgStatus stores the state of a plugin on WordPress.org.
func (s *Store) SaveWPOrgStatus(w WPOrgStatus) error {
	_, err := s.db.Exec(`INSERT INTO wporg_status(slug, last_updated, closed, reason, checked_at) VALUES(?,?,?,?,?)
		ON CONFLICT(slug) DO UPDATE SET last_updated=excluded.last_updated, closed=excluded.closed, reason=excluded.reason, checked_at=excluded.checked_at`,
		w.Slug, w.LastUpdated, w.Closed, w.Reason, now())
	return err
}

// WPOrgSlugs lists the slugs of all plugins on sites of this instance that are not from the
// own repository: those known to come from WordPress.org and those of unknown origin.
func (s *Store) WPOrgSlugs() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT p.slug FROM site_plugins p JOIN sites s ON s.id=p.site_id WHERE p.source IN ('wporg','other') AND s.remote_id=0 ORDER BY p.slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		out = append(out, slug)
	}
	return out, rows.Err()
}

// VulnSlugs returns the plugins of the own sites that come from WordPress.org. Only these
// are looked up in the vulnerability database.
func (s *Store) VulnSlugs() ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT p.slug FROM site_plugins p JOIN sites s ON s.id=p.site_id WHERE p.source='wporg' AND s.remote_id=0 ORDER BY p.slug`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		out = append(out, slug)
	}
	return out, rows.Err()
}

// PluginVulnCheck says when a plugin was last looked up and whether that failed.
type PluginVulnCheck struct {
	CheckedAt int64
	Failed    bool
}

// PluginVulnChecks returns the lookups by slug.
func (s *Store) PluginVulnChecks() (map[string]PluginVulnCheck, error) {
	rows, err := s.db.Query(`SELECT slug, checked_at, failed FROM plugin_vuln_checks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PluginVulnCheck{}
	for rows.Next() {
		var slug string
		var c PluginVulnCheck
		if err := rows.Scan(&slug, &c.CheckedAt, &c.Failed); err != nil {
			return nil, err
		}
		out[slug] = c
	}
	return out, rows.Err()
}

// PluginVulns returns the stored vulnerabilities by slug, each as the JSON it was saved with.
func (s *Store) PluginVulns() (map[string][]string, error) {
	rows, err := s.db.Query(`SELECT slug, data FROM plugin_vulns ORDER BY slug, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var slug, data string
		if err := rows.Scan(&slug, &data); err != nil {
			return nil, err
		}
		out[slug] = append(out[slug], data)
	}
	return out, rows.Err()
}

// SavePluginVulns replaces what is known about a plugin and notes the lookup. It reports
// whether the stored entries changed.
func (s *Store) SavePluginVulns(slug string, byID map[string]string, at int64) (bool, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	old := map[string]string{}
	rows, err := tx.Query(`SELECT id, data FROM plugin_vulns WHERE slug=?`, slug)
	if err != nil {
		return false, err
	}
	for rows.Next() {
		var id, data string
		if err := rows.Scan(&id, &data); err != nil {
			rows.Close()
			return false, err
		}
		old[id] = data
	}
	rows.Close()
	changed := len(old) != len(byID)
	for id, data := range byID {
		if old[id] != data {
			changed = true
		}
	}
	if changed {
		if _, err := tx.Exec(`DELETE FROM plugin_vulns WHERE slug=?`, slug); err != nil {
			return false, err
		}
		for id, data := range byID {
			if _, err := tx.Exec(`INSERT INTO plugin_vulns(slug, id, data) VALUES(?,?,?)`, slug, id, data); err != nil {
				return false, err
			}
		}
	}
	if _, err := tx.Exec(`INSERT INTO plugin_vuln_checks(slug, checked_at, failed) VALUES(?,?,0)
		ON CONFLICT(slug) DO UPDATE SET checked_at=excluded.checked_at, failed=0`, slug, at); err != nil {
		return false, err
	}
	return changed, tx.Commit()
}

// MarkPluginVulnFailed notes a lookup that did not work; what is stored stays.
func (s *Store) MarkPluginVulnFailed(slug string, at int64) {
	s.db.Exec(`INSERT INTO plugin_vuln_checks(slug, checked_at, failed) VALUES(?,?,1)
		ON CONFLICT(slug) DO UPDATE SET checked_at=excluded.checked_at, failed=1`, slug, at)
}

// PrunePluginVulns drops what is stored about plugins no longer in the list. It reports
// whether vulnerabilities were removed.
func (s *Store) PrunePluginVulns(keep []string) bool {
	known := map[string]bool{}
	for _, k := range keep {
		known[k] = true
	}
	checks, _ := s.PluginVulnChecks()
	removed := false
	for slug := range checks {
		if known[slug] {
			continue
		}
		if res, err := s.db.Exec(`DELETE FROM plugin_vulns WHERE slug=?`, slug); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				removed = true
			}
		}
		s.db.Exec(`DELETE FROM plugin_vuln_checks WHERE slug=?`, slug)
	}
	return removed
}

// ClearPluginVulns forgets everything read from the vulnerability database.
func (s *Store) ClearPluginVulns() {
	s.db.Exec(`DELETE FROM plugin_vulns`)
	s.db.Exec(`DELETE FROM plugin_vuln_checks`)
}

// Advisory is a stored security advisory. Products and CVEs are JSON.
type Advisory struct {
	Name      string
	Title     string
	Severity  string
	Status    string
	Published int64
	Released  int64
	Summary   string
	URL       string
	CVEs      string
	Products  string
	FirstSeen int64
}

// Advisories returns the stored advisories, newest first.
func (s *Store) Advisories() ([]Advisory, error) {
	rows, err := s.db.Query(`SELECT name, title, severity, status, published, released, summary, url, cves, products, first_seen FROM advisories ORDER BY published DESC, name DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Advisory
	for rows.Next() {
		var a Advisory
		if err := rows.Scan(&a.Name, &a.Title, &a.Severity, &a.Status, &a.Published, &a.Released, &a.Summary, &a.URL, &a.CVEs, &a.Products, &a.FirstSeen); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AdvisoryPublished returns when the stored copy of an advisory was published, 0 if there is none.
func (s *Store) AdvisoryPublished(name string) int64 {
	var t int64
	s.db.QueryRow(`SELECT published FROM advisories WHERE name=?`, name).Scan(&t)
	return t
}

// SaveAdvisory stores an advisory; the time it was first seen is kept.
func (s *Store) SaveAdvisory(a Advisory) error {
	_, err := s.db.Exec(`INSERT INTO advisories(name, title, severity, status, published, released, summary, url, cves, products, first_seen) VALUES(?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(name) DO UPDATE SET title=excluded.title, severity=excluded.severity, status=excluded.status, published=excluded.published, released=excluded.released,
		summary=excluded.summary, url=excluded.url, cves=excluded.cves, products=excluded.products`,
		a.Name, a.Title, a.Severity, a.Status, a.Published, a.Released, a.Summary, a.URL, a.CVEs, a.Products, now())
	return err
}

// PurgeAdvisories removes advisories published before the given time and returns how many.
func (s *Store) PurgeAdvisories(before int64) int64 {
	res, err := s.db.Exec(`DELETE FROM advisories WHERE published<?`, before)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// ClearAdvisories removes all stored advisories.
func (s *Store) ClearAdvisories() {
	s.db.Exec(`DELETE FROM advisories`)
}

// PluginNames lists the distinct plugins installed on sites of this instance.
func (s *Store) PluginNames() ([][2]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT p.slug, p.name FROM site_plugins p JOIN sites s ON s.id=p.site_id WHERE s.remote_id=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var slug, name string
		if err := rows.Scan(&slug, &name); err != nil {
			return nil, err
		}
		out = append(out, [2]string{slug, name})
	}
	return out, rows.Err()
}

// SetFindingBasis records the files a decision about a finding rests on.
func (s *Store) SetFindingBasis(siteID, key, basis string) {
	s.db.Exec(`UPDATE site_findings SET basis=? WHERE site_id=? AND key=?`, basis, siteID, key)
}

// ScanException leaves a file out of a finding of the file check. An empty SiteID applies to all sites.
type ScanException struct {
	ID        int64  `json:"id"`
	SiteID    string `json:"site_id"`
	SiteName  string `json:"site_name"`
	Key       string `json:"key"`
	Path      string `json:"path"`
	CreatedBy string `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
	// Note: why the files are fine as they are.
	Note string `json:"note"`
}

// ScanExceptions lists all exceptions.
func (s *Store) ScanExceptions() ([]ScanException, error) {
	return s.scanExceptions(`SELECT e.id, e.site_id, COALESCE(si.name,''), e.key, e.path, e.created_by, e.created_at, e.note
		FROM scan_exceptions e LEFT JOIN sites si ON si.id=e.site_id ORDER BY e.path, e.id`)
}

// ScanExceptionsOf lists the exceptions that apply to a site: its own and those for all sites.
func (s *Store) ScanExceptionsOf(siteID string) ([]ScanException, error) {
	return s.scanExceptions(`SELECT e.id, e.site_id, COALESCE(si.name,''), e.key, e.path, e.created_by, e.created_at, e.note
		FROM scan_exceptions e LEFT JOIN sites si ON si.id=e.site_id WHERE e.site_id='' OR e.site_id=? ORDER BY e.path, e.id`, siteID)
}

func (s *Store) scanExceptions(query string, args ...any) ([]ScanException, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScanException{}
	for rows.Next() {
		var e ScanException
		if err := rows.Scan(&e.ID, &e.SiteID, &e.SiteName, &e.Key, &e.Path, &e.CreatedBy, &e.CreatedAt, &e.Note); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ScanExceptionsFor returns the excepted paths that apply to a site, by finding key.
func (s *Store) ScanExceptionsFor(siteID string) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	rows, err := s.db.Query(`SELECT key, path FROM scan_exceptions WHERE site_id='' OR site_id=?`, siteID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var key, path string
		if rows.Scan(&key, &path) != nil {
			continue
		}
		if out[key] == nil {
			out[key] = map[string]bool{}
		}
		out[key][path] = true
	}
	return out
}

// AddScanException stores an exception; one that exists already is kept as it is.
func (s *Store) AddScanException(e ScanException) error {
	res, err := s.db.Exec(`INSERT OR IGNORE INTO scan_exceptions(site_id, key, path, created_by, created_at, note) VALUES(?,?,?,?,?,?)`, e.SiteID, e.Key, e.Path, e.CreatedBy, now(), e.Note)
	if err != nil {
		return err
	}
	// The same exception again: a new reason replaces the old one.
	if n, _ := res.RowsAffected(); n == 0 && e.Note != "" {
		_, err = s.db.Exec(`UPDATE scan_exceptions SET note=? WHERE site_id=? AND key=? AND path=?`, e.Note, e.SiteID, e.Key, e.Path)
	}
	return err
}

// ScanException returns one exception.
func (s *Store) ScanException(id int64) (ScanException, error) {
	var e ScanException
	err := s.db.QueryRow(`SELECT id, site_id, key, path, created_by, created_at, note FROM scan_exceptions WHERE id=?`, id).Scan(&e.ID, &e.SiteID, &e.Key, &e.Path, &e.CreatedBy, &e.CreatedAt, &e.Note)
	if err == sql.ErrNoRows {
		return e, ErrNotFound
	}
	return e, err
}

// DeleteScanException removes an exception and returns what it was.
func (s *Store) DeleteScanException(id int64) (ScanException, error) {
	e, err := s.ScanException(id)
	if err != nil {
		return e, err
	}
	_, err = s.db.Exec(`DELETE FROM scan_exceptions WHERE id=?`, id)
	return e, err
}

// Foreign notes are what other Lighthouse instances of a site left on it. An instance may set
// one aside for itself: it then does not apply that note until the other instance changes it.
const (
	ForeignDecision  = "decision"
	ForeignException = "exception"
)

// ForeignIgnores returns, per kind and key, since when a foreign note is set aside.
func (s *Store) ForeignIgnores(siteID string) map[string]int64 {
	out := map[string]int64{}
	rows, err := s.db.Query(`SELECT kind, key, at FROM foreign_ignores WHERE site_id=?`, siteID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var kind, key string
		var at int64
		if rows.Scan(&kind, &key, &at) == nil {
			out[kind+"|"+key] = at
		}
	}
	return out
}

// IgnoreForeign sets a foreign note aside, up to the time it was made (the clock of the other
// instance); a later one applies again.
func (s *Store) IgnoreForeign(siteID, kind, key string, upTo int64) error {
	_, err := s.db.Exec(`INSERT INTO foreign_ignores(site_id, kind, key, at) VALUES(?,?,?,?) ON CONFLICT(site_id, kind, key) DO UPDATE SET at=MAX(at, excluded.at)`, siteID, kind, key, upTo)
	return err
}

// UnignoreForeign applies a foreign note again.
func (s *Store) UnignoreForeign(siteID, kind, key string) error {
	_, err := s.db.Exec(`DELETE FROM foreign_ignores WHERE site_id=? AND kind=? AND key=?`, siteID, kind, key)
	return err
}

// ResetSiteSecurity forgets the decisions and the exceptions of one site and every foreign note
// set aside; the findings themselves are evaluated again.
func (s *Store) ResetSiteSecurity(siteID string) (decisions, exceptions int, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE site_findings SET decision='', accepted_at=0, accepted_by='', note='', basis='' WHERE site_id=? AND decision<>''`, siteID)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		decisions = int(n)
		res, err = tx.Exec(`DELETE FROM scan_exceptions WHERE site_id=?`, siteID)
		if err != nil {
			return err
		}
		n, _ = res.RowsAffected()
		exceptions = int(n)
		_, err = tx.Exec(`DELETE FROM foreign_ignores WHERE site_id=?`, siteID)
		return err
	})
	return decisions, exceptions, err
}

// SiteExceptionsList lists the exceptions that belong to one site only.
func (s *Store) SiteExceptionsList(siteID string) []ScanException {
	list, _ := s.scanExceptions(`SELECT e.id, e.site_id, COALESCE(si.name,''), e.key, e.path, e.created_by, e.created_at, e.note
		FROM scan_exceptions e LEFT JOIN sites si ON si.id=e.site_id WHERE e.site_id=? ORDER BY e.id`, siteID)
	return list
}

// SetRemoteSkipped remembers which sites of a coupled instance are not listed because this
// instance reaches them directly.
func (s *Store) SetRemoteSkipped(remoteID int64, names []string) error {
	raw := ""
	if len(names) > 0 {
		b, _ := json.Marshal(names)
		raw = string(b)
	}
	_, err := s.db.Exec(`UPDATE remote_instances SET skipped=? WHERE id=?`, raw, remoteID)
	return err
}
