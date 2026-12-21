package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

type siteView struct {
	store.Site
	Level    int  `json:"level"`
	CanLogin bool `json:"can_login"`
	// BackupStale: a backup plugin is known on the site, and its newest backup is older than allowed or missing.
	BackupStale bool `json:"backup_stale"`
	// SecurityActive: whether the security check runs for the site.
	SecurityActive bool `json:"security_active"`
}

func (s *Server) viewSite(c *reqCtx, site store.Site) siteView {
	v := siteView{Site: site, Level: c.grants.On(site), CanLogin: c.grants.CanLogin(site.GroupID) && app.SiteHasCap(site, protocol.CapLogin), SecurityActive: s.app.SecurityOn(site)}
	if site.RemoteID != 0 {
		// On a site of a coupled instance the local rights and the scope of the coupling access both apply.
		v.Level, v.CanLogin = min(v.Level, site.RemoteLevel), v.CanLogin && site.RemoteLogin
	}
	if site.BackupTools > 0 {
		v.BackupStale = site.BackupAt == 0 || s.app.Clock().Unix()-site.BackupAt > int64(s.app.BackupMaxAge())*86400
	}
	return v
}

// visible reports whether the caller may see the site at all.
func (s *Server) visible(c *reqCtx, site store.Site) bool {
	if c.remote && site.RemoteID != 0 {
		return false // copies of other instances are never passed on
	}
	return c.grants.On(site) >= auth.LevelRead
}

// loadSite loads the site of the request and checks the required permission level.
func (s *Server) loadSite(c *reqCtx, level int) (store.Site, error) {
	site, err := s.app.Store.Site(c.r.PathValue("id"))
	if err != nil || !s.visible(c, site) {
		return site, notFound() // do not reveal sites the user may not see
	}
	if s.viewSite(c, site).Level < level {
		return site, forbidden()
	}
	s.app.AttendSite(site)
	return site, nil
}

// loadOwnSite is loadSite for actions that only the owning instance can perform.
func (s *Server) loadOwnSite(c *reqCtx, level int) (store.Site, error) {
	site, err := s.app.Store.Site(c.r.PathValue("id"))
	if err != nil || !s.visible(c, site) {
		return site, notFound()
	}
	if err := foreign(site); err != nil {
		return site, err
	}
	if c.grants.On(site) < level {
		return site, forbidden()
	}
	s.app.AttendSite(site)
	return site, nil
}

func (s *Server) sites(c *reqCtx) (any, error) {
	all, err := s.app.Store.Sites()
	if err != nil {
		return nil, err
	}
	out := []siteView{}
	for _, site := range all {
		if s.visible(c, site) {
			out = append(out, s.viewSite(c, site))
		}
	}
	return out, nil
}

// repoEntry is what the repository says about a plugin or theme installed on a site.
type repoEntry struct {
	ID            int64  `json:"id"`
	Kind          string `json:"kind"`
	SuccessorID   int64  `json:"successor_id,omitempty"`
	SuccessorName string `json:"successor_name,omitempty"`
}

// repoEntriesFor lists, by slug, the plugins and themes of a site that the own repository holds.
func (s *Server) repoEntriesFor(plugins []store.SitePlugin, themes []store.SiteTheme) map[string]repoEntry {
	out := map[string]repoEntry{}
	all, err := s.app.Store.Plugins()
	if err != nil {
		return out
	}
	bySlug := map[string]store.Plugin{}
	for _, p := range all {
		bySlug[p.Slug] = p
	}
	add := func(slug, kind string) {
		if p, ok := bySlug[slug]; ok && p.Kind == kind {
			out[slug] = repoEntry{ID: p.ID, Kind: p.Kind, SuccessorID: p.SuccessorID, SuccessorName: p.SuccessorName}
		}
	}
	for _, p := range plugins {
		add(p.Slug, store.KindPlugin)
	}
	for _, t := range themes {
		add(t.Slug, store.KindTheme)
	}
	return out
}

func (s *Server) siteGet(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	plugins, _ := s.app.Store.SitePlugins(site.ID)
	themes, _ := s.app.Store.SiteThemes(site.ID)
	log, _ := s.app.Store.SiteAudit(site.Name, 50)
	var report json.RawMessage
	if site.Report != "" {
		report = json.RawMessage(site.Report)
	}
	security := s.app.SiteSecurityView(site.ID)
	var gone []store.GoneFinding
	if c.remote {
		// A coupled instance takes over the history of the findings as it is kept here.
		gone = security.Gone
		if gone == nil {
			gone = []store.GoneFinding{}
		}
		security.Gone = nil
	}
	out := map[string]any{
		"site": s.viewSite(c, site), "fingerprint": s.app.SiteFingerprint(site),
		"plugins": plugins, "themes": themes, "report": report, "log": log,
		"security": security, "repository": s.repoEntriesFor(plugins, themes),
		"security_state": s.app.SecurityStateOf(site),
	}
	if c.remote {
		out["finding_history"] = gone
	}
	if !c.remote {
		history, _ := s.app.Store.SiteHistory(site.ID, 200)
		if history == nil {
			history = []store.SiteHistoryEntry{}
		}
		out["history"] = history
		versions, _ := s.app.Store.SiteVersions(site.ID)
		if versions == nil {
			versions = []store.VersionPeriod{}
		}
		out["versions"] = versions
		// The newest backup of the site that Lighthouse holds, for the view of the site.
		if backups, err := s.app.Store.Backups(site.ID); err == nil && s.viewSite(c, site).Level >= auth.LevelManage {
			last := map[string]any{"count": 0}
			for _, b := range backups {
				if b.Status != "ok" {
					continue
				}
				last["count"] = last["count"].(int) + 1
				if at, _ := last["at"].(int64); b.CreatedAt > at {
					last["at"], last["id"] = b.CreatedAt, b.ID
				}
			}
			out["backups"] = last
		}
		if kind, gid := app.RouteKind(site.Route); kind != "" {
			if g, err := s.app.Store.Gateway(gid); err == nil {
				out["route"] = map[string]any{"kind": kind, "name": g.Name}
			}
		}
		if c.grants.Sysadmin {
			var rep struct {
				Recovery *app.RecoveryReport `json:"recovery"`
			}
			json.Unmarshal(report, &rep)
			out["recovery"] = s.app.RecoveryInfoOf(site, rep.Recovery)
		}
	}
	return out, nil
}

func (s *Server) siteCreate(c *reqCtx) (any, error) {
	var in app.SiteInput
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if c.grants.Hidden.Groups[in.GroupID] {
		return nil, app.Invalid("errors.group_missing")
	}
	site, pkg, err := s.app.CreateSite(in, c.actor())
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.create", site.Name, site.URL)
	return map[string]any{"site": s.viewSite(c, site), "pairing_package": pkg}, nil
}

func (s *Server) siteUpdate(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	in := app.SiteInput{Name: site.Name, URL: site.URL, GroupID: site.GroupID, Channel: site.Channel, Mode: site.Mode, Notes: site.Notes, ProbeMode: site.ProbeMode, ProbeKeyword: site.ProbeKeyword}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if c.grants.Hidden.Groups[in.GroupID] {
		return nil, app.Invalid("errors.group_missing")
	}
	if in.ProbeMode != "" && app.SetProbeModeCheck(in.ProbeMode) != nil {
		return nil, app.Invalid("errors.probe_mode_unknown")
	}
	in.ProbeMode = app.NormalizeProbeMode(in.ProbeMode)
	if in.ProbeKeyword, err = app.ProbeKeyword(in.ProbeKeyword); err != nil {
		return nil, err
	}
	newURL, err := s.app.NormalizeURL(in.URL)
	if err != nil {
		return nil, app.Invalid("errors.site_url_invalid")
	}
	if newURL != site.URL && site.Status != "pending" {
		return nil, app.Invalid("errors.site_url_fixed")
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return nil, app.Invalid("errors.name_missing")
	}
	if in.Channel != "test" {
		in.Channel = "stable"
	}
	if in.Mode != "pull" {
		in.Mode = "push"
	}
	note := ""
	if in.Mode != site.Mode {
		if note, err = s.app.ChangeMode(c.r.Context(), site, in.Mode, c.actor()); err != nil {
			return nil, err
		}
	}
	if err := s.app.Store.UpdateSiteMeta(site.ID, in.Name, newURL, in.GroupID, in.Channel, in.Mode, in.Notes); err != nil {
		return nil, app.Invalid("errors.group_missing")
	}
	if in.Channel != site.Channel {
		s.app.RecomputeRepoUpdates()
	}
	if in.ProbeKeyword != site.ProbeKeyword {
		if err := s.app.Store.SetSiteProbeKeyword(site.ID, in.ProbeKeyword); err != nil {
			return nil, err
		}
	}
	if in.ProbeMode != site.ProbeMode {
		if err := s.app.Store.SetSiteProbeMode(site.ID, in.ProbeMode); err != nil {
			return nil, err
		}
		// The other instances of the site learn the choice with the next evaluation.
		s.app.RecomputeSecurity(site.ID)
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.update", in.Name, note)
	return map[string]any{"message": note}, nil
}

// siteBulk changes the site group and/or the channel of several sites at once.
func (s *Server) siteBulk(c *reqCtx) (any, error) {
	var in struct {
		SiteIDs []string `json:"site_ids"`
		GroupID int64    `json:"group_id"`
		Channel string   `json:"channel"`
		// Security and Vulns: "on", "off" or "" (unchanged).
		Security string `json:"security"`
		Vulns    string `json:"vulnerabilities"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if in.Channel != "" && in.Channel != "test" && in.Channel != "stable" {
		return nil, app.Invalid("errors.channel_invalid")
	}
	switchValue := func(v string) bool { return v == "" || v == "on" || v == "off" }
	if !switchValue(in.Security) || !switchValue(in.Vulns) {
		return nil, app.Invalid("errors.request_invalid")
	}
	if in.GroupID != 0 {
		if _, err := s.app.Store.Group(in.GroupID); err != nil || c.grants.Hidden.Groups[in.GroupID] {
			return nil, app.Invalid("errors.group_missing")
		}
	}
	if in.GroupID == 0 && in.Channel == "" && in.Security == "" && in.Vulns == "" {
		return nil, app.Invalid("errors.nothing_to_change")
	}
	changed, channelChanged := 0, false
	for _, id := range in.SiteIDs {
		site, err := s.app.Store.Site(id)
		if err != nil || site.RemoteID != 0 || c.grants.Hidden.Hides(site.ID, site.GroupID) {
			continue // copies of coupled instances are managed where they belong; hidden sites are not touched
		}
		group, channel := site.GroupID, site.Channel
		if in.GroupID != 0 {
			group = in.GroupID
		}
		if in.Channel != "" {
			channel = in.Channel
		}
		switches := app.SecuritySwitches{Security: site.SecurityOn, Vulns: site.VulnsOn}
		if in.Security != "" {
			switches.Security = in.Security == "on"
		}
		if in.Vulns != "" {
			switches.Vulns = in.Vulns == "on"
		}
		switchesChanged := switches.Security != site.SecurityOn || switches.Vulns != site.VulnsOn
		if group == site.GroupID && channel == site.Channel && !switchesChanged {
			continue
		}
		changed++
		if switchesChanged {
			if err := s.app.SetSiteSecurity(site, switches); err != nil {
				return nil, err
			}
			s.app.Store.Audit(c.actor(), c.ip, "site.security", site.Name, securitySwitchesNote(switches))
		}
		if group == site.GroupID && channel == site.Channel {
			continue
		}
		if err := s.app.Store.UpdateSiteMeta(site.ID, site.Name, site.URL, group, channel, site.Mode, site.Notes); err != nil {
			return nil, err
		}
		channelChanged = channelChanged || channel != site.Channel
		if group != site.GroupID {
			// The switches of the new group apply now.
			defer s.app.RecomputeSecurity(site.ID, true)
		}
		s.app.Store.Audit(c.actor(), c.ip, "site.update", site.Name, "@auditlog.site_update")
	}
	if channelChanged {
		s.app.RecomputeRepoUpdates()
	}
	return map[string]any{"changed": changed}, nil
}

// securitySwitchesNote describes the switches of the security check for the log.
func securitySwitchesNote(in app.SecuritySwitches) string {
	word := func(on bool) string {
		if on {
			return "@auditlog.on"
		}
		return "@auditlog.off"
	}
	return lang.Ref("auditlog.security_switches", lang.Params{"security": word(in.Security), "vulns": word(in.Vulns)})
}

// siteSecurity stores whether the security check and the matching against vulnerability
// reports run for a site.
func (s *Server) siteSecurity(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	in := app.SecuritySwitches{Security: site.SecurityOn, Vulns: site.VulnsOn}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.SetSiteSecurity(site, in); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.security", site.Name, securitySwitchesNote(in))
	fresh, _ := s.app.Store.Site(site.ID)
	return s.app.SecurityStateOf(fresh), nil
}

func (s *Server) siteProtect(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	return nil, s.app.SetProtection(c.r.Context(), site, in.Enabled, c.actor())
}

func (s *Server) siteUnlockCode(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	code, exp, err := s.app.UnlockCode(site, c.actor())
	if err != nil {
		return nil, err
	}
	return map[string]any{"code": code, "expires_at": exp}, nil
}

// siteRecoveryShow shows the recovery key of a site after the sign-in was confirmed again.
func (s *Server) siteRecoveryShow(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	key, info, err := s.app.RevealRecoveryKey(site, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": key, "recovery": info}, nil
}

// siteRecoveryRotate replaces the recovery key of a site.
func (s *Server) siteRecoveryRotate(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	info, err := s.app.RotateRecoveryKey(site, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"recovery": info}, nil
}

func (s *Server) siteUninstall(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	steps, err := s.app.Uninstall(c.r.Context(), site, c.actor())
	if err != nil {
		return nil, err
	}
	return map[string]any{"steps": steps}, nil
}

func (s *Server) siteDelete(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	detail := "@auditlog.site_removed"
	if site.Status == "paired" {
		if err := s.app.Unpair(c.r.Context(), site, c.actor()); err != nil {
			detail = "@auditlog.site_removed_unnotified"
		}
	}
	s.app.Store.SkipQueuedItems(site.ID, "@command.site_removed")
	if err := s.app.Store.DeleteSite(site.ID); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.delete", site.Name, detail)
	return map[string]any{"detail": detail}, nil
}

func (s *Server) sitePairing(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	in := struct {
		Capabilities []string `json:"capabilities"`
		HideTechUser bool     `json:"hide_tech_user"`
	}{site.RequestedCaps, site.HideTechUser}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	pkg, err := s.app.RenewPairing(site, in.Capabilities, in.HideTechUser)
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.pairing", site.Name, "@auditlog.site_pairing")
	return map[string]any{"pairing_package": pkg}, nil
}

// siteProvision answers with a connector archive that carries the pairing package of the site.
func (s *Server) siteProvision(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	in := struct {
		Capabilities []string `json:"capabilities"`
		HideTechUser bool     `json:"hide_tech_user"`
		Days         int      `json:"days"`
		PresetsFrom  string   `json:"presets_from"`
	}{site.RequestedCaps, site.HideTechUser, 7, ""}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	data, name, err := s.app.ProvisionConnector(c.r.Context(), site, in.Capabilities, in.HideTechUser, in.Days, in.PresetsFrom, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	c.w.Header().Set("Content-Type", "application/zip")
	c.w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	c.w.Header().Set("Cache-Control", "no-store")
	c.w.Write(data)
	return nil, errHandled
}

// siteCapabilities sets what Lighthouse may do on a paired site.
func (s *Server) siteCapabilities(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	in := struct {
		Capabilities []string `json:"capabilities"`
		HideTechUser *bool    `json:"hide_tech_user"`
	}{site.Caps, nil}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	return nil, s.app.SetCapabilities(c.r.Context(), site, in.Capabilities, in.HideTechUser, c.actor(), c.ip)
}

// siteInstance approves (POST) or removes (DELETE) a further Lighthouse instance on a site whose
// primary instance this one is.
func (s *Server) siteInstance(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(c.r.PathValue("n"))
	if err != nil || n < 1 {
		return nil, app.Invalid("errors.connection_invalid")
	}
	remove := c.r.Method == http.MethodDelete
	if remove {
		if err := s.requireStepUp(c); err != nil {
			return nil, err
		}
	}
	message, err := s.app.SiteInstance(c.r.Context(), site, n, remove, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message": message}, nil
}

// siteInstanceCaps sets what a further instance may do on the site.
func (s *Server) siteInstanceCaps(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(c.r.PathValue("n"))
	if err != nil || n < 1 {
		return nil, app.Invalid("errors.connection_invalid")
	}
	var in struct {
		Capabilities []string `json:"capabilities"`
		Locked       bool     `json:"locked"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	message, err := s.app.SetInstanceCaps(c.r.Context(), site, n, in.Capabilities, in.Locked, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"message": message}, nil
}

func (s *Server) siteConfirm(c *reqCtx) (any, error) {
	site, err := s.loadOwnSite(c, auth.LevelManage)
	if err != nil {
		return nil, err
	}
	if err := s.app.ConfirmSite(c.r.Context(), site, c.actor()); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.confirm", site.Name, "@auditlog.site_confirm")
	return nil, nil
}

func (s *Server) siteRefresh(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	err = s.app.RefreshSite(c.r.Context(), site, c.actor())
	if ce, ok := err.(*app.CommandError); ok && ce.Code == "QUEUED" {
		return map[string]any{"queued": true, "message": ce.Message}, nil
	}
	return nil, err
}

func (s *Server) siteLogin(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	if !s.viewSite(c, site).CanLogin {
		return nil, forbidden()
	}
	var in struct {
		To          string `json:"to"`
		Embed       bool   `json:"embed"`
		Email       string `json:"email"`
		FrameOrigin string `json:"frame_origin"`
	}
	c.bind(&in) // the body is optional
	req := app.LoginRequest{To: in.To, Embed: in.Embed}
	if c.remote {
		// A coupled instance names the person and, for a frame, its own address; it may sign in
		// to the site anyway, so both only shape that sign-in.
		req.Email, req.FrameOrigin = in.Email, in.FrameOrigin
	} else if c.user != nil {
		req.Email = c.user.Email
	}
	target, fields, err := s.app.BackendLogin(c.r.Context(), site, c.actor(), req)
	if err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "site.login_failed", site.Name, err.Error())
		return nil, err
	}
	detail := "@auditlog.backend_login"
	if in.Embed {
		detail = "@auditlog.backend_login_embed"
	}
	// Where the site signs everybody in as its Lighthouse user, the log says so.
	if app.SiteHasCap(site, protocol.CapLoginTech) {
		detail = "@auditlog.backend_login_tech"
		if in.Embed {
			detail = "@auditlog.backend_login_tech_embed"
		}
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.login", site.Name, detail)
	// "token" stays for coupled instances before 0.9.
	return map[string]any{"url": target, "token": fields["token"], "fields": fields}, nil
}

// siteEmbedCheck looks for the reason why the backend of a site stays empty in a frame.
func (s *Server) siteEmbedCheck(c *reqCtx) (any, error) {
	site, err := s.loadSite(c, auth.LevelRead)
	if err != nil {
		return nil, err
	}
	// A coupled instance may ask for the sites it may sign in to; it names its own address.
	if !s.viewSite(c, site).CanLogin {
		return nil, forbidden()
	}
	var in struct {
		Origin string `json:"origin"`
	}
	c.bind(&in)
	return s.app.EmbedDiagnose(c.r.Context(), site, c.actor(), in.Origin)
}
