package api

import (
	"errors"
	"lighthouse/internal/lang"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/config"
)

// mailView is the mail configuration without its secrets.
func (s *Server) mailView() map[string]any {
	c, conn, n := s.app.MailConfig(), s.app.MailConnection(), s.app.NotifySettings()
	return map[string]any{
		"status": s.app.MailStatus(), "mode": c.Mode, "method": c.Method, "from": c.From, "from_name": c.FromName, "reply_to": c.ReplyTo,
		"log_days": c.LogDays, "secret_expires": c.SecretExpires,
		"host": c.Host, "port": c.Port, "security": c.Security, "user": c.User, "has_password": c.Password != "",
		"tenant": c.Tenant, "client_id": c.ClientID, "has_secret": c.ClientSecret != "", "object_id": c.ObjectID,
		"account_kind": c.AccountKind, "account_client_id": c.AccountClientID, "has_account_secret": c.AccountSecret != "",
		"account_transport": c.AccountTransport, "account_smtp_host": c.AccountSMTPHost,
		// Secrets given by the environment are shown as such and cannot be replaced here.
		"password_env":       s.app.Cfg.Secret(config.SecretSMTPPassword) != "",
		"secret_env":         s.app.Cfg.Secret(config.SecretM365Client) != "",
		"account_secret_env": s.app.Cfg.Secret(config.SecretAccountClient) != "",
		"connection":         conn,
		"callback_url":       s.app.MailCallbackURL(),
		"app_name":           s.app.AppName(),
		"last_check":         s.app.LastMailCheck(),
		"notify":             n,
	}
}

func (s *Server) settingsMail(c *reqCtx) (any, error) {
	cur := s.app.MailConfig()
	in := cur
	in.Password, in.ClientSecret, in.AccountSecret = "", "", ""
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	in.Mode = cur.Mode
	if err := s.app.SaveMailConfig(in); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.mail", "", "@auditlog.settings_mail")
	out := map[string]any{"mail": s.mailView()}
	// Changed connection data of an active delivery are checked at once; the interface asks
	// whether to stay live when the check fails.
	if cur.Mode == app.MailLive && s.app.MailConfig().ConnectionChanged(cur) {
		check := s.app.CheckMail(c.r.Context(), c.actor())
		out["check"] = check
		out["mail"] = s.mailView()
	}
	return out, nil
}

func (s *Server) settingsNotify(c *reqCtx) (any, error) {
	in := s.app.NotifySettings()
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.app.SaveNotifySettings(in); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.notify", "", "@auditlog.settings_notify")
	return s.mailView(), nil
}

func (s *Server) settingsMailMode(c *reqCtx) (any, error) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	check, err := s.app.SetMailMode(c.r.Context(), in.Mode, c.actor())
	if err != nil {
		var ue *app.Error
		if errors.As(err, &ue) && ue.Code == "MAIL_CHECK_FAILED" {
			return map[string]any{"mail": s.mailView(), "check": check, "error": ue.Key}, nil
		}
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "settings.mail", "", lang.Ref("auditlog.mail_mode", lang.Params{"mode": "@mail_settings.mode_" + in.Mode}))
	return map[string]any{"mail": s.mailView(), "check": check}, nil
}

func (s *Server) settingsMailCheck(c *reqCtx) (any, error) {
	if !s.loginLimiter.Allow("mailcheck:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	check := s.app.CheckMail(c.r.Context(), c.actor())
	return map[string]any{"mail": s.mailView(), "check": check}, nil
}

func (s *Server) settingsMailTest(c *reqCtx) (any, error) {
	var in struct {
		To string `json:"to"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if !s.loginLimiter.Allow("mailtest:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	if err := s.app.SendTestMail(c.r.Context(), in.To, c.actor()); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "mail.test", "", lang.Ref("auditlog.test_mail", lang.Params{"to": strings.TrimSpace(in.To)}))
	return nil, nil
}

func (s *Server) settingsMailConnect(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	url, err := s.app.StartMailConnection(c.user.ID)
	if err != nil {
		return nil, err
	}
	return map[string]string{"url": url}, nil
}

func (s *Server) settingsMailDisconnect(c *reqCtx) (any, error) {
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	s.app.DisconnectMail(c.actor())
	return s.mailView(), nil
}

// mailCallback receives the answer of the Microsoft sign-in window. It belongs to the session
// of the person who started the connection; the result goes back to the mail settings.
func (s *Server) mailCallback(w http.ResponseWriter, r *http.Request) {
	c := &reqCtx{w: w, r: r, ip: s.clientIP(r)}
	back := "/#/settings/mail"
	if err := s.loadSession(c); err != nil || !c.grants.Sysadmin || c.needsFactor {
		http.Redirect(w, r, back+"?mail_connect=session", http.StatusFound)
		return
	}
	q := r.URL.Query()
	if q.Get("error") != "" {
		s.app.Log.Warn("connecting the mail account was refused", "error", q.Get("error"), "description", truncate(q.Get("error_description"), 300))
		http.Redirect(w, r, back+"?mail_connect=refused", http.StatusFound)
		return
	}
	if err := s.app.FinishMailConnection(r.Context(), c.user.ID, q.Get("state"), q.Get("code"), c.actor()); err != nil {
		s.app.Log.Warn("connecting the mail account failed", "error", err.Error())
		http.Redirect(w, r, back+"?mail_connect=failed", http.StatusFound)
		return
	}
	http.Redirect(w, r, back+"?mail_connect=ok", http.StatusFound)
}

func (s *Server) mailLog(c *reqCtx) (any, error) {
	days, _ := strconv.Atoi(c.r.URL.Query().Get("days"))
	since := int64(0)
	if days > 0 {
		since = time.Now().AddDate(0, 0, -days).Unix()
	}
	return s.app.Store.MailLog(since, c.r.URL.Query().Get("status"), 2000)
}
