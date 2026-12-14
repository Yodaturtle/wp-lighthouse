package store

import "database/sql"

// PluginPeriod is the time one version of a plugin was installed on a site, as far as the
// inventories show it.
type PluginPeriod struct {
	SiteID  string `json:"site_id"`
	File    string `json:"file"`
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// SeenAt is the inventory that first showed the version.
	SeenAt int64 `json:"seen_at"`
	// AfterAt is the inventory before, which did not show the version yet; 0 when there was none.
	AfterAt int64 `json:"after_at"`
	// FilesAt is when the files were last replaced, as the site reports it; 0 when unknown.
	FilesAt int64 `json:"files_at"`
	// Baseline marks what was already installed when the recording began.
	Baseline bool `json:"baseline"`
	// EndedAt is the inventory that no longer showed the version; 0 while it is installed.
	EndedAt int64  `json:"ended_at"`
	Ended   string `json:"ended"` // "updated" or "removed"
}

// replaceSitePlugins stores the plugin list of an inventory and carries the history on: a new
// plugin or version opens a period, a version that is gone closes its period. previous is
// the inventory before this one. The time of the files only counts when it fits between the
// two: files written before an inventory that did not show them yet were not written then.
func replaceSitePlugins(tx *sql.Tx, siteID string, plugins []SitePlugin, previous int64) error {
	at := now()
	// The clocks of the site and of this instance may differ a little.
	const tolerance = 300
	plausible := func(t, after, seen int64) int64 {
		if t <= 0 || t > seen+tolerance || (after > 0 && t < after-tolerance) {
			return 0
		}
		return t
	}
	type open struct {
		id      int64
		version string
		filesAt int64
		afterAt int64
		seenAt  int64
	}
	current := map[string]open{}
	rows, err := tx.Query(`SELECT id, file, version, files_at, after_at, seen_at FROM site_plugin_history WHERE site_id=? AND ended_at=0`, siteID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var o open
		var file string
		if err := rows.Scan(&o.id, &file, &o.version, &o.filesAt, &o.afterAt, &o.seenAt); err != nil {
			rows.Close()
			return err
		}
		current[file] = o
	}
	rows.Close()
	var recorded int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM site_plugin_history WHERE site_id=?`, siteID).Scan(&recorded); err != nil {
		return err
	}
	// The first inventory of a site shows what is there, not what was just installed.
	baseline := recorded == 0
	if baseline {
		previous = 0
	}

	if _, err := tx.Exec(`DELETE FROM site_plugins WHERE site_id=?`, siteID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, p := range plugins {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO site_plugins(site_id,file,slug,name,version,active,update_version,source,modified_at,uri) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			siteID, p.File, p.Slug, p.Name, p.Version, p.Active, p.UpdateVersion, p.Source, p.ModifiedAt, p.URI); err != nil {
			return err
		}
		if seen[p.File] {
			continue
		}
		seen[p.File] = true
		o, known := current[p.File]
		switch {
		case known && o.version == p.Version:
			// The site may only now be able to say when the files were written.
			if filesAt := plausible(p.ModifiedAt, o.afterAt, o.seenAt); o.filesAt == 0 && filesAt != 0 {
				if _, err := tx.Exec(`UPDATE site_plugin_history SET files_at=? WHERE id=?`, filesAt, o.id); err != nil {
					return err
				}
			}
			continue
		case known:
			if _, err := tx.Exec(`UPDATE site_plugin_history SET ended_at=?, ended='updated' WHERE id=?`, at, o.id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO site_plugin_history(site_id, file, slug, name, version, seen_at, after_at, files_at, baseline) VALUES(?,?,?,?,?,?,?,?,?)`,
			siteID, p.File, p.Slug, p.Name, p.Version, at, previous, plausible(p.ModifiedAt, previous, at), baseline && !known); err != nil {
			return err
		}
	}
	for file, o := range current {
		if !seen[file] {
			if _, err := tx.Exec(`UPDATE site_plugin_history SET ended_at=?, ended='removed' WHERE id=?`, at, o.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// PluginHistory lists the periods of a plugin on all sites, the latest first.
func (s *Store) PluginHistory(slug string) ([]PluginPeriod, error) {
	return queryAll(s.db, func(r *sql.Rows) (PluginPeriod, error) {
		var p PluginPeriod
		err := r.Scan(&p.SiteID, &p.File, &p.Slug, &p.Name, &p.Version, &p.SeenAt, &p.AfterAt, &p.FilesAt, &p.Baseline, &p.EndedAt, &p.Ended)
		return p, err
	}, `SELECT site_id, file, slug, name, version, seen_at, after_at, files_at, baseline, ended_at, ended FROM site_plugin_history WHERE slug=? ORDER BY seen_at DESC, id DESC`, slug)
}

// ThemeHistory lists the periods of a theme on all sites, the latest first, in the form of the plugin history.
func (s *Store) ThemeHistory(slug string) ([]PluginPeriod, error) {
	return queryAll(s.db, func(r *sql.Rows) (PluginPeriod, error) {
		var p PluginPeriod
		err := r.Scan(&p.SiteID, &p.Slug, &p.Name, &p.Version, &p.SeenAt, &p.AfterAt, &p.Baseline, &p.EndedAt, &p.Ended)
		return p, err
	}, `SELECT site_id, slug, name, version, seen_at, after_at, baseline, ended_at, ended FROM site_version_history WHERE kind='theme' AND slug=? ORDER BY seen_at DESC, id DESC`, slug)
}

// PruneHistory deletes what the history holds about the time before the given moment: the
// closed periods of plugins and versions and the findings that were gone by then.
func (s *Store) PruneHistory(before int64) (int64, error) {
	var total int64
	for _, q := range []string{
		`DELETE FROM site_plugin_history WHERE ended_at<>0 AND ended_at<?`,
		`DELETE FROM site_version_history WHERE ended_at<>0 AND ended_at<?`,
		`DELETE FROM site_finding_history WHERE ended_at<?`,
	} {
		res, err := s.db.Exec(q, before)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// Kinds of entries in the version history of a site.
const (
	VersionWordPress = "wordpress"
	VersionPHP       = "php"
	VersionTheme     = "theme"
)

// VersionPeriod is the time one version of WordPress, PHP or a theme ran on a site, as far
// as the inventories show it.
type VersionPeriod struct {
	SiteID  string `json:"site_id,omitempty"`
	Kind    string `json:"kind"`
	Slug    string `json:"slug"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// SeenAt is the inventory that first showed the version, AfterAt the one before.
	SeenAt  int64 `json:"seen_at"`
	AfterAt int64 `json:"after_at"`
	// FilesAt is when the files of a plugin were last replaced, as the site reports it; 0 when unknown.
	FilesAt int64 `json:"files_at"`
	// Baseline marks what was already there when the recording began.
	Baseline bool `json:"baseline"`
	// EndedAt is the inventory that no longer showed the version; 0 while it runs.
	EndedAt int64  `json:"ended_at"`
	Ended   string `json:"ended"` // "updated" or "removed"
}

// trackVersions carries the version history of a site on: a new version opens a period, one
// that is gone closes its period. previous is the inventory before this one. An entry without
// a version is left out, so a report that says nothing about PHP does not end its period.
func trackVersions(tx *sql.Tx, siteID string, items []VersionPeriod, previous int64) error {
	at := now()
	type open struct {
		id      int64
		version string
	}
	current := map[string]open{}
	rows, err := tx.Query(`SELECT id, kind, slug, version FROM site_version_history WHERE site_id=? AND ended_at=0`, siteID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var o open
		var kind, slug string
		if err := rows.Scan(&o.id, &kind, &slug, &o.version); err != nil {
			rows.Close()
			return err
		}
		current[kind+"\x00"+slug] = o
	}
	rows.Close()
	var recorded int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM site_version_history WHERE site_id=?`, siteID).Scan(&recorded); err != nil {
		return err
	}
	baseline := recorded == 0
	if baseline {
		previous = 0
	}
	seen := map[string]bool{}
	for _, it := range items {
		key := it.Kind + "\x00" + it.Slug
		if it.Version == "" {
			// Nothing said about it: the open period stays as it is.
			seen[key] = true
			continue
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		o, known := current[key]
		if known && o.version == it.Version {
			continue
		}
		if known {
			if _, err := tx.Exec(`UPDATE site_version_history SET ended_at=?, ended='updated' WHERE id=?`, at, o.id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO site_version_history(site_id, kind, slug, name, version, seen_at, after_at, baseline) VALUES(?,?,?,?,?,?,?,?)`,
			siteID, it.Kind, it.Slug, it.Name, it.Version, at, previous, baseline && !known); err != nil {
			return err
		}
	}
	for key, o := range current {
		if !seen[key] {
			if _, err := tx.Exec(`UPDATE site_version_history SET ended_at=?, ended='removed' WHERE id=?`, at, o.id); err != nil {
				return err
			}
		}
	}
	return nil
}

// versionItems is what an inventory says about WordPress, PHP and the themes of a site.
func versionItems(wp, php string, themes []SiteTheme) []VersionPeriod {
	items := []VersionPeriod{
		{Kind: VersionWordPress, Name: "WordPress", Version: wp},
		{Kind: VersionPHP, Name: "PHP", Version: php},
	}
	for _, t := range themes {
		items = append(items, VersionPeriod{Kind: VersionTheme, Slug: t.Slug, Name: t.Name, Version: t.Version})
	}
	return items
}

// VersionHistory lists the version periods of a site, the latest first.
func (s *Store) VersionHistory(siteID string) ([]VersionPeriod, error) {
	return queryAll(s.db, func(r *sql.Rows) (VersionPeriod, error) {
		var p VersionPeriod
		err := r.Scan(&p.Kind, &p.Slug, &p.Name, &p.Version, &p.SeenAt, &p.AfterAt, &p.Baseline, &p.EndedAt, &p.Ended)
		return p, err
	}, `SELECT kind, slug, name, version, seen_at, after_at, baseline, ended_at, ended FROM site_version_history WHERE site_id=? ORDER BY seen_at DESC, id DESC`, siteID)
}

// VersionPlugin marks the periods of plugins in the version history of a site.
const VersionPlugin = "plugin"

// SiteVersions lists everything the history knows about a site, the latest first: the
// versions of WordPress, PHP and the themes, and those of the plugins.
func (s *Store) SiteVersions(siteID string) ([]VersionPeriod, error) {
	out, err := s.VersionHistory(siteID)
	if err != nil {
		return nil, err
	}
	plugins, err := queryAll(s.db, func(r *sql.Rows) (VersionPeriod, error) {
		p := VersionPeriod{Kind: VersionPlugin}
		err := r.Scan(&p.Slug, &p.Name, &p.Version, &p.SeenAt, &p.AfterAt, &p.FilesAt, &p.Baseline, &p.EndedAt, &p.Ended)
		return p, err
	}, `SELECT slug, name, version, seen_at, after_at, files_at, baseline, ended_at, ended FROM site_plugin_history WHERE site_id=? ORDER BY seen_at DESC, id DESC`, siteID)
	if err != nil {
		return nil, err
	}
	return append(out, plugins...), nil
}

// GoneFinding is a finding of a site that is no longer reported.
type GoneFinding struct {
	ID        int64  `json:"id"`
	SiteID    string `json:"site_id,omitempty"`
	Key       string `json:"key"`
	Title     string `json:"title"`
	Severity  string `json:"severity"`
	Source    string `json:"source,omitempty"`
	Ref       string `json:"ref,omitempty"`
	Detail    string `json:"detail,omitempty"`
	URL       string `json:"url,omitempty"`
	Published int64  `json:"published,omitempty"`
	// Since is when the finding was first seen, EndedAt when it was gone.
	Since   int64 `json:"since"`
	EndedAt int64 `json:"ended_at"`
	// Reason says why it is gone, Decision what had been decided about it.
	Reason   string `json:"reason"`
	Decision string `json:"decision,omitempty"`
	// Fixed tells a finding that was dealt with from one that merely no longer applies. It is
	// derived from the reason when the entry is shown.
	Fixed bool `json:"fixed"`
}

// AddGoneFindings notes findings that are no longer reported.
func (s *Store) AddGoneFindings(siteID string, gone []GoneFinding) error {
	if len(gone) == 0 {
		return nil
	}
	return s.tx(func(tx *sql.Tx) error {
		for _, g := range gone {
			if _, err := tx.Exec(`INSERT INTO site_finding_history(site_id, key, title, severity, source, ref, detail, url, published, first_seen, ended_at, reason, decision) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				siteID, g.Key, g.Title, g.Severity, g.Source, g.Ref, g.Detail, g.URL, g.Published, g.Since, g.EndedAt, g.Reason, g.Decision); err != nil {
				return err
			}
		}
		return nil
	})
}

// ReplaceGoneFindings sets the history of the findings of a site to the given entries; a copy of
// a site of a coupled instance takes over the history the owning instance keeps.
func (s *Store) ReplaceGoneFindings(siteID string, gone []GoneFinding) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM site_finding_history WHERE site_id=?`, siteID); err != nil {
			return err
		}
		for _, g := range gone {
			if _, err := tx.Exec(`INSERT INTO site_finding_history(site_id, key, title, severity, source, ref, detail, url, published, first_seen, ended_at, reason, decision, fixed) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				siteID, g.Key, g.Title, g.Severity, g.Source, g.Ref, g.Detail, g.URL, g.Published, g.Since, g.EndedAt, g.Reason, g.Decision, g.Fixed); err != nil {
				return err
			}
		}
		return nil
	})
}

func scanGoneFinding(r *sql.Rows) (GoneFinding, error) {
	var g GoneFinding
	err := r.Scan(&g.ID, &g.SiteID, &g.Key, &g.Title, &g.Severity, &g.Source, &g.Ref, &g.Detail, &g.URL, &g.Published, &g.Since, &g.EndedAt, &g.Reason, &g.Decision, &g.Fixed)
	return g, err
}

const goneFindingCols = `id, site_id, key, title, severity, source, ref, detail, url, published, first_seen, ended_at, reason, decision, fixed`

// GoneFindings lists the findings of a site that are no longer reported, the latest first.
func (s *Store) GoneFindings(siteID string) ([]GoneFinding, error) {
	return queryAll(s.db, scanGoneFinding, `SELECT `+goneFindingCols+` FROM site_finding_history WHERE site_id=? ORDER BY ended_at DESC, id DESC`, siteID)
}

// AllGoneFindings returns the findings that are no longer reported by site ID.
func (s *Store) AllGoneFindings() (map[string][]GoneFinding, error) {
	all, err := queryAll(s.db, scanGoneFinding, `SELECT `+goneFindingCols+` FROM site_finding_history ORDER BY ended_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	out := map[string][]GoneFinding{}
	for _, g := range all {
		out[g.SiteID] = append(out[g.SiteID], g)
	}
	return out, nil
}

// SetSiteInventoryHours stores the own inventory period of a site.
func (s *Store) SetSiteInventoryHours(id string, hours int) error {
	_, err := s.db.Exec(`UPDATE sites SET inventory_hours=? WHERE id=?`, hours, id)
	if err == nil {
		s.changed("sites")
	}
	return err
}
