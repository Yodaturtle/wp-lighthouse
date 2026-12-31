package api

import (
	"net/http"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
)

func (s *Server) settingsGet(c *reqCtx) (any, error) {
	recovery := s.app.Store.Setting("recovery_public", "")
	return map[string]any{
		"app_name":               s.app.AppName(),
		"base_url":               s.app.BaseURL(),
		"stepup_required":        s.app.StepUpRequired(),
		"second_factor_required": s.app.SecondFactorRequired(),
		"language":               s.app.Language(),
		"paused":                 s.app.Paused(),
		"oidc":                   s.signInView(),
		"retention":              s.app.Retention(),
		"mail":                   s.mailView(),
		"advisories":             map[string]any{"settings": s.app.AdvisorySettings(), "state": s.app.AdvisoryState()},
		"security":               s.app.InstanceSecurity(),
		"monitor":                map[string]any{"enabled": s.app.MonitorEnabled(), "interval": int(s.app.MonitorInterval().Minutes()), "probe": s.app.SecurityProbeMode(), "inventory_hours": s.app.InventoryHours(), "inventory_scope": s.app.InventoryScope(), "workers": s.app.JobWorkers(), "security_hour": s.app.SecurityHour(), "backup_days": s.app.BackupMaxAge(), "backup_encrypt": s.app.BackupEncryptNew()},
		"server_time":            time.Now().Format("15:04"),
		"timezone":               time.Now().Location().String(),
		"instance": map[string]any{
			"id": s.app.InstanceID(), "fingerprint": keys.Fingerprint(s.app.Keys.PublicKey()),
			"recovery_fingerprint": keys.Fingerprint(recovery), "has_recovery": recovery != "",
		},
	}, nil
}

func (s *Server) settingsGeneral(c *reqCtx) (any, error) {
	in := struct {
		AppName        string `json:"app_name"`
		BaseURL        string `json:"base_url"`
		StepUpRequired bool   `json:"stepup_required"`
		Language       string `json:"language"`
		// SecondFactor: local accounts need a second factor.
		SecondFactor bool `json:"second_factor_required"`
	}{s.app.AppName(), s.app.BaseURL(), s.app.StepUpRequired(), s.app.Language(), s.app.SecondFactorRequired()}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	baseURL, err := s.app.NormalizeURL(in.BaseURL)
	if err != nil {
		return nil, app.Invalid("errors.base_url_invalid")
	}
	if strings.TrimSpace(in.AppName) == "" {
		return nil, app.Invalid("errors.name_missing")
	}
	if err := s.app.SetLanguage(in.Language); err != nil {
		return nil, err
	}
	s.app.Store.SetSetting("app_name", strings.TrimSpace(in.AppName))
	s.app.Store.SetSetting("base_url", baseURL)
	s.app.Store.SetSetting("stepup_required", boolSetting(in.StepUpRequired))
	if in.SecondFactor != s.app.SecondFactorRequired() {
		s.app.Store.SetSetting("second_factor_required", boolSetting(in.SecondFactor))
		s.app.Store.Audit(c.actor(), c.ip, "settings.second_factor", "", lang.Ref("auditlog.second_factor_required", lang.Params{"state": map[bool]string{true: "@auditlog.on", false: "@auditlog.off"}[in.SecondFactor]}))
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.general", "", "@auditlog.settings_general")
	return nil, nil
}

func boolSetting(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (s *Server) settingsPaused(c *reqCtx) (any, error) {
	var in struct {
		Paused bool `json:"paused"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	s.app.Store.SetSetting("paused", boolSetting(in.Paused))
	detail := "@auditlog.commands_resumed"
	if in.Paused {
		detail = "@auditlog.commands_paused"
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.paused", "", detail)
	cancelled := 0
	if in.Paused {
		// Nothing goes on by itself, now or once commands are sent again.
		cancelled = s.app.CancelAll(c.actor(), c.ip)
	}
	return map[string]any{"cancelled": cancelled}, nil
}

// settingsRekey moves all sites to the current (or a freshly created) instance key.
// The recovery key travels in the request body, is used once and never stored or logged.
func (s *Server) settingsRekey(c *reqCtx) (any, error) {
	var in struct {
		RecoveryKey string `json:"recovery_key"`
		Rotate      bool   `json:"rotate"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	if !s.loginLimiter.Allow("rekey:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	results, err := s.app.Rekey(c.r.Context(), in.RecoveryKey, in.Rotate, c.actor())
	if err != nil {
		return nil, err
	}
	return map[string]any{"results": results, "fingerprint": keys.Fingerprint(s.app.Keys.PublicKey())}, nil
}

// settingsSecurity stores whether the security check and the matching against vulnerability
// reports run in this instance.
func (s *Server) settingsSecurity(c *reqCtx) (any, error) {
	in := s.app.InstanceSecurity()
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.SetInstanceSecurity(in); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.security", "", securitySwitchesNote(in))
	return s.app.InstanceSecurity(), nil
}
