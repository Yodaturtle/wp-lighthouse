package api

import (
	"encoding/json"
	"lighthouse/internal/lang"
	"lighthouse/internal/repo"
	"net/http"
	"strings"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

// loadSettingsSite checks that plugin settings of the site may be managed by the caller.
func (s *Server) loadSettingsSite(c *reqCtx) (store.Site, error) {
	site, err := s.loadSite(c, auth.LevelManage)
	if err != nil {
		return site, err
	}
	if !app.SiteHasCap(site, protocol.CapSettings) {
		return site, app.Fail(http.StatusConflict, "NOT_ALLOWED", "errors.settings_change_not_allowed")
	}
	return site, nil
}

// siteSettings fetches the settings forms of prepared plugins live from the site.
func (s *Server) siteSettings(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	q := c.r.URL.Query()
	part := app.SettingsPart{Index: q.Get("index") == "1", Only: q.Get("plugin")}
	if part.Only != "" && !repo.ValidSlug(part.Only) {
		return nil, app.Invalid("errors.invalid_slug")
	}
	return s.app.SiteSettingsPart(c.r.Context(), site, c.actor(), s.settingsAPI(c, q.Get("api")), part)
}

// settingsAPI is the version of the settings interface for a request: what this instance shows,
// or for a coupled instance what both know.
func (s *Server) settingsAPI(c *reqCtx, asked string) string {
	if c.remote {
		return app.ClampSettingsAPI(asked)
	}
	return app.SettingsAPI
}

// siteSettingsOptions loads the choices of a field whose choices are loaded on demand.
func (s *Server) siteSettingsOptions(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		Field  string `json:"field"`
		Column string `json:"column"`
		Query  string `json:"query"`
		API    string `json:"api"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	data, err := s.app.SettingsOptions(c.r.Context(), site, c.r.PathValue("slug"), in.Field, in.Column, in.Query, c.actor(), s.settingsAPI(c, in.API))
	if err != nil {
		return nil, err
	}
	return json.RawMessage(data), nil
}

// siteSettingsAction runs an action field of a prepared plugin on the site.
func (s *Server) siteSettingsAction(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		Field string            `json:"field"`
		API   string            `json:"api"`
		File  *app.SettingsFile `json:"file"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	slug := c.r.PathValue("slug")
	what := slug + " · " + in.Field
	data, err := s.app.SettingsAction(c.r.Context(), site, slug, in.Field, in.File, c.actor(), s.settingsAPI(c, in.API))
	// A refusal of the plugin is an answer of the site, not a fault of the connection.
	err = manageError(err)
	if err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "site.settings_action_failed", site.Name, lang.Pair(what, err.Error()))
		return nil, err
	}
	var res struct {
		Message string `json:"message"`
		File    *struct {
			Name string `json:"name"`
		} `json:"file"`
	}
	json.Unmarshal(data, &res)
	// Of a file only that one went to the site or came from it is logged, never its content.
	if in.File != nil {
		what += " · ↑"
	}
	if res.File != nil {
		what += " · ↓ " + res.File.Name
	}
	s.app.Store.Audit(c.actor(), c.ip, "site.settings_action", site.Name, lang.Pair(what, clipText(res.Message, 300)))
	return json.RawMessage(data), nil
}

// clipText shortens a text from a site for the log.
func clipText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func (s *Server) siteSettingsSave(c *reqCtx) (any, error) {
	site, err := s.loadSettingsSite(c)
	if err != nil {
		return nil, err
	}
	var in struct {
		Values   map[string]any `json:"values"`
		BaseHash string         `json:"base_hash"`
		API      string         `json:"api"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	slug := c.r.PathValue("slug")
	data, err := s.app.SaveSiteSettings(c.r.Context(), site, slug, in.Values, in.BaseHash, c.actor(), s.settingsAPI(c, in.API))
	if err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "site.settings_failed", site.Name, lang.Pair(slug, err.Error()))
		return nil, err
	}
	// Only the names of the changed fields are logged, never their values.
	var res struct {
		Changed []string `json:"changed"`
	}
	json.Unmarshal(data, &res)
	s.app.Store.Audit(c.actor(), c.ip, "site.settings", site.Name, lang.Pair(slug, strings.Join(res.Changed, ", ")))
	return json.RawMessage(data), nil
}
