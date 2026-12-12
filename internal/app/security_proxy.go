package app

import (
	"context"
	"encoding/json"
	"lighthouse/internal/lang"
	"net"
	"net/http"
	"strings"
	"time"

	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// ProxyMinConnector is the first connector version with trusted proxies.
const ProxyMinConnector = "0.22.0"

// ProxyReport is what the connector reports about the visitor's address behind proxies.
type ProxyReport struct {
	Trusted []string `json:"trusted"`
	Loader  bool     `json:"loader"`
	Seen    *struct {
		Addr string `json:"addr"`
		At   int64  `json:"at"`
	} `json:"seen"`
}

// loginLimiters are plugins that limit sign-in attempts by the visitor's address; behind a proxy
// that is not trusted they lock everybody out at once.
var loginLimiters = map[string]string{
	"limit-login-attempts-reloaded":       "Limit Login Attempts Reloaded",
	"limit-login-attempts":                "Limit Login Attempts",
	"wp-limit-login-attempts":             "WP Limit Login Attempts",
	"wordfence":                           "Wordfence",
	"loginizer":                           "Loginizer",
	"better-wp-security":                  "Solid Security",
	"ithemes-security-pro":                "Solid Security Pro",
	"all-in-one-wp-security-and-firewall": "All-In-One Security",
	"wp-cerber":                           "WP Cerber",
	"login-lockdown":                      "Login LockDown",
	"jetpack-protect":                     "Jetpack Protect",
}

// evaluateProxy looks at the visitor's address behind a proxy (connector 0.22).
func evaluateProxy(in secInput, check func(key string, hit bool, detail string, severity ...string)) {
	p := in.rep.Proxy
	if p == nil {
		return
	}
	seen := p.Seen != nil && p.Seen.Addr != "" && in.now.Sub(time.Unix(p.Seen.At, 0)) < 7*24*time.Hour
	if !seen {
		check("proxy_untrusted", false, "")
		return
	}
	var limiters []string
	for _, pl := range in.plugins {
		if name, ok := loginLimiters[pl.Slug]; ok && pl.Active {
			limiters = append(limiters, name)
		}
	}
	params := lang.Params{"address": reportText(p.Seen.Addr, 45), "at": lang.DateTime(time.Unix(p.Seen.At, 0).In(time.Local)),
		"trusted": reportText(strings.Join(p.Trusted, ", "), 200), "limiters": limiters}
	key, keyLimited := "checks.proxy_seen", "checks.proxy_seen_limiters"
	if len(p.Trusted) > 0 {
		key, keyLimited = "checks.proxy_seen_trusted", "checks.proxy_seen_trusted_limiters"
	}
	if len(limiters) > 0 {
		check("proxy_untrusted", true, lang.Ref(keyLimited, params), SevMedium)
		return
	}
	check("proxy_untrusted", true, lang.Ref(key, params))
}

// trustSeenProxy adds the proxy the site saw last to its trusted proxies.
func (a *App) trustSeenProxy(ctx context.Context, site store.Site, actor string) (string, error) {
	if repo.CompareVersions(site.ConnectorVersion, ProxyMinConnector) < 0 {
		return "", FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.proxy_connector_too_old", lang.Params{"min": ProxyMinConnector})
	}
	if !SiteHasCap(site, protocol.CapSettings) {
		return "", Fail(http.StatusConflict, "NOT_ALLOWED", "errors.settings_cap_off")
	}
	var rep Report
	if err := json.Unmarshal([]byte(site.Report), &rep); err != nil || rep.Proxy == nil || rep.Proxy.Seen == nil || rep.Proxy.Seen.Addr == "" {
		return "", Invalid("errors.site_no_proxy")
	}
	addr := rep.Proxy.Seen.Addr
	if net.ParseIP(addr) == nil {
		return "", Invalid("errors.reported_address_invalid")
	}
	raw, err := a.SiteSettings(ctx, site, actor, SettingsAPI)
	if err != nil {
		return "", err
	}
	var listing struct {
		Providers []struct {
			Slug   string `json:"slug"`
			Hash   string `json:"hash"`
			Fields []struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			} `json:"fields"`
		} `json:"providers"`
	}
	json.Unmarshal(raw, &listing)
	hash, found := "", false
	var trusted []string
	for _, p := range listing.Providers {
		if p.Slug != "lighthouse-connector" {
			continue
		}
		hash = p.Hash
		for _, f := range p.Fields {
			if f.Key == "trusted_proxies" {
				found = true
				json.Unmarshal(f.Value, &trusted)
			}
		}
	}
	if hash == "" || !found {
		return "", &CommandError{"BAD_RESPONSE", "@checks.no_proxy_setting"}
	}
	for _, t := range trusted {
		if t == addr {
			return "", InvalidP("errors.proxy_exists", lang.Params{"address": addr})
		}
	}
	if _, err := a.SaveSiteSettings(ctx, site, "lighthouse-connector", map[string]any{"trusted_proxies": append(trusted, addr)}, hash, actor, SettingsAPI); err != nil {
		return "", err
	}
	if _, err := a.SecurityCheckNow(ctx, site, actor); err != nil {
		return "", err
	}
	return lang.Ref("checks.proxy_added", lang.Params{"address": addr}), nil
}
