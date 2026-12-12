package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/bundle"
	"lighthouse/internal/lang"
	"net/http"
	"strings"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// RenewPairing issues a new pairing package. An existing pairing is dropped.
func (a *App) RenewPairing(site store.Site, caps []string, hideTechUser bool) (string, error) {
	code := keys.RandomToken(24)
	caps = normalizeCaps(caps)
	if err := a.Store.SetPairingCode(site.ID, keys.HashToken(code), time.Now().Add(PairingLifetime).Unix(), caps, hideTechUser); err != nil {
		return "", err
	}
	a.Store.SetPairAuto(site.ID, false)
	a.Store.SkipQueuedItems(site.ID, "@command.repairing")
	site, err := a.Store.Site(site.ID)
	return a.pairingPackage(site, code), err
}

func (a *App) pairingPackage(site store.Site, code string) string {
	return a.pairingPackageWith(site, code, nil)
}

// pairingPackageWith is pairingPackage with settings of the connector the site takes over.
func (a *App) pairingPackageWith(site store.Site, code string, presets map[string]any) string {
	hasLogin := false
	for _, c := range site.RequestedCaps {
		hasLogin = hasLogin || c == protocol.CapLogin
	}
	return protocol.PairingPackage{
		V: protocol.Version, URL: a.BaseURL(), Instance: a.InstanceID(), InstanceName: a.AppName(),
		InstanceKey: a.Keys.PublicKey(), RecoveryKey: a.Store.Setting("recovery_public", ""),
		Site: site.ID, Code: code, Exp: site.PairingExpiresAt,
		Capabilities: site.RequestedCaps, HideTechUser: site.HideTechUser, TechUserActive: hasLogin, Mode: site.Mode,
		Presets: presets,
	}.Encode()
}

// PairResult is the signed answer to a pairing request.
type PairResult struct {
	OK          bool   `json:"ok"`
	Site        string `json:"site"`
	Instance    string `json:"instance"`
	Fingerprint string `json:"fingerprint"`
	Time        int64  `json:"time"`
}

// HandlePair completes a pairing started by the connector.
// The answer never reveals whether the site id or the code was wrong.
func (a *App) HandlePair(req protocol.PairRequest) (PairResult, error) {
	denied := Fail(http.StatusForbidden, "PAIRING_REJECTED", "errors.pairing_refused")
	site, err := a.Store.Site(req.Site)
	if err != nil || req.Code == "" {
		return PairResult{}, denied
	}
	if !keys.ValidPublicKey(req.SiteKey) {
		return PairResult{}, denied
	}
	siteURL, err := parseHTTPURL(site.URL)
	if err != nil {
		return PairResult{}, denied
	}
	endpoint, err := parseHTTPURLKeepQuery(req.Endpoint)
	if err != nil || !strings.EqualFold(endpoint.Host, siteURL.Host) || (endpoint.Scheme != "https" && !a.Cfg.AllowInsecure) {
		reported := ""
		if endpoint != nil {
			reported = endpoint.Host
		}
		msg := lang.Ref("command.pair_wrong_address", lang.Params{"reported": reported, "expected": siteURL.Host})
		a.Store.Audit("connector", "", "site.pair_failed", site.Name, msg)
		a.Store.SetSiteError(site.ID, msg)
		return PairResult{}, denied
	}
	ok, err := a.Store.CompletePairing(site.ID, keys.HashToken(req.Code), req.SiteKey, endpoint.String(), req.ConnectorVersion)
	if err != nil || !ok {
		return PairResult{}, denied
	}
	a.Store.Audit("connector", "", "site.paired", site.Name, "@auditlog.site_paired")
	if a.Store.PairAuto(site.ID) {
		a.workers.Add(1)
		go a.confirmProvisioned(site.ID)
	}
	return PairResult{OK: true, Site: site.ID, Instance: a.InstanceID(),
		Fingerprint: keys.Fingerprint(a.Keys.PublicKey(), req.SiteKey), Time: time.Now().Unix()}, nil
}

// SiteFingerprint returns the fingerprint both sides display for comparison.
func (a *App) SiteFingerprint(site store.Site) string {
	if site.SiteKey == "" {
		return ""
	}
	return keys.Fingerprint(a.Keys.PublicKey(), site.SiteKey)
}

// ConfirmSite activates a pairing after the administrator compared the fingerprint.
func (a *App) ConfirmSite(ctx context.Context, site store.Site, actor string) error {
	if site.Status != "unconfirmed" {
		return Invalid("errors.site_not_awaiting_confirmation")
	}
	if err := a.Store.SetSiteStatus(site.ID, "paired"); err != nil {
		return err
	}
	site.Status = "paired"
	if site.Mode == "pull" {
		// The inventory arrives with the next poll; nobody has to wait for it here.
		a.queueReport(site, actor)
		return nil
	}
	if err := a.RefreshSite(ctx, site, actor); err != nil {
		a.Store.SetSiteError(site.ID, siteErrorText(err))
	}
	return nil
}

// ProvisionMinDays and ProvisionMaxDays bound how long a connector archive with its pairing
// package can be used.
const (
	ProvisionMinDays = 1
	ProvisionMaxDays = 30
)

// ProvisionWaits is how long a site that paired itself gets before Lighthouse asks it at its
// address, and how long between further attempts.
var ProvisionWaits = []time.Duration{4 * time.Second, 20 * time.Second, time.Minute}

// provisionFile is the file inside the connector that carries the pairing package. As PHP it
// gives nothing away when somebody asks the web server for it.
const provisionFile = "lhc-provision.php"

// ProvisionConnector builds a connector archive that pairs itself: the connector of this
// instance with a pairing package inside. The package works once, for the given number of days,
// and only for the address of the site; a new package or archive ends it. An existing pairing
// is dropped, as with any new package.
func (a *App) ProvisionConnector(ctx context.Context, site store.Site, caps []string, hideTechUser bool, days int, presetsFrom, actor, ip string) ([]byte, string, error) {
	if days < ProvisionMinDays || days > ProvisionMaxDays {
		return nil, "", InvalidP("errors.provision_days", lang.Params{"min": ProvisionMinDays, "max": ProvisionMaxDays})
	}
	// The presets are read before anything changes: a source that does not answer leaves the
	// pairing of the site as it is.
	var presets map[string]any
	source := ""
	if presetsFrom != "" {
		from, err := a.Store.Site(presetsFrom)
		if err != nil || from.RemoteID != 0 || from.Status != "paired" || from.ID == site.ID {
			return nil, "", Invalid("errors.presets_source")
		}
		if presets, err = a.connectorPresets(ctx, from, actor); err != nil {
			return nil, "", err
		}
		source = from.Name
	}
	code := keys.RandomToken(24)
	if err := a.Store.SetPairingCode(site.ID, keys.HashToken(code), time.Now().Add(time.Duration(days)*24*time.Hour).Unix(), normalizeCaps(caps), hideTechUser); err != nil {
		return nil, "", err
	}
	a.Store.SetPairAuto(site.ID, true)
	a.Store.SkipQueuedItems(site.ID, "@command.repairing")
	site, err := a.Store.Site(site.ID)
	if err != nil {
		return nil, "", err
	}
	file := "<?php\n// Pairing package for the first start of the connector. It is used once and removed.\ndefined( 'ABSPATH' ) || exit;\nreturn '" + a.pairingPackageWith(site, code, presets) + "';\n"
	data, version, ok := bundle.ConnectorWith(map[string][]byte{provisionFile: []byte(file)})
	if !ok {
		return nil, "", Fail(http.StatusInternalServerError, "NO_CONNECTOR", "errors.no_bundled_connector")
	}
	if source != "" {
		a.Store.Audit(actor, ip, "site.provision", site.Name, lang.Ref("auditlog.site_provision_presets", lang.Params{"days": days, "version": version, "count": len(presets), "source": source}))
	} else {
		a.Store.Audit(actor, ip, "site.provision", site.Name, lang.Ref("auditlog.site_provision", lang.Params{"days": days, "version": version}))
	}
	return data, bundle.Slug + ".zip", nil
}

// connectorSlug is the provider under which the connector describes its own settings.
const connectorSlug = "lighthouse-connector"

// presetsLeftOut are settings of the connector that belong to one site: its own technical user,
// the proxies in front of it and the user who inherits content.
var presetsLeftOut = map[string]bool{"hide_tech_user": true, "trusted_proxies": true, "reassign_to": true}

// maxPresets bounds the settings a pairing package carries.
const maxPresets = 200

// connectorPresets reads the settings of the connector of a site as presets for another one:
// every setting that can be changed and does not belong to that one site.
func (a *App) connectorPresets(ctx context.Context, from store.Site, actor string) (map[string]any, error) {
	data, err := a.SiteSettings(ctx, from, actor, SettingsAPI)
	if err != nil {
		return nil, err
	}
	var listing struct {
		Providers []struct {
			Slug   string `json:"slug"`
			Fields []struct {
				Key      string `json:"key"`
				Type     string `json:"type"`
				Readonly bool   `json:"readonly"`
				Value    any    `json:"value"`
			} `json:"fields"`
		} `json:"providers"`
	}
	if json.Unmarshal(data, &listing) != nil {
		return nil, Invalid("errors.presets_source")
	}
	presets := map[string]any{}
	for _, p := range listing.Providers {
		if p.Slug != connectorSlug {
			continue
		}
		for _, f := range p.Fields {
			if f.Type == "info" || f.Type == "action" || f.Readonly || presetsLeftOut[f.Key] || strings.HasPrefix(f.Key, "_") || len(presets) >= maxPresets {
				continue
			}
			switch v := f.Value.(type) {
			case bool, float64, string:
				presets[f.Key] = v
			case []any:
				list := make([]any, 0, len(v))
				for _, item := range v {
					if s, ok := item.(string); ok {
						list = append(list, s)
					}
				}
				presets[f.Key] = list
			}
		}
	}
	if len(presets) == 0 {
		return nil, Invalid("errors.presets_source")
	}
	return presets, nil
}

// confirmProvisioned confirms the pairing of a site that paired itself from a connector archive
// once the site answers a signed command at its own address: that takes the archive and the
// control of the address. A site that only polls cannot show this and waits for the
// administrator, as does one that does not answer.
func (a *App) confirmProvisioned(siteID string) {
	defer a.workers.Done()
	for _, wait := range ProvisionWaits {
		select {
		case <-a.stop:
			return
		case <-time.After(wait):
		}
		site, err := a.Store.Site(siteID)
		if err != nil || site.Status != "unconfirmed" || !a.Store.PairAuto(siteID) {
			return
		}
		if site.Mode == "pull" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		probe := site
		probe.Status = "paired"
		_, err = a.sendCommand(ctx, probe, "report", nil, systemActor, 30*time.Second, "")
		if err == nil {
			err = a.ConfirmSite(ctx, site, systemActor)
		}
		cancel()
		if err == nil {
			a.Store.SetPairAuto(siteID, false)
			a.Store.Audit(systemActor, "", "site.confirm", site.Name, "@auditlog.site_confirmed_auto")
			return
		}
	}
}
