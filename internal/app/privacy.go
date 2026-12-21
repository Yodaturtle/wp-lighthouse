package app

import (
	"lighthouse/internal/storage"
	"net/url"
	"strconv"
	"time"

	"lighthouse/internal/privacy"
	"lighthouse/internal/privacyreport"
)

// A session ends after SessionLifetime at the latest, and after SessionIdle without activity.
const (
	SessionLifetime = 12 * time.Hour
	SessionIdle     = 2 * time.Hour
)

// SessionMaxAge is the longest a session lasts, whatever the activity.
func (a *App) SessionMaxAge() time.Duration {
	hours, err := strconv.Atoi(a.Store.Setting("session_max_hours", ""))
	if err != nil || hours < 1 || hours > MaxSessionHours {
		return SessionLifetime
	}
	return time.Duration(hours) * time.Hour
}

// MaxSessionHours bounds the setting for the longest session.
const MaxSessionHours = 720

// PrivacyReport builds the privacy report from the register and the settings in force.
func (a *App) PrivacyReport() (privacyreport.Report, error) {
	schema, err := a.Store.Schema()
	if err != nil {
		return privacyreport.Report{}, err
	}
	r := a.Retention()
	mail := a.MailConfig()
	oidc := a.OIDCSettings()
	adv := a.AdvisorySettings()
	sources, _ := a.Store.SourceURLs()
	v := privacy.Values{
		AuditDays: r.AuditDays, JobDays: r.JobDays, HistoryDays: r.HistoryDays, MailLogDays: mail.LogDays, NotificationDays: r.NotificationDays, ActivityDays: r.ActivityDays, FetchedDays: r.FetchedDays, BackupDays: r.BackupDays,
		SessionHours: int(a.SessionMaxAge().Hours()), IdleHours: int(SessionIdle.Hours()),
		MailMode: mail.Mode, SignIn: oidc.Enabled, Directory: a.DirectoryEnabled(), LoginLog: a.Cfg.LoginLog != "",
		Advisories: adv.Enabled && a.VulnsEnabled(), PluginVulns: adv.Plugins && a.VulnsEnabled(), Sources: len(sources) > 0,
	}
	if cfg := a.SignInConfig(); oidc.Enabled && cfg.OrphanDelete {
		v.OrphanDays = cfg.OrphanDays
	}
	if mail.Method == MailSMTP {
		v.MailTarget = mail.Host
	} else {
		v.MailMicrosoft = true
	}
	if u, err := url.Parse(oidc.Issuer); err == nil {
		v.Issuer = u.Host
	}
	if remotes, err := a.Store.RemoteInstances(); err == nil && len(remotes) > 0 {
		v.Coupled = true
	}
	if tokens, err := a.Store.AccessTokens(); err == nil && len(tokens) > 0 {
		v.Coupled = true
	}
	if storages, err := a.Store.Storages(); err == nil {
		repo, _ := a.Store.RepositoryStorage()
		for _, st := range storages {
			groups, sites := a.Store.StorageUse(st.ID)
			use := privacy.StorageUse{Name: st.Name, Kind: st.Kind, Backups: st.Pools > 0 || groups > 0 || sites > 0, Repository: st.ID == repo.ID}
			c := storageConfig(st)
			if hosts := storage.Hosts(c); len(hosts) > 0 {
				use.Host = hosts[0]
			} else if g, err := a.Store.Gateway(c.GatewayID); c.Kind == storage.Gateway && err == nil {
				use.Host = g.Name
			}
			if use.Backups || use.Repository {
				v.Storages = append(v.Storages, use)
			}
		}
	}
	// The product with the name of this instance, so reports of several instances stay apart.
	return privacy.Build("WP Lighthouse ("+a.AppName()+")", a.Version, a.BaseURL(), a.Clock().In(time.Local), v, schema), nil
}
