package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"lighthouse/internal/lang"
	"lighthouse/internal/protocol"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// HeadersMinConnector is the first connector that sets security headers itself.
const HeadersMinConnector = "0.36.0"

// securityHeader is one of the security headers Lighthouse looks for, with the key of its
// switch in the connector and the value the connector sends when nothing else is chosen.
type securityHeader struct {
	Key, Name, Default string
}

var securityHeaders = []securityHeader{
	{"hsts", "Strict-Transport-Security", "max-age=31536000"},
	{"nosniff", "X-Content-Type-Options", "nosniff"},
	{"frame", "X-Frame-Options", "SAMEORIGIN"},
	{"referrer", "Referrer-Policy", "strict-origin-when-cross-origin"},
	{"permissions", "Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()"},
}

// HeadersReport is what the connector says about the security headers (connector 0.36).
type HeadersReport struct {
	On             map[string]bool   `json:"on"`
	HSTSAge        string            `json:"hsts_age"`
	HSTSSubdomains bool              `json:"hsts_subdomains"`
	FrameValue     string            `json:"frame_value"`
	Method         string            `json:"method"`
	Sources        map[string]string `json:"sources"`
	Notes          []string          `json:"notes"`
	CheckedAt      int64             `json:"checked_at"`
	Block          bool              `json:"block"`
}

// HeaderState says whether a security header arrives and where it comes from: upstream (in
// front of the site, not from the connector), htaccess or php (set by the connector), or
// missing.
type HeaderState struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Value  string `json:"value,omitempty"`
}

// ProviderConfig holds the lines a hosting provider or the admin of a proxy can put into the
// configuration of the web server, for the headers that are missing.
type ProviderConfig struct {
	Apache string `json:"apache"`
	Nginx  string `json:"nginx"`
}

var hstsAges = map[string]bool{"86400": true, "15552000": true, "31536000": true}

// headerValue is the value a header gets with the settings the site reported; reported values
// count only when they are one of the fixed choices.
func headerValue(h securityHeader, rep *HeadersReport) string {
	if rep == nil {
		return h.Default
	}
	switch h.Key {
	case "hsts":
		age := "31536000"
		if hstsAges[rep.HSTSAge] {
			age = rep.HSTSAge
		}
		if rep.HSTSSubdomains {
			return "max-age=" + age + "; includeSubDomains"
		}
		return "max-age=" + age
	case "frame":
		if rep.FrameValue == "DENY" {
			return "DENY"
		}
	}
	return h.Default
}

// headerStates says for every security header whether it arrived when Lighthouse looked from
// outside, and where it comes from. Headers not checked (HSTS on a site without HTTPS) are left out.
func headerStates(probe *ProbeResult, rep *HeadersReport) []HeaderState {
	if probe == nil || !probe.Reachable {
		return nil
	}
	missing := map[string]bool{}
	for _, n := range probe.MissingHeaders {
		missing[n] = true
	}
	https := probe.HTTPS || missing["Strict-Transport-Security"]
	out := make([]HeaderState, 0, len(securityHeaders))
	for _, h := range securityHeaders {
		if h.Key == "hsts" && !https {
			continue
		}
		st := HeaderState{Name: h.Name, Source: "missing", Value: probe.HeaderValues[h.Name]}
		if st.Value == "" && h.Key == "frame" {
			st.Value = probe.HeaderValues["Content-Security-Policy"]
		}
		if !missing[h.Name] {
			st.Source = "upstream"
			if rep != nil && rep.On[h.Key] && (rep.Sources[h.Key] == "htaccess" || rep.Sources[h.Key] == "php") {
				st.Source = rep.Sources[h.Key]
			}
		}
		out = append(out, st)
	}
	return out
}

// providerConfig builds the lines for Apache and Nginx for the given headers.
func providerConfig(names []string, rep *HeadersReport) *ProviderConfig {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	var apache, nginx []string
	for _, h := range securityHeaders {
		if !want[h.Name] {
			continue
		}
		v := headerValue(h, rep)
		apache = append(apache, "    Header always set "+h.Name+" \""+v+"\"")
		nginx = append(nginx, "add_header "+h.Name+" \""+v+"\" always;")
	}
	if len(apache) == 0 {
		return nil
	}
	return &ProviderConfig{
		Apache: "<IfModule mod_headers.c>\n" + strings.Join(apache, "\n") + "\n</IfModule>",
		Nginx:  strings.Join(nginx, "\n"),
	}
}

// headerNoteKeys turns the notes of the connector into texts; unknown notes are left out.
var headerNoteKeys = map[string]string{
	"not_https":             "checks.headers_note_not_https",
	"loopback_failed":       "checks.headers_note_loopback_failed",
	"site_error":            "checks.headers_note_site_error",
	"not_apache":            "checks.headers_note_not_apache",
	"htaccess_not_writable": "checks.headers_note_htaccess_not_writable",
	"htaccess_error":        "checks.headers_note_htaccess_error",
	"htaccess_ineffective":  "checks.headers_note_htaccess_ineffective",
	"foreign":               "checks.headers_note_foreign",
	"php_missing":           "checks.headers_note_php_missing",
	"php_cached":            "checks.headers_note_php_cached",
	"lost":                  "checks.headers_note_lost",
}

func headerNotes(rep *HeadersReport) []string {
	if rep == nil {
		return nil
	}
	names := map[string]string{}
	for _, h := range securityHeaders {
		names[h.Key] = h.Name
	}
	var out []string
	for _, note := range rep.Notes {
		code, key, _ := strings.Cut(note, ":")
		ref, ok := headerNoteKeys[code]
		if !ok || (key != "" && names[key] == "") {
			continue
		}
		out = append(out, lang.Ref(ref, lang.Params{"header": names[key]}))
		if len(out) == 10 {
			break
		}
	}
	return out
}

// headersBlocked says why Lighthouse cannot set the missing headers on a site, or "" when it can.
func headersBlocked(site store.Site, missing []string, rep *HeadersReport) string {
	if repo.CompareVersions(site.ConnectorVersion, HeadersMinConnector) < 0 {
		return lang.Ref("checks.headers_blocked_old", lang.Params{"min": HeadersMinConnector})
	}
	if !SiteHasCap(site, protocol.CapSettings) {
		return "@checks.headers_blocked_cap"
	}
	if rep == nil {
		return ""
	}
	// Something is left to switch on: the connector has not tried every missing header yet.
	for _, h := range securityHeaders {
		for _, n := range missing {
			if n == h.Name && !rep.On[h.Key] {
				return ""
			}
		}
	}
	return "@checks.headers_blocked_tried"
}

// decorateHeaders adds to the finding about missing headers where every header comes from and,
// when Lighthouse cannot set them, why and the lines for the hosting provider.
func decorateHeaders(f *Finding, site store.Site, probe *ProbeResult, rep Report) {
	hr := rep.Headers
	f.Headers = headerStates(probe, hr)
	if probe != nil {
		f.HeadersChecked = probe.Checked
	}
	f.HeaderNotes = headerNotes(hr)
	var missing []string
	if probe != nil {
		missing = probe.MissingHeaders
	}
	f.Blocked = headersBlocked(site, missing, hr)
	if f.Blocked != "" {
		f.Remedy, f.RemedyLabel = "", ""
	}
	f.Provider = providerConfig(missing, hr)
}

// fixHeaders switches on the connector's security headers that the look from outside found
// missing, then looks at the site again.
func (a *App) fixHeaders(ctx context.Context, site store.Site, actor string) (string, error) {
	if repo.CompareVersions(site.ConnectorVersion, HeadersMinConnector) < 0 {
		return "", FailP(http.StatusConflict, "CONNECTOR_TOO_OLD", "errors.switch_connector_too_old", lang.Params{"min": HeadersMinConnector})
	}
	if !SiteHasCap(site, protocol.CapSettings) {
		return "", Fail(http.StatusConflict, "NOT_ALLOWED", "errors.settings_cap_off")
	}
	var probe ProbeResult
	if state := a.Store.SiteSecurity(site.ID); state.Probe == "" || json.Unmarshal([]byte(state.Probe), &probe) != nil || !probe.Reachable {
		return "", Invalid("errors.headers_not_checked")
	}
	values := map[string]any{}
	for _, h := range securityHeaders {
		for _, n := range probe.MissingHeaders {
			if n == h.Name {
				values["headers_"+h.Key] = true
			}
		}
	}
	if len(values) == 0 {
		return "", Invalid("errors.finding_not_fixable")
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
				Key string `json:"key"`
			} `json:"fields"`
		} `json:"providers"`
	}
	json.Unmarshal(raw, &listing)
	hash, found := "", false
	for _, p := range listing.Providers {
		if p.Slug != "lighthouse-connector" {
			continue
		}
		hash = p.Hash
		for _, f := range p.Fields {
			if f.Key == "headers_nosniff" {
				found = true
			}
		}
	}
	if hash == "" || !found {
		return "", &CommandError{"BAD_RESPONSE", "@checks.no_header_switches"}
	}
	if _, err := a.SaveSiteSettings(ctx, site, "lighthouse-connector", values, hash, actor, SettingsAPI); err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && ce.Code == "QUEUED" {
			// A site in pull mode takes the change with its next poll.
			return "@checks.headers_queued", nil
		}
		return "", err
	}
	if _, err := a.SecurityCheckNow(ctx, site, actor); err != nil {
		return "", err
	}
	return "@checks.headers_switched_on", nil
}
