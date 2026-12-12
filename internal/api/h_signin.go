package api

import (
	"errors"
	"net/http"

	"lighthouse/internal/app"
	"lighthouse/internal/config"
	"lighthouse/internal/store"
)

// ---- settings of the central sign-in -----------------------------------------

// signInView is the configuration of the central sign-in without its secret, with the
// addresses to enter at the provider.
func (s *Server) signInView() map[string]any {
	oidc := s.app.OIDCSettings()
	cfg := s.app.SignInConfig()
	check := s.app.LastSignInCheck()
	base := s.app.BaseURL()
	view := map[string]any{
		"status": s.app.SignInStatus(), "enabled": oidc.Enabled, "config": cfg, "issuer": oidc.Issuer, "name": oidc.DisplayName,
		"has_secret": oidc.ClientSecret != "", "secret_env": s.app.Cfg.Secret(config.SecretOIDCClient) != "",
		"tested": s.app.SignInTested(), "directory": s.app.DirectoryEnabled(), "issuer_pattern": s.app.Entra.Issuer("{tenant}"),
		"urls": map[string]string{
			"base": base, "home": base + "/", "redirect": s.redirectURL(), "post_logout": s.postLogoutURL(),
			"backchannel": base + "/auth/oidc/backchannel-logout", "frontchannel": base + "/auth/oidc/frontchannel-logout",
			"local_login": base + "/login?local=1",
		},
	}
	if check.At != 0 {
		view["last_check"] = check
	}
	if sync := s.app.LastSync(); sync.At != 0 {
		view["last_sync"] = sync
	}
	return view
}

// settingsOIDC stores the settings. Nothing is checked or switched on by saving; only the
// changed connection data of an active sign-in are checked right away, and the interface asks
// whether it stays active when that check fails.
func (s *Server) settingsOIDC(c *reqCtx) (any, error) {
	wasEnabled := s.app.OIDCSettings().Enabled
	in := app.SignInInput{SignInConfig: s.app.SignInConfig()}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	changed, err := s.app.SaveSignIn(in)
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.oidc", "", "@auditlog.settings_oidc")
	out := map[string]any{}
	if wasEnabled && changed {
		out["check"] = s.app.CheckSignIn(c.r.Context())
	}
	out["oidc"] = s.signInView()
	return out, nil
}

func (s *Server) settingsOIDCCheck(c *reqCtx) (any, error) {
	if !s.loginLimiter.Allow("oidccheck:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	check := s.app.CheckSignIn(c.r.Context())
	return map[string]any{"oidc": s.signInView(), "check": check}, nil
}

// settingsOIDCActive switches the central sign-in on or off. Switching on only goes through
// when the connection check does; a failed check comes back with the reason instead.
func (s *Server) settingsOIDCActive(c *reqCtx) (any, error) {
	var in struct {
		Active bool `json:"active"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	check, err := s.app.SetSignInActive(c.r.Context(), in.Active)
	if err != nil {
		var ue *app.Error
		if errors.As(err, &ue) && ue.Code == "SIGNIN_CHECK_FAILED" {
			return map[string]any{"oidc": s.signInView(), "check": check, "error": ue.Key}, nil
		}
		return nil, err
	}
	detail := "@auditlog.signin_off"
	if in.Active {
		detail = "@auditlog.signin_on"
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.oidc", "", detail)
	return map[string]any{"oidc": s.signInView(), "check": check}, nil
}

// settingsOIDCTest returns the result of the test sign-in this session ran last.
func (s *Server) settingsOIDCTest(c *reqCtx) (any, error) {
	t, ok := s.app.SignInTestOf(c.sess.Ref)
	if !ok {
		return nil, notFound()
	}
	groups, _ := s.app.Store.Groups()
	return map[string]any{"test": t, "groups": groups}, nil
}

// settingsOIDCSync reads the directory anew and evaluates the accounts against it.
func (s *Server) settingsOIDCSync(c *reqCtx) (any, error) {
	if !s.loginLimiter.Allow("oidcsync:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	res, err := s.app.SyncDirectory(c.r.Context())
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.oidc", "", "@auditlog.directory_synced")
	return map[string]any{"sync": res, "oidc": s.signInView()}, nil
}

// settingsOIDCProvision previews the accounts of the directory and, with apply, creates them
// ahead of their first sign-in.
func (s *Server) settingsOIDCProvision(c *reqCtx) (any, error) {
	var in struct {
		Entries []app.EntryRef `json:"entries"`
		Apply   bool           `json:"apply"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if !in.Apply {
		rows, err := s.app.ProvisionPreview(c.r.Context(), in.Entries)
		if err != nil {
			return nil, err
		}
		return map[string]any{"rows": rows}, nil
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	created, linked, err := s.app.Provision(c.r.Context(), in.Entries, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"created": created, "linked": linked}, nil
}

// settingsOIDCOrphans lists the accounts of the provider that have no access any more.
func (s *Server) settingsOIDCOrphans(c *reqCtx) (any, error) {
	list, err := s.app.Orphans(c.r.Context())
	if err != nil {
		return nil, err
	}
	return map[string]any{"orphans": list}, nil
}

// settingsOIDCOrphansDelete removes the chosen accounts without access.
func (s *Server) settingsOIDCOrphansDelete(c *reqCtx) (any, error) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	n, err := s.app.DeleteOrphans(in.IDs, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"deleted": n}, nil
}

// linkState tells the interface how an account of the provider stands.
func linkState(l store.AccountLink) string {
	if l.OrphanedAt != 0 {
		return "no_access"
	}
	return "linked"
}
