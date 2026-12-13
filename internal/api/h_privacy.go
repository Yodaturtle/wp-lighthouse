package api

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/pdfdoc"
	"lighthouse/internal/privacy"
)

// ---- retention and privacy report ---------------------------------------------

// settingsRetention stores how long the action log and finished jobs are kept. Shorter
// periods delete entries with the next clean-up, so the change needs a fresh sign-in.
func (s *Server) settingsRetention(c *reqCtx) (any, error) {
	in := s.app.Retention()
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	if err := s.app.SaveRetention(in); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.retention", "", lang.Ref("auditlog.settings_retention", nil))
	return s.app.Retention(), nil
}

// privacyReport returns the privacy report of this application: the structure itself and
// laid out for the interface. It describes kinds of data and the settings in force, never
// the data of a person.
func (s *Server) privacyReport(c *reqCtx) (any, error) {
	report, view, err := s.app.OwnPrivacyView()
	if err != nil {
		return nil, err
	}
	return map[string]any{"report": report, "view": view}, nil
}

// privacyFile is the name of an exported report: "<report word>-<application>-<day>".
func privacyFile(application, created, ext string) string {
	day := time.Now().Format("2006-01-02")
	if t, err := time.Parse(time.RFC3339, created); err == nil {
		day = t.Format("2006-01-02")
	}
	return lang.T("privacy.file_name", nil) + "-" + fileWord(application) + "-" + day + "." + ext
}

// privacyExport sends the privacy report as a Markdown document.
func (s *Server) privacyExport(c *reqCtx) (any, error) {
	report, err := s.app.PrivacyReport()
	if err != nil {
		return nil, err
	}
	c.w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	c.w.Header().Set("Content-Disposition", `attachment; filename="`+privacyFile("WP Lighthouse", report.Created, "md")+`"`)
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.Write([]byte(privacy.Markdown(report, time.Local)))
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.privacy_export")
	return nil, errHandled
}

// privacyExportJSON sends the privacy report in its machine-readable form.
func (s *Server) privacyExportJSON(c *reqCtx) (any, error) {
	report, err := s.app.PrivacyReport()
	if err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return nil, err
	}
	c.w.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.w.Header().Set("Content-Disposition", `attachment; filename="`+privacyFile("WP Lighthouse", report.Created, "json")+`"`)
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.Write(raw)
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.privacy_export")
	return nil, errHandled
}

// privacyExportPDF sends the privacy report as a PDF document.
func (s *Server) privacyExportPDF(c *reqCtx) (any, error) {
	report, err := s.app.PrivacyReport()
	if err != nil {
		return nil, err
	}
	if err := sendPDF(c, privacy.Document(report, time.Local), privacyFile("WP Lighthouse", report.Created, "pdf")); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "export", "", "@auditlog.privacy_export_pdf")
	return nil, errHandled
}

// sitePrivacyRaw passes the privacy reports of a site on to a coupled instance, as the site
// hands them out.
func (s *Server) sitePrivacyRaw(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	data, err := s.app.SitePrivacyRaw(c.r.Context(), site, c.actor())
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// sitePrivacyPDF sends the privacy reports that the plugins of a site show, of one plugin
// (query slug) or of all, as a PDF document. It reads the settings forms like the settings
// view does and needs the same rights.
func (s *Server) sitePrivacyPDF(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	slug := c.r.URL.Query().Get("slug")
	doc, err := s.app.SitePrivacyDocument(c.r.Context(), site, slug, c.actor())
	if err != nil {
		return nil, err
	}
	name := lang.T("privacy.file_name_site", nil) + "-" + fileWord(site.Name)
	if slug != "" {
		name += "-" + fileWord(slug)
	}
	name += "-" + time.Now().Format("2006-01-02") + ".pdf"
	if err := sendPDF(c, doc, name); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.privacy_export", site.Name, "@auditlog.site_privacy_export")
	return nil, errHandled
}

// sitePrivacyReports lists the privacy reports of the plugins of a site as read last. Reports
// that were never read or are older than a day are read first.
func (s *Server) sitePrivacyReports(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	return s.app.SitePrivacyReports(c.r.Context(), site, c.actor())
}

// sitePrivacyReport returns one stored privacy report of a site laid out for the interface.
func (s *Server) sitePrivacyReport(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	return s.app.PrivacyContent(site.ID, c.r.URL.Query().Get("slug"))
}

// sendPDF renders a document and sends it as a download.
func sendPDF(c *reqCtx, doc pdfdoc.Document, name string) error {
	var b bytes.Buffer
	if err := pdfdoc.Write(&b, doc); err != nil {
		return err
	}
	c.w.Header().Set("Content-Type", "application/pdf")
	c.w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.Write(b.Bytes())
	return nil
}

var fileUnsafe = regexp.MustCompile(`[^a-z0-9]+`)

// fileWord turns a name into a part of a file name: lower case letters, digits and dashes.
func fileWord(s string) string {
	s = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(strings.ToLower(s))
	s = strings.Trim(fileUnsafe.ReplaceAllString(s, "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if s == "" {
		return lang.T("formats.file_site", nil)
	}
	return s
}

// privacyCenter returns the privacy area: the report of this instance and what is known of
// the reports of the plugins of all sites.
func (s *Server) privacyCenter(c *reqCtx) (any, error) {
	return s.app.PrivacyOverview()
}

// privacyCenterReport returns one report laid out in sections: of this instance without a
// site, otherwise of a plugin of a site as read last.
func (s *Server) privacyCenterReport(c *reqCtx) (any, error) {
	q := c.r.URL.Query()
	siteID, slug := q.Get("site"), q.Get("slug")
	if siteID == "" {
		_, view, err := s.app.OwnPrivacyView()
		return view, err
	}
	return s.app.PrivacyContent(siteID, slug)
}

// privacyCenterExport puts the chosen reports into one PDF document.
func (s *Server) privacyCenterExport(c *reqCtx) (any, error) {
	var in struct {
		Own   bool              `json:"own"`
		Picks []app.PrivacyPick `json:"picks"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if len(in.Picks) > 5000 {
		return nil, app.Invalid("errors.privacy_too_many")
	}
	doc, err := s.app.PrivacyExport(in.Own, in.Picks)
	if err != nil {
		return nil, err
	}
	name := lang.T("privacy.file_name_center", nil) + "-" + time.Now().Format("2006-01-02") + ".pdf"
	if err := sendPDF(c, doc, name); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "export", "", lang.Ref("auditlog.privacy_center_export", lang.Params{"count": len(in.Picks)}))
	return nil, errHandled
}

// siteGDPR returns the privacy report of a whole site; with refresh=1 the reports of its
// plugins are read anew first.
func (s *Server) siteGDPR(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	return s.app.SiteGDPR(c.r.Context(), site, c.actor(), c.r.URL.Query().Get("refresh") == "1")
}

// siteGDPRExport sends the privacy report of a whole site as PDF or Markdown.
func (s *Server) siteGDPRExport(format string) func(c *reqCtx) (any, error) {
	return func(c *reqCtx) (any, error) {
		site, err := s.loadSite(c, auth.LevelManage)
		if err != nil {
			return nil, err
		}
		doc, err := s.app.SiteGDPRDocument(c.r.Context(), site, c.actor())
		if err != nil {
			return nil, err
		}
		name := lang.T("gdpr.file_name", nil) + "-" + fileWord(site.Name) + "-" + time.Now().Format("2006-01-02")
		if format == "pdf" {
			if err := sendPDF(c, doc, name+".pdf"); err != nil {
				return nil, err
			}
		} else {
			c.w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			c.w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.md"`)
			c.w.Header().Set("Cache-Control", "no-store")
			c.w.Write([]byte(pdfdoc.Markdown(doc)))
		}
		s.app.Store.Audit(c.actor(), c.ip, "site.privacy_export", site.Name, "@auditlog.site_gdpr_export")
		return nil, errHandled
	}
}
