package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"lighthouse/internal/lang"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// GuardMinConnector is the first connector version with protection and remote removal.
const GuardMinConnector = "0.6.0"

// UnlockLifetime is how long a release code can be entered on the site.
const UnlockLifetime = 30 * time.Minute

func (a *App) requireGuard(site store.Site) error {
	if repo.CompareVersions(site.ConnectorVersion, GuardMinConnector) < 0 {
		return InvalidP("errors.connector_too_old", lang.Params{"min": GuardMinConnector, "current": site.ConnectorVersion})
	}
	return nil
}

// SetProtection switches the protection against deactivation on or off.
func (a *App) SetProtection(ctx context.Context, site store.Site, on bool, actor string) error {
	if err := a.requireGuard(site); err != nil {
		return err
	}
	if _, err := a.SendCommand(ctx, site, "protect.set", map[string]any{"enabled": on}, actor, 30*time.Second); err != nil {
		return err
	}
	detail := "@auditlog.protect_off"
	if on {
		detail = "@auditlog.protect_on"
	}
	a.Store.Audit(actor, "", "site.protect", site.Name, detail)
	if site.Mode == "pull" {
		return nil
	}
	return a.RefreshSite(ctx, site, actor)
}

// UnlockCode issues a release code that allows deactivating the connector for a short time.
// The site checks it offline against the instance key; it works once.
func (a *App) UnlockCode(site store.Site, actor string) (string, int64, error) {
	if err := a.requireGuard(site); err != nil {
		return "", 0, err
	}
	// The site only accepts a code of its primary instance.
	if SiteRole(site) == "secondary" {
		return "", 0, Invalid("errors.unlock_by_primary")
	}
	now := time.Now()
	exp := now.Add(UnlockLifetime).Unix()
	body, _ := json.Marshal(map[string]any{
		"v": protocol.Version, "purpose": "unlock", "instance": a.InstanceID(), "site": site.ID,
		"iat": now.Unix(), "exp": exp, "nonce": keys.RandomToken(12), "actor": actor,
	})
	a.Store.Audit(actor, "", "site.unlock_code", site.Name, "@auditlog.site_unlock_code")
	return "LHUNLOCK1." + base64.RawURLEncoding.EncodeToString(body) + "." + a.Keys.Sign(body), exp, nil
}

// Uninstall tells the connector to remove itself completely and drops the site afterwards.
func (a *App) Uninstall(ctx context.Context, site store.Site, actor string) ([]string, error) {
	if err := a.requireGuard(site); err != nil {
		return nil, err
	}
	data, err := a.SendCommand(ctx, site, "uninstall", nil, actor, 30*time.Second)
	if err != nil {
		return nil, err
	}
	var res struct {
		Steps []string `json:"steps"`
	}
	json.Unmarshal(data, &res)
	a.Store.SkipQueuedItems(site.ID, "@command.connector_removed")
	if err := a.Store.DeleteSite(site.ID); err != nil {
		return nil, err
	}
	a.Store.Audit(actor, "", "site.uninstall", site.Name, "@auditlog.site_uninstall")
	return res.Steps, nil
}

// SiteRole tells what this instance is on a site several instances manage: "primary",
// "secondary", or empty when the connector of the site knows one instance only.
func SiteRole(site store.Site) string {
	var rep struct {
		Role string `json:"role"`
	}
	json.Unmarshal([]byte(site.Report), &rep)
	if rep.Role == "primary" || rep.Role == "secondary" {
		return rep.Role
	}
	return ""
}
