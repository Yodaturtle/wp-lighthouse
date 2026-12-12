package api

import (
	"encoding/csv"
	"lighthouse/internal/lang"
	"mime"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// csvCell defuses values a spreadsheet would run as a formula.
func csvCell(v string) string {
	if v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
		return "'" + v
	}
	return v
}

// writeCSV sends a table in the dialect spreadsheet programs open directly: UTF-8 with BOM, semicolons.
// The texts are in the language of the person who asked for it.
func writeCSV(c *reqCtx, nameKey string, header []string, rows [][]string) {
	w, l := c.w, c.language()
	name := l.T(nameKey, nil)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + "-" + time.Now().Format("2006-01-02") + ".csv"}))
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte{0xEF, 0xBB, 0xBF})
	cw := csv.NewWriter(w)
	cw.Comma, cw.UseCRLF = ';', true
	for i := range header {
		header[i] = l.Render(header[i])
	}
	cw.Write(header)
	for _, row := range rows {
		for i := range row {
			row[i] = csvCell(l.Render(row[i]))
		}
		cw.Write(row)
	}
	cw.Flush()
}

func stamp(l *lang.Language, ts int64) string {
	if ts <= 0 {
		return ""
	}
	return l.DateTime(time.Unix(ts, 0))
}

func yesNo(b bool) string {
	if b {
		return "@export.yes"
	}
	return "@export.no"
}

func (s *Server) visibleSites(c *reqCtx) ([]store.Site, error) {
	all, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, site := range all {
		if c.grants.On(site) >= auth.LevelRead {
			out = append(out, site)
		}
	}
	return out, nil
}

func (s *Server) exportSites(c *reqCtx) (any, error) {
	sites, err := s.visibleSites(c)
	if err != nil {
		return nil, err
	}
	status := map[string]string{"pending": "@export.status_pending", "unconfirmed": "@export.status_unconfirmed", "paired": "@export.status_paired", "disconnected": "@export.status_disconnected"}
	frontend := map[string]string{"up": "@export.up", "down": "@export.down"}
	channel := map[string]string{"test": "@export.channel_test", "stable": "@export.channel_stable"}
	rows := [][]string{}
	for _, si := range sites {
		rows = append(rows, []string{
			si.Name, si.URL, si.GroupName, channel[si.Channel], status[si.Status], si.WPVersion, si.CoreUpdate, si.PHPVersion, si.ConnectorVersion,
			strconv.Itoa(si.PluginCount), strconv.Itoa(si.UpdateCount), strconv.Itoa(si.Translations), stamp(c.language(), si.LastSeenAt), si.LastError,
			frontend[si.HTTPState], stamp(c.language(), si.HTTPCheckedAt), stamp(c.language(), si.CertExpiresAt), si.RemoteName, si.Notes,
		})
	}
	writeCSV(c, "export.file_sites", []string{
		"@export.name", "@export.address", "@export.group", "@export.channel", "@export.status", "WordPress", "@export.core_update", "PHP", "Connector",
		"@export.plugins", "@export.updates", "@export.translations", "@export.last_seen", "@export.last_error",
		"@export.frontend", "@export.frontend_checked", "@export.cert_until", "@export.instance", "@export.notes",
	}, rows)
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.export_sites")
	return nil, errHandled
}

func (s *Server) exportPlugins(c *reqCtx) (any, error) {
	sites, err := s.visibleSites(c)
	if err != nil {
		return nil, err
	}
	names := map[string]store.Site{}
	for _, si := range sites {
		names[si.ID] = si
	}
	plugins, err := s.app.Store.AllSitePlugins()
	if err != nil {
		return nil, err
	}
	source := map[string]string{"repository": "@export.source_repository", "wporg": "WordPress.org", "other": "@export.source_other", app.SourceForeign: "@export.source_foreign"}
	rows := [][]string{}
	for _, p := range plugins {
		si, ok := names[p.SiteID]
		if !ok {
			continue
		}
		src := source[p.Source]
		if src == "" {
			src = p.Source
		}
		rows = append(rows, []string{si.Name, si.GroupName, p.Name, p.Slug, p.Version, yesNo(p.Active), p.UpdateVersion, src})
	}
	writeCSV(c, "export.file_plugins", []string{"@export.site", "@export.group", "Plugin", "@export.slug", "Version", "@export.active", "@export.update_to", "@export.source"}, rows)
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.export_plugins")
	return nil, errHandled
}

func (s *Server) exportAudit(c *reqCtx) (any, error) {
	entries, _, err := s.app.Store.AuditQuery(auditFilter(c), 50000, 0)
	if err != nil {
		return nil, err
	}
	rows := [][]string{}
	for _, e := range entries {
		rows = append(rows, []string{c.language().DateTimeSeconds(time.Unix(e.TS, 0)), e.Actor, e.IP, e.Action, e.Target, e.Detail})
	}
	writeCSV(c, "export.file_audit", []string{"@export.time", "@export.user", "@export.ip", "@export.action", "@export.target", "@export.detail"}, rows)
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.export_log")
	return nil, errHandled
}
