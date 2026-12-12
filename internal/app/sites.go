package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"net/url"
	"slices"
	"strings"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// SiteInput carries the editable properties of a site.
type SiteInput struct {
	Name         string   `json:"name"`
	URL          string   `json:"url"`
	GroupID      int64    `json:"group_id"`
	Channel      string   `json:"channel"`
	Mode         string   `json:"mode"`
	Notes        string   `json:"notes"`
	ProbeMode    string   `json:"probe_mode"`
	ProbeKeyword string   `json:"probe_keyword"`
	Capabilities []string `json:"capabilities"`
	HideTechUser bool     `json:"hide_tech_user"`
}

func (a *App) validateSiteInput(in *SiteInput) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return Invalid("errors.name_missing")
	}
	u, err := a.NormalizeURL(in.URL)
	if err != nil {
		if !a.Cfg.AllowInsecure && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(in.URL)), "https://") {
			return Invalid("errors.site_url_https")
		}
		return Invalid("errors.site_url_invalid")
	}
	in.URL = u
	if in.Channel != "test" && in.Channel != "stable" {
		in.Channel = "stable"
	}
	if in.Mode != "pull" {
		in.Mode = "push"
	}
	in.Capabilities = normalizeCaps(in.Capabilities)
	return nil
}

func normalizeCaps(caps []string) []string {
	want := map[string]bool{protocol.CapInventory: true}
	for _, c := range caps {
		want[c] = true
	}
	// Signing in as the Lighthouse user is a kind of backend sign-in.
	if want[protocol.CapLoginTech] {
		want[protocol.CapLogin] = true
	}
	// Backing up and restoring are one right: a backup that cannot be put back is of little use.
	if want[protocol.CapBackup] || want[protocol.CapRestore] {
		want[protocol.CapBackup], want[protocol.CapRestore] = true, true
	}
	out := []string{}
	for _, c := range protocol.AllCapabilities {
		if want[c] {
			out = append(out, c)
		}
	}
	return out
}

// CreateSite registers a site and returns it together with its pairing package.
func (a *App) CreateSite(in SiteInput, actor string) (store.Site, string, error) {
	if err := a.validateSiteInput(&in); err != nil {
		return store.Site{}, "", err
	}
	if a.BaseURL() == "" {
		return store.Site{}, "", Invalid("errors.base_url_missing")
	}
	code := keys.RandomToken(24)
	site := store.Site{
		ID: newUUID(), Name: in.Name, URL: in.URL, GroupID: in.GroupID, Channel: in.Channel, Mode: in.Mode, Notes: in.Notes,
		RequestedCaps: in.Capabilities, HideTechUser: in.HideTechUser, CreatedBy: actor,
		PairingCodeHash: keys.HashToken(code), PairingExpiresAt: time.Now().Add(PairingLifetime).Unix(),
	}
	if err := a.Store.CreateSite(site); err != nil {
		return store.Site{}, "", Invalid("errors.group_missing")
	}
	a.initSiteBackup(site.ID)
	created, err := a.Store.Site(site.ID)
	return created, a.pairingPackage(created, code), err
}

// SiteHasCap reports whether a site granted a capability in its last report.
func SiteHasCap(site store.Site, capability string) bool {
	for _, c := range site.Caps {
		if c == capability {
			return true
		}
	}
	return false
}

// BackendLogin prepares the hand-over to the backend of a site: the address and the form
// fields the browser posts there. A site in push mode issues a one-time token; for a site in
// pull mode Lighthouse signs a short-lived ticket that the site checks itself.
//
// "to" optionally names the backend screen to open (see LoginTarget); the site checks it again.
//
// With embed the session is meant for a frame inside Lighthouse; the site allows that only
// with the capability "embed" and only towards this instance.
func (a *App) BackendLogin(ctx context.Context, site store.Site, actor string, req LoginRequest) (string, map[string]string, error) {
	// Older connectors fell back to the technical user; that account never gets a session.
	if repo.CompareVersions(site.ConnectorVersion, OwnLoginMinConnector) < 0 {
		return "", nil, InvalidP("errors.own_login_connector_too_old", lang.Params{"min": OwnLoginMinConnector})
	}
	to := req.To
	if !LoginTarget(to) {
		to = ""
	}
	args := map[string]any{}
	if to != "" {
		args["to"] = to
	}
	// The site signs in the account with this address; without one it shows its login page.
	if email := cleanEmail(req.Email); email != "" {
		args["as_email"] = email
	}
	if req.Embed {
		if !SiteHasCap(site, protocol.CapEmbed) {
			return "", nil, Invalid("errors.embed_off")
		}
		args["embed"] = true
		if origin := originOf(req.FrameOrigin); origin != "" {
			args["frame_origin"] = origin
		}
	}
	if site.RemoteID != 0 {
		// The owning instance asks the site for a frame of this instance.
		if req.Embed {
			req.FrameOrigin = originOf(a.BaseURL())
		}
		req.To = to
		return a.remoteLogin(ctx, site, actor, req)
	}
	if site.Mode == "pull" {
		if a.Paused() {
			return "", nil, &CommandError{"PAUSED", "@command.paused"}
		}
		if site.Status != "paired" || site.Endpoint == "" {
			return "", nil, &CommandError{"NOT_PAIRED", "@command.not_paired"}
		}
		ticket, sig := a.LoginTicket(site, actor, args)
		return LoginURL(site.Endpoint), map[string]string{"ticket": ticket, "signature": sig}, nil
	}
	data, err := a.SendCommand(ctx, site, "login.token", args, actor, 30*time.Second)
	if err != nil {
		return "", nil, err
	}
	var res struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(data, &res) != nil || res.Token == "" {
		return "", nil, &CommandError{"BAD_RESPONSE", "@command.no_login_token"}
	}
	return LoginURL(site.Endpoint), map[string]string{"token": res.Token}, nil
}

// GoodbyeUnpaired and GoodbyeRemoved are what a site is shown with after it ended the connection itself.
const (
	GoodbyeUnpaired = store.GoodbyeUnpaired
	GoodbyeRemoved  = store.GoodbyeRemoved
)

// SiteSaidGoodbye records that a site ended the connection on its side: an administrator
// disconnected it there, or the primary instance removed the connector.
func (a *App) SiteSaidGoodbye(site store.Site, reason string) {
	text := GoodbyeUnpaired
	if reason == "removed" {
		text = GoodbyeRemoved
	}
	a.Store.SetSiteGoodbye(site.ID, text)
	a.Store.SkipQueuedItems(site.ID, text)
	a.Store.Audit("connector", "", "site.goodbye", site.Name, text)
}

// SourceForeign marks a plugin on a site that another Lighthouse instance delivered there.
const SourceForeign = "foreign"

// InstancesMinConnector is the first connector version that serves several instances.
const InstancesMinConnector = "0.13.0"

// SiteInstance approves or removes a further instance on a site this instance is the primary one
// of. The site only allows that while it asks for approvals.
func (a *App) SiteInstance(ctx context.Context, site store.Site, id int, remove bool, actor, ip string) (string, error) {
	if site.Status != "paired" {
		return "", Invalid("errors.site_not_paired")
	}
	if repo.CompareVersions(site.ConnectorVersion, InstancesMinConnector) < 0 {
		return "", InvalidP("errors.connector_too_old", lang.Params{"min": InstancesMinConnector, "current": site.ConnectorVersion})
	}
	command, action := "instances.approve", "site.instance.approve"
	if remove {
		command, action = "instances.remove", "site.instance.remove"
	}
	data, err := a.SendCommand(ctx, site, command, map[string]any{"id": id}, actor, 60*time.Second)
	if err != nil {
		return "", err
	}
	var res struct {
		Message string          `json:"message"`
		Report  json.RawMessage `json:"report"`
	}
	json.Unmarshal(data, &res)
	if len(res.Report) > 0 && string(res.Report) != "null" {
		a.ProcessReport(site, res.Report)
	}
	a.Store.Audit(actor, ip, action, site.Name, truncateText(res.Message, 200))
	return res.Message, nil
}

// SetInstanceCaps sets what a further instance may do on a site this instance is the primary
// one of, and whether that instance may change it itself.
func (a *App) SetInstanceCaps(ctx context.Context, site store.Site, id int, caps []string, locked bool, actor, ip string) (string, error) {
	if site.Status != "paired" {
		return "", Invalid("errors.site_not_paired")
	}
	if repo.CompareVersions(site.ConnectorVersion, InstancesMinConnector) < 0 {
		return "", InvalidP("errors.connector_too_old", lang.Params{"min": InstancesMinConnector, "current": site.ConnectorVersion})
	}
	caps = normalizeCaps(caps)
	data, err := a.SendCommand(ctx, site, "instances.caps", map[string]any{"id": id, "capabilities": caps, "locked": locked}, actor, 60*time.Second)
	if err != nil {
		return "", err
	}
	var res struct {
		Message string          `json:"message"`
		Report  json.RawMessage `json:"report"`
	}
	json.Unmarshal(data, &res)
	if len(res.Report) > 0 && string(res.Report) != "null" {
		a.ProcessReport(site, res.Report)
	}
	key := "auditlog.instance_caps"
	if locked {
		key = "auditlog.instance_caps_locked"
	}
	detail := lang.Ref(key, lang.Params{"message": truncateText(res.Message, 120), "caps": strings.Join(caps, ", ")})
	a.Store.Audit(actor, ip, "site.instance.caps", site.Name, detail)
	return res.Message, nil
}

// CapsMinConnector is the first connector version that takes its capabilities from Lighthouse.
const CapsMinConnector = "0.12.0"

// LoginTechMinConnector is the first connector that signs in as its technical user.
const LoginTechMinConnector = "0.32.0"

// SetCapabilities changes what Lighthouse may do on a site. The site refuses when its
// administrator locked the capabilities there. Whether the technical user is hidden changes
// only when a value is given; without one the site keeps what it has.
func (a *App) SetCapabilities(ctx context.Context, site store.Site, caps []string, hideTechUser *bool, actor, ip string) error {
	if site.Status != "paired" {
		return Invalid("errors.site_not_paired")
	}
	if repo.CompareVersions(site.ConnectorVersion, CapsMinConnector) < 0 {
		return InvalidP("errors.connector_too_old", lang.Params{"min": CapsMinConnector, "current": site.ConnectorVersion})
	}
	caps = normalizeCaps(caps)
	if slices.Contains(caps, protocol.CapLoginTech) && repo.CompareVersions(site.ConnectorVersion, LoginTechMinConnector) < 0 {
		return InvalidP("errors.connector_too_old", lang.Params{"min": LoginTechMinConnector, "current": site.ConnectorVersion})
	}
	args, hidden := map[string]any{"capabilities": caps}, site.HideTechUser
	if hideTechUser != nil {
		args["hide_tech_user"], hidden = *hideTechUser, *hideTechUser
	}
	if _, err := a.SendCommand(ctx, site, "caps.set", args, actor, 30*time.Second); err != nil {
		return err
	}
	if err := a.Store.SetRequestedCaps(site.ID, caps, hidden); err != nil {
		return err
	}
	a.Store.Audit(actor, ip, "site.capabilities", site.Name, lang.Ref("auditlog.caps_set", lang.Params{"caps": caps}))
	if site.Mode == "pull" {
		// The job of the change closes with an inventory.
		return nil
	}
	err := a.RefreshSite(ctx, site, actor)
	if ce, ok := err.(*CommandError); ok && ce.Code == "QUEUED" {
		return nil
	}
	return err
}

// Unpair tells a site to forget this instance. Errors are ignored by the caller
// when the site is unreachable, because removal must still be possible.
func (a *App) Unpair(ctx context.Context, site store.Site, actor string) error {
	_, err := a.SendCommand(ctx, site, "unpair", nil, actor, 30*time.Second)
	return err
}

// FrameSources lists the origins of the sites that may be shown in a frame, each with a leading
// space, for the Content-Security-Policy of the interface. The list is rebuilt every few seconds.
// forgetFrameSources makes the next request read the framed sites again.
func (a *App) forgetFrameSources() {
	a.frameMu.Lock()
	a.frameAt = time.Time{}
	a.frameMu.Unlock()
}

func (a *App) FrameSources() string {
	a.frameMu.Lock()
	defer a.frameMu.Unlock()
	if time.Since(a.frameAt) < 10*time.Second {
		return a.frameSrc
	}
	var b strings.Builder
	seen := map[string]bool{}
	sites, _ := a.Store.Sites()
	for _, site := range sites {
		// Sites of a coupled instance are framed here too: their instance asks the site for it.
		if site.Status != "paired" || !SiteHasCap(site, protocol.CapEmbed) {
			continue
		}
		u, err := url.Parse(site.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || strings.ContainsAny(u.Host, " ;,'\"") {
			continue
		}
		origin := u.Scheme + "://" + u.Host
		if !seen[origin] {
			seen[origin] = true
			b.WriteString(" " + origin)
		}
	}
	a.frameSrc, a.frameAt = b.String(), time.Now()
	return a.frameSrc
}
