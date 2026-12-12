package api

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"net/http"
	"strings"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/store"
)

// securityOverview lists the findings of all sites the caller may see.
func (s *Server) securityOverview(c *reqCtx) (any, error) {
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	states, err := s.app.Store.AllSiteSecurity()
	if err != nil {
		return nil, err
	}
	type entry struct {
		ID          string              `json:"id"`
		Name        string              `json:"name"`
		GroupName   string              `json:"group_name"`
		RemoteName  string              `json:"remote_name"`
		Level       int                 `json:"level"`
		Findings    json.RawMessage     `json:"findings"`
		Passed      int                 `json:"passed"`
		PassedList  json.RawMessage     `json:"passed_list"`
		Covered     json.RawMessage     `json:"covered"`
		ProbeAt     int64               `json:"probe_at"`
		ScanAt      int64               `json:"scan_at"`
		EvaluatedAt int64               `json:"evaluated_at"`
		Gone        []store.GoneFinding `json:"gone"`
	}
	gone := s.app.AllGoneFindings()
	out := []entry{}
	for _, site := range sites {
		if !s.visible(c, site) || site.Status != "paired" {
			continue
		}
		st, ok := states[site.ID]
		findings := json.RawMessage("[]")
		if ok && json.Valid([]byte(st.Findings)) {
			findings = json.RawMessage(st.Findings)
		}
		list := func(raw string) json.RawMessage {
			if ok && raw != "" && json.Valid([]byte(raw)) {
				return json.RawMessage(raw)
			}
			return json.RawMessage("[]")
		}
		out = append(out, entry{ID: site.ID, Name: site.Name, GroupName: site.GroupName, RemoteName: site.RemoteName, Level: s.viewSite(c, site).Level,
			Findings: findings, Passed: st.Passed, PassedList: list(st.PassedList), Covered: list(st.Covered), ProbeAt: st.ProbeAt, ScanAt: st.ScanAt, EvaluatedAt: st.EvaluatedAt, Gone: gone[site.ID]})
	}
	return map[string]any{"sites": out}, nil
}

// siteSecurityCheck checks a site right away instead of waiting for the daily round.
func (s *Server) siteSecurityCheck(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	message, err := s.app.SecurityCheckNow(c.r.Context(), site, c.actor())
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.security_check", site.Name, "@auditlog.site_security_check")
	fresh, err := s.app.Store.Site(site.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message": message, "security": s.app.SiteSecurityView(site.ID), "site": s.viewSite(c, fresh)}, nil
}

func (s *Server) findingChange(c *reqCtx, accept bool) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Key  string `json:"key"`
		Note string `json:"note"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.AcceptFinding(site, in.Key, in.Note, c.actor(), accept); err != nil {
		return nil, err
	}
	action, detail := "site.finding_accept", lang.Ref("auditlog.finding_accepted", lang.Params{"key": in.Key})
	if !accept {
		action, detail = "site.finding_reopen", lang.Ref("auditlog.finding_reopened", lang.Params{"key": in.Key})
	}
	if accept && in.Note != "" {
		detail += " (" + in.Note + ")"
	}
	s.app.Store.Audit(c.actor(), c.ip, action, site.Name, detail)
	fresh, err := s.app.Store.Site(site.ID)
	if err != nil {
		return nil, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.site_gone")
	}
	return map[string]any{"security": s.app.SiteSecurityView(site.ID), "site": s.viewSite(c, fresh)}, nil
}

func (s *Server) siteFindingAccept(c *reqCtx) (any, error) { return s.findingChange(c, true) }
func (s *Server) siteFindingReopen(c *reqCtx) (any, error) { return s.findingChange(c, false) }

// siteFindingFix closes a finding with a protective switch of the connector.
func (s *Server) siteFindingFix(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Key string `json:"key"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	message, err := s.app.FixFinding(c.r.Context(), site, in.Key, c.actor())
	if err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "site.finding_fix_failed", site.Name, lang.Pair(in.Key, err.Error()))
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.finding_fix", site.Name, message)
	fresh, err := s.app.Store.Site(site.ID)
	if err != nil {
		return nil, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.site_gone")
	}
	return map[string]any{"message": message, "security": s.app.SiteSecurityView(site.ID), "site": s.viewSite(c, fresh)}, nil
}

// siteFindingDecide records a decision about a finding: the risk is accepted, the finding
// is not relevant, a check by hand is confirmed, or (empty) the finding is open again.
func (s *Server) siteFindingDecide(c *reqCtx) (any, error) {
	// A site of a coupled instance is decided there; the access must allow managing it.
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Key      string `json:"key"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.decide(c, site, in.Key, in.Decision, in.Note); err != nil {
		return nil, err
	}
	s.auditDecision(c, site.Name, in.Key, in.Decision, in.Note)
	fresh, err := s.app.Store.Site(site.ID)
	if err != nil {
		return nil, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.site_gone")
	}
	return map[string]any{"security": s.app.SiteSecurityView(site.ID), "site": s.viewSite(c, fresh)}, nil
}

// decide records a decision; for a site of a coupled instance that instance records it.
func (s *Server) decide(c *reqCtx, site store.Site, key, decision, note string) error {
	if site.RemoteID != 0 {
		return s.app.RemoteSecurity(c.r.Context(), site, "/security/decide", map[string]any{"key": key, "decision": decision, "note": note}, c.actor())
	}
	return s.app.DecideFinding(site, key, decision, note, c.actor())
}

var decisionLabels = map[string]string{app.DecisionAccepted: "@auditlog.decision_accepted", app.DecisionIrrelevant: "@auditlog.decision_irrelevant", app.DecisionConfirmed: "@auditlog.decision_confirmed", app.DecisionIntended: "@auditlog.decision_intended"}

func (s *Server) auditDecision(c *reqCtx, siteName, key, decision, note string) {
	if decision == "" {
		s.app.Store.Audit(c.actor(), c.ip, "site.finding_reopen", siteName, lang.Ref("auditlog.finding_reopened", lang.Params{"key": key}))
		return
	}
	detail := lang.Pair(decisionLabels[decision], key)
	if note != "" {
		detail = lang.Ref("auditlog.decision_note", lang.Params{"decision": decisionLabels[decision], "key": key, "note": note})
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.finding_accept", siteName, detail)
}

// securityDecide records the same decision for findings of several sites at once.
func (s *Server) securityDecide(c *reqCtx) (any, error) {
	var in struct {
		Items []struct {
			SiteID string `json:"site_id"`
			Key    string `json:"key"`
		} `json:"items"`
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if len(in.Items) == 0 || len(in.Items) > 500 {
		return nil, app.Invalid("errors.no_findings_selected")
	}
	changed, failed := 0, []string{}
	for _, item := range in.Items {
		site, err := s.app.Store.Site(item.SiteID)
		if err != nil || !s.visible(c, site) {
			return nil, notFound()
		}
		if s.viewSite(c, site).Level < auth.LevelManage {
			failed = append(failed, lang.Pair(site.Name, "@jobs.reason_no_permission"))
			continue
		}
		if err := s.decide(c, site, item.Key, in.Decision, in.Note); err != nil {
			failed = append(failed, lang.Pair(site.Name, err.Error()))
			continue
		}
		s.auditDecision(c, site.Name, item.Key, in.Decision, in.Note)
		changed++
	}
	return map[string]any{"changed": changed, "failed": failed}, nil
}

// advisories lists the stored advisories with the sites they hit and the sites whose
// installed versions already fix them.
func (s *Server) advisories(c *reqCtx) (any, error) {
	type siteRef struct {
		SiteID   string `json:"site_id"`
		Site     string `json:"site"`
		Product  string `json:"product,omitempty"`
		Version  string `json:"version,omitempty"`
		FixedIn  string `json:"fixed_in,omitempty"`
		Detail   string `json:"detail,omitempty"`
		Decision string `json:"decision,omitempty"`
	}
	type entry struct {
		Name      string          `json:"name"`
		Title     string          `json:"title"`
		Severity  string          `json:"severity"`
		Status    string          `json:"status"`
		Published int64           `json:"published"`
		Updated   int64           `json:"updated,omitempty"`
		URL       string          `json:"url"`
		Summary   string          `json:"summary"`
		CVEs      json.RawMessage `json:"cves"`
		Products  json.RawMessage `json:"products"`
		Affected  []siteRef       `json:"affected"`
		Covered   []siteRef       `json:"covered"`
	}
	byName := map[string]*entry{}
	var order []string
	stored, err := s.app.Store.Advisories()
	if err != nil {
		return nil, err
	}
	severity := map[string]string{"kritisch": app.SevHigh, "hoch": app.SevHigh, "mittel": app.SevMedium, "niedrig": app.SevLow}
	for _, a := range stored {
		// The list of CERT-Bund dates an advisory by its latest revision; the day it came out is the
		// one of the document. A later revision is named on its own.
		published, updated := a.Published, int64(0)
		if a.Released > 0 {
			published = a.Released
			if a.Published-a.Released >= 86400 {
				updated = a.Published
			}
		}
		e := &entry{Name: a.Name, Title: a.Title, Severity: severity[a.Severity], Status: a.Status, Published: published, Updated: updated, URL: a.URL, Summary: a.Summary,
			CVEs: json.RawMessage(a.CVEs), Products: json.RawMessage(a.Products), Affected: []siteRef{}, Covered: []siteRef{}}
		if e.Severity == "" {
			e.Severity = app.SevLow
		}
		byName[a.Name] = e
		order = append(order, a.Name)
	}
	sites, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	states, _ := s.app.Store.AllSiteSecurity()
	// An advisory a coupled instance matched may be unknown here; what the finding says is enough to show it.
	ensure := func(name, title, sev, url string, published, updated int64) *entry {
		if e, ok := byName[name]; ok {
			return e
		}
		e := &entry{Name: name, Title: title, Severity: sev, URL: url, Published: published, Updated: updated, CVEs: json.RawMessage("[]"), Products: json.RawMessage("[]"), Affected: []siteRef{}, Covered: []siteRef{}}
		byName[name] = e
		order = append(order, name)
		return e
	}
	for _, site := range sites {
		if !s.visible(c, site) || site.Status != "paired" {
			continue
		}
		st := states[site.ID]
		var findings []app.Finding
		json.Unmarshal([]byte(st.Findings), &findings)
		for _, f := range findings {
			name, ok := strings.CutPrefix(f.Key, "advisory:")
			if !ok {
				continue
			}
			published := f.Published
			if published == 0 {
				published = f.Since
			}
			e := ensure(name, f.Title, f.Severity, f.URL, published, f.Updated)
			if v, ok := s.app.PluginVulnByName(name); ok && e.Summary == "" {
				// A vulnerability looked up per plugin: the stored entry says more than the finding.
				e.Summary = v.Summary
				if v.Published > 0 {
					e.Published = v.Published
				}
				if len(v.CVEs) > 0 {
					e.CVEs, _ = json.Marshal(v.CVEs)
				}
			}
			e.Affected = append(e.Affected, siteRef{SiteID: site.ID, Site: site.Name, Detail: f.Detail, Decision: f.Decision})
		}
		var covered []app.AdvisoryMatch
		json.Unmarshal([]byte(st.Covered), &covered)
		for _, m := range covered {
			e := ensure(m.Name, m.Title, m.Severity, m.URL, m.Published, m.Updated)
			e.Covered = append(e.Covered, siteRef{SiteID: site.ID, Site: site.Name, Product: m.Product, Version: m.Version, FixedIn: m.FixedIn})
		}
	}
	out := make([]*entry, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	settings := s.app.AdvisorySettings()
	return map[string]any{"advisories": out, "state": s.app.AdvisoryState(), "enabled": settings.Enabled, "plugins": settings.Plugins, "keywords": settings.Keywords}, nil
}

func (s *Server) settingsAdvisories(c *reqCtx) (any, error) {
	in := s.app.AdvisorySettings()
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.SaveAdvisorySettings(in); err != nil {
		return nil, err
	}
	note := lang.Ref("auditlog.advisories", lang.Params{"keywords": in.Keywords})
	if in.Plugins {
		note = lang.Ref("auditlog.advisories_plugins", lang.Params{"keywords": in.Keywords})
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.advisories", "", note)
	return nil, nil
}

// settingsAdvisoriesSync fetches advisories right away.
func (s *Server) settingsAdvisoriesSync(c *reqCtx) (any, error) {
	settings := s.app.AdvisorySettings()
	if !settings.Enabled && !settings.Plugins {
		return nil, app.Invalid("errors.advisories_off")
	}
	if settings.Enabled {
		s.app.SyncAdvisories(c.r.Context(), s.app.Clock())
	}
	if settings.Plugins {
		// By hand everything that is due is looked up, not only the share of one round.
		s.app.SyncPluginVulns(c.r.Context(), s.app.Clock(), 500)
	}
	return s.app.AdvisoryState(), nil
}

// securityExceptions lists the files left out of the file findings. Exceptions of single
// sites are shown for the sites the caller may see.
func (s *Server) securityExceptions(c *reqCtx) (any, error) {
	all, err := s.app.Store.ScanExceptions()
	if err != nil {
		return nil, err
	}
	out := []store.ScanException{}
	for _, e := range all {
		if e.SiteID != "" {
			site, err := s.app.Store.Site(e.SiteID)
			if err != nil || !s.visible(c, site) {
				continue
			}
		}
		out = append(out, e)
	}
	return map[string]any{"exceptions": out}, nil
}

// exceptionAllowed checks the right to change an exception: for one site the right to manage
// it, for all sites the system administrator.
func (s *Server) exceptionAllowed(c *reqCtx, siteID string) error {
	if c.remote {
		return forbidden()
	}
	if siteID == "" {
		if !c.grants.Sysadmin {
			return forbidden()
		}
		return nil
	}
	site, err := s.app.Store.Site(siteID)
	if err != nil || !s.visible(c, site) || site.RemoteID != 0 {
		return notFound()
	}
	if s.viewSite(c, site).Level < auth.LevelManage {
		return forbidden()
	}
	return nil
}

func (s *Server) securityExceptionAdd(c *reqCtx) (any, error) {
	var in struct {
		SiteID string `json:"site_id"`
		Key    string `json:"key"`
		Path   string `json:"path"`
		Note   string `json:"note"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if in.SiteID != "" {
		// A site of a coupled instance keeps its exceptions there.
		if site, err := s.app.Store.Site(in.SiteID); err == nil && site.RemoteID != 0 && !c.remote && s.visible(c, site) {
			if s.viewSite(c, site).Level < auth.LevelManage {
				return nil, forbidden()
			}
			if err := s.app.RemoteSecurity(c.r.Context(), site, "/security/exceptions", map[string]any{"key": in.Key, "path": in.Path, "note": in.Note}, c.actor()); err != nil {
				return nil, err
			}
			s.app.Store.Audit(c.actor(), c.ip, "security.exception", site.Name, lang.Ref("auditlog.remote_exception_added", lang.Params{"instance": site.RemoteName, "path": in.Path}))
			return nil, nil
		}
	}
	if err := s.exceptionAllowed(c, in.SiteID); err != nil {
		return nil, err
	}
	return nil, s.app.AddScanException(in.SiteID, in.Key, in.Path, in.Note, c.actor(), c.ip)
}

// siteExceptionRemote takes an exception a coupled instance hands over for one of the own sites.
func (s *Server) siteExceptionRemote(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Key  string `json:"key"`
		Path string `json:"path"`
		Note string `json:"note"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	return nil, s.app.AddScanException(site.ID, in.Key, in.Path, in.Note, c.actor(), c.ip)
}

// exceptionView is an exception as the page of a site lists it.
type exceptionView struct {
	store.ScanException
	Title     string `json:"title"`
	Scope     string `json:"scope"` // site or all
	Removable bool   `json:"removable"`
}

// siteExceptions lists the exceptions that apply to a site. Those of a site of a coupled
// instance live there and are read from there.
func (s *Server) siteExceptions(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	manage := s.viewSite(c, site).Level >= auth.LevelManage
	var list []store.ScanException
	if site.RemoteID != 0 {
		if list, err = s.app.RemoteExceptions(c.r.Context(), site, c.actor()); err != nil {
			return nil, err
		}
	} else if list, err = s.app.Store.ScanExceptionsOf(site.ID); err != nil {
		return nil, err
	}
	out := make([]exceptionView, 0, len(list))
	for _, e := range list {
		v := exceptionView{ScanException: e, Title: app.ExceptionTitle(e.Key), Scope: "site"}
		if e.SiteID == "" {
			v.Scope = "all"
			// Exceptions of a coupled instance for all its sites stay its own business.
			v.Removable = site.RemoteID == 0 && c.grants.Sysadmin
		} else {
			v.Removable = manage
		}
		v.SiteName = ""
		out = append(out, v)
	}
	foreign := []app.ForeignException{}
	if site.RemoteID == 0 {
		foreign = s.app.ForeignExceptionsOf(site)
	}
	return map[string]any{"exceptions": out, "remote_name": site.RemoteName, "foreign": foreign, "manage": manage}, nil
}

// siteExceptionDelete removes an exception from the page of a site.
func (s *Server) siteExceptionDelete(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	id, err := c.pathInt("eid")
	if err != nil {
		return nil, err
	}
	if site.RemoteID != 0 {
		if s.viewSite(c, site).Level < auth.LevelManage {
			return nil, forbidden()
		}
		if err := s.app.RemoveRemoteException(c.r.Context(), site, id, c.actor()); err != nil {
			return nil, err
		}
		s.app.Store.Audit(c.actor(), c.ip, "security.exception_removed", site.Name, lang.Ref("auditlog.remote_exception_removed", lang.Params{"instance": site.RemoteName}))
		return nil, nil
	}
	e, err := s.app.Store.ScanException(id)
	if err != nil || (e.SiteID != "" && e.SiteID != site.ID) {
		return nil, notFound()
	}
	if err := s.exceptionAllowed(c, e.SiteID); err != nil {
		return nil, err
	}
	return nil, s.app.RemoveScanException(id, c.actor(), c.ip)
}

// siteExceptionsRemote lists for a coupled instance the exceptions that apply to one of the own sites.
func (s *Server) siteExceptionsRemote(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	list, err := s.app.Store.ScanExceptionsOf(site.ID)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].SiteName = ""
	}
	return map[string]any{"exceptions": list}, nil
}

// siteExceptionDeleteRemote removes for a coupled instance an exception of one of the own sites;
// those for all sites stay out of its reach.
func (s *Server) siteExceptionDeleteRemote(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	id, err := c.pathInt("eid")
	if err != nil {
		return nil, err
	}
	e, err := s.app.Store.ScanException(id)
	if err != nil || e.SiteID != site.ID {
		return nil, notFound()
	}
	return nil, s.app.RemoveScanException(id, c.actor(), c.ip)
}

func (s *Server) securityExceptionDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	e, err := s.app.Store.ScanException(id)
	if err != nil {
		return nil, notFound()
	}
	if err := s.exceptionAllowed(c, e.SiteID); err != nil {
		return nil, err
	}
	return nil, s.app.RemoveScanException(id, c.actor(), c.ip)
}

// siteSecurityReset evaluates a site as if it were new: decisions and exceptions of this
// instance are gone and a full scan follows. A site of a coupled instance is reset there.
func (s *Server) siteSecurityReset(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if !c.remote {
		if err := s.requireStepUp(c); err != nil {
			return nil, err
		}
	} else if site.RemoteID != 0 {
		return nil, notFound()
	}
	message, err := s.app.ResetSiteSecurity(c.r.Context(), site, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	fresh, err := s.app.Store.Site(site.ID)
	if err != nil {
		return nil, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.site_gone")
	}
	return map[string]any{"message": message, "security": s.app.SiteSecurityView(site.ID), "site": s.viewSite(c, fresh)}, nil
}

// siteForeignException sets an exception another instance left on the site aside for this
// instance, or applies it again.
func (s *Server) siteForeignException(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Key    string `json:"key"`
		Path   string `json:"path"`
		Ignore bool   `json:"ignore"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	return nil, s.app.SetForeignException(site, in.Key, in.Path, in.Ignore, c.actor(), c.ip)
}
