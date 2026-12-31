// Package api is the HTTP layer: routing, sessions, CSRF protection, the JSON
// API for the user interface and the endpoints used by connectors.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"lighthouse/internal/lang"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/gzhttp"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"

	"github.com/alexedwards/scs/v2"

	"lighthouse/internal/keys"
	"lighthouse/internal/store"
	"lighthouse/internal/webui"
)

// Failed sign-ins: the first ones are free, then the wait doubles from signInBase up to
// signInCeiling. An hour without a further failure starts the count over. An address may
// stand for many people behind one connection, so it has more free failures than an account.
const (
	signInFree     = 5
	signInAddrFree = 20
	signInBase     = 30 * time.Second
	signInCeiling  = 15 * time.Minute
	signInForget   = time.Hour
)

// Server holds the HTTP handlers.
type Server struct {
	app          *app.App
	mux          *http.ServeMux
	static       http.Handler
	indexHTML    []byte
	loginLimiter *auth.Limiter
	connLimiter  *auth.Limiter
	pullLimiter  *auth.Limiter
	// signIn and signInAddr make failed sign-ins wait longer and longer, per account and per address.
	signIn     *auth.Backoff
	signInAddr *auth.Backoff
	// sessions is the session library; origin rejects cross-site requests of browsers.
	sessions *scs.SessionManager
	origin   crossOrigin
}

// reqCtx carries the state of one request through the handlers.
type reqCtx struct {
	w      http.ResponseWriter
	r      *http.Request
	ip     string
	sess   *session
	user   *store.User
	grants auth.Grants
	// remote marks a request of a coupled instance. Such a request only ever sees the sites this instance owns.
	remote bool
	// token is the coupling access of a remote request.
	token *store.AccessToken
	// needsFactor: the account has to set up a second factor first; until then only what that
	// takes is open to it.
	needsFactor bool
}

// language is the language of the person behind the request: the one they chose, otherwise
// that of the instance.
func (c *reqCtx) language() *lang.Language {
	if c.user != nil {
		return lang.In(c.user.Language)
	}
	return lang.Default()
}

type handler func(c *reqCtx) (any, error)

// New builds the HTTP handler of the application.
func New(a *app.App) http.Handler {
	s := &Server{
		app: a, mux: http.NewServeMux(),
		loginLimiter: auth.NewLimiter(10, 10*time.Minute),
		signIn:       auth.NewBackoff(signInFree, signInBase, signInCeiling, signInForget),
		signInAddr:   auth.NewBackoff(signInAddrFree, signInBase, signInCeiling, signInForget),
		connLimiter:  auth.NewLimiter(120, time.Minute),
		// Sites in pull mode ask every minute; many of them may share one address.
		pullLimiter: auth.NewLimiter(1200, time.Minute),
	}
	s.signIn.Now = func() time.Time { return a.Clock() }
	s.signInAddr.Now = s.signIn.Now
	dist, _ := fs.Sub(webui.Dist, "dist")
	s.static = http.FileServer(http.FS(dist))
	s.indexHTML, _ = fs.ReadFile(dist, "index.html")
	s.sessions = newSessions(a)
	s.routes()
	return s.securityHeaders(compressed(s.withCrossOrigin(s.withSessions(s.mux))))
}

// compressed sends texts the interface loads (its script and styles, JSON, exports) compressed
// to browsers that accept it. Packages, images, PDFs and the event stream go out as they are.
func compressed(next http.Handler) http.Handler {
	wrap, err := gzhttp.NewWrapper(gzhttp.MinSize(1024), gzhttp.ContentTypes([]string{
		"application/json", "text/html", "text/css", "text/javascript", "application/javascript",
		"image/svg+xml", "text/plain", "text/markdown", "text/csv",
	}))
	if err != nil {
		return next
	}
	return wrap(next)
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /healthz", s.health)
	m.HandleFunc("GET /api/state", s.public(s.state))
	m.HandleFunc("POST /api/setup", s.public(s.setup))
	m.HandleFunc("POST /api/login", s.public(s.login))
	m.HandleFunc("POST /api/login/passkey/start", s.public(s.passkeyLoginStart))
	m.HandleFunc("POST /api/login/passkey/finish", s.public(s.passkeyLoginFinish))
	m.HandleFunc("POST /api/login/passkey/second", s.public(s.loginPasskeySecond))
	m.HandleFunc("GET /auth/oidc/login", s.oidcStart)
	m.HandleFunc("GET /auth/oidc/start", s.oidcStart) // address of earlier versions
	m.HandleFunc("GET /auth/oidc/frontchannel-logout", s.oidcFrontchannelLogout)
	m.HandleFunc("GET /auth/oidc/callback", s.oidcCallback)
	m.HandleFunc("POST /auth/oidc/backchannel-logout", s.oidcBackchannelLogout)

	m.HandleFunc("POST /connector/v1/pair", s.public(s.connectorPair))
	m.HandleFunc("POST /connector/v1/heartbeat", s.connectorHeartbeat)
	m.HandleFunc("POST /connector/v1/poll", s.connectorPoll)
	m.HandleFunc("POST /connector/v1/result", s.connectorResult)
	m.HandleFunc("POST /connector/v1/catalog", s.connectorCatalog)
	m.HandleFunc("POST /connector/v1/package", s.connectorPackage)
	m.HandleFunc("GET /connector/v1/download/{token}", s.connectorDownload)
	m.HandleFunc("GET /connector/v1/transfer/{token}", s.connectorTransfer)

	m.HandleFunc("GET /api/session", s.authed(s.session))
	m.HandleFunc("POST /api/logout", s.authed(s.logout))
	m.HandleFunc("POST /api/stepup", s.authed(s.stepUpLocal))
	m.HandleFunc("POST /api/stepup/passkey/start", s.authed(s.stepUpPasskeyStart))
	m.HandleFunc("POST /api/stepup/passkey/finish", s.authed(s.stepUpPasskeyFinish))
	m.HandleFunc("POST /api/updates/pending", s.authed(s.updatesPending))
	m.HandleFunc("GET /api/account/prefs", s.authed(s.accountPrefs))
	m.HandleFunc("PUT /api/account/prefs", s.authed(s.accountPrefsSave))
	m.HandleFunc("PUT /api/account/language", s.authed(s.accountLanguage))
	m.HandleFunc("GET /api/account/security", s.authed(s.accountSecurity))
	m.HandleFunc("GET /api/account/hidden", s.authed(s.hiddenList))
	m.HandleFunc("POST /api/account/hidden", s.authed(s.hide))
	m.HandleFunc("DELETE /api/account/hidden/{kind}/{ref}", s.authed(s.unhide))
	m.HandleFunc("POST /api/account/passkeys/start", s.authed(s.passkeyAddStart))
	m.HandleFunc("POST /api/account/passkeys/finish", s.authed(s.passkeyAddFinish))
	m.HandleFunc("PATCH /api/account/passkeys/{id}", s.authed(s.passkeyRename))
	m.HandleFunc("DELETE /api/account/passkeys/{id}", s.authed(s.passkeyDelete))
	m.HandleFunc("POST /api/account/backup-codes", s.authed(s.backupCodes))
	m.HandleFunc("POST /api/account/password", s.authed(s.changePassword))
	m.HandleFunc("POST /api/account/totp/start", s.authed(s.totpStart))
	m.HandleFunc("POST /api/account/totp/enable", s.authed(s.totpEnable))
	m.HandleFunc("POST /api/account/totp/disable", s.authed(s.totpDisable))
	m.HandleFunc("GET /api/dashboard", s.authed(s.dashboard))

	m.HandleFunc("GET /api/groups", s.authed(s.groups))
	m.HandleFunc("POST /api/groups", s.admin(s.groupCreate))
	m.HandleFunc("PATCH /api/groups/{id}", s.admin(s.groupRename))
	m.HandleFunc("POST /api/groups/{id}/auto-run", s.admin(s.groupAutoRun))
	m.HandleFunc("DELETE /api/groups/{id}", s.admin(s.groupDelete))

	m.HandleFunc("GET /api/sites", s.authed(s.sites))
	m.HandleFunc("POST /api/sites", s.admin(s.siteCreate))
	m.HandleFunc("POST /api/sites/bulk", s.admin(s.siteBulk))
	m.HandleFunc("GET /api/sites/{id}", s.authed(s.siteGet))
	m.HandleFunc("PATCH /api/sites/{id}", s.admin(s.siteUpdate))
	m.HandleFunc("DELETE /api/sites/{id}", s.admin(s.siteDelete))
	m.HandleFunc("POST /api/sites/{id}/instances/{n}/approve", s.admin(s.siteInstance))
	m.HandleFunc("DELETE /api/sites/{id}/instances/{n}", s.admin(s.siteInstance))
	m.HandleFunc("PUT /api/sites/{id}/instances/{n}", s.admin(s.siteInstanceCaps))
	m.HandleFunc("POST /api/sites/{id}/protect", s.admin(s.siteProtect))
	m.HandleFunc("PUT /api/sites/{id}/security-switches", s.admin(s.siteSecurity))
	m.HandleFunc("POST /api/sites/{id}/unlock-code", s.admin(s.siteUnlockCode))
	m.HandleFunc("POST /api/sites/{id}/uninstall", s.admin(s.siteUninstall))
	m.HandleFunc("POST /api/sites/{id}/recovery-key/show", s.admin(s.siteRecoveryShow))
	m.HandleFunc("PUT /api/sites/{id}/route", s.admin(s.siteRoute))
	m.HandleFunc("GET /api/storages", s.authed(s.storagesList))
	m.HandleFunc("POST /api/storages", s.authed(s.storageCreate))
	m.HandleFunc("PUT /api/storages/repository", s.admin(s.storageRepository))
	m.HandleFunc("POST /api/storages/repository/sync", s.admin(s.storageRepositorySync))
	m.HandleFunc("PUT /api/storages/{id}", s.authed(s.storageUpdate))
	m.HandleFunc("DELETE /api/storages/{id}", s.authed(s.storageDelete))
	m.HandleFunc("POST /api/storages/{id}/check", s.authed(s.storageCheck))
	m.HandleFunc("POST /api/storages/{id}/connect", s.authed(s.storageConnect))
	m.HandleFunc("GET /auth/storage/callback", s.storageCallback)
	m.HandleFunc("GET /api/gateways", s.admin(s.gatewaysList))
	m.HandleFunc("POST /api/gateways", s.admin(s.gatewayCreate))
	m.HandleFunc("PUT /api/gateways/{id}", s.admin(s.gatewayUpdate))
	m.HandleFunc("DELETE /api/gateways/{id}", s.admin(s.gatewayDelete))
	m.HandleFunc("POST /api/gateways/{id}/token/show", s.admin(s.gatewayTokenShow))
	m.HandleFunc("POST /api/gateways/{id}/token", s.admin(s.gatewayTokenRotate))
	m.HandleFunc("POST /api/gateways/{id}/check", s.admin(s.gatewayCheck))
	m.HandleFunc("POST /api/sites/{id}/recovery-key", s.admin(s.siteRecoveryRotate))
	m.HandleFunc("POST /api/sites/{id}/pairing", s.admin(s.sitePairing))
	m.HandleFunc("POST /api/sites/{id}/provision", s.admin(s.siteProvision))
	m.HandleFunc("PUT /api/sites/{id}/capabilities", s.admin(s.siteCapabilities))
	m.HandleFunc("POST /api/sites/{id}/confirm", s.admin(s.siteConfirm))
	m.HandleFunc("POST /api/sites/{id}/refresh", s.authed(s.siteRefresh))
	m.HandleFunc("POST /api/sites/{id}/login", s.authed(s.siteLogin))
	m.HandleFunc("POST /api/sites/{id}/embed-check", s.authed(s.siteEmbedCheck))
	m.HandleFunc("GET /api/sites/{id}/settings", s.authed(s.siteSettings))
	m.HandleFunc("GET /api/sites/{id}/privacy.pdf", s.authed(s.sitePrivacyPDF))
	m.HandleFunc("GET /api/sites/{id}/gdpr", s.authed(s.siteGDPR))
	m.HandleFunc("GET /api/sites/{id}/activity", s.authed(s.siteActivity))
	m.HandleFunc("POST /api/sites/{id}/activity/fetch", s.authed(s.siteActivityFetch))
	m.HandleFunc("GET /api/sites/{id}/activity/{aid}/diff", s.authed(s.siteActivityDiff))
	m.HandleFunc("GET /api/sites/{id}/gdpr.pdf", s.authed(s.siteGDPRExport("pdf")))
	m.HandleFunc("GET /api/sites/{id}/gdpr.md", s.authed(s.siteGDPRExport("md")))
	m.HandleFunc("GET /api/sites/{id}/privacy/reports", s.authed(s.sitePrivacyReports))
	m.HandleFunc("GET /api/sites/{id}/privacy/report", s.authed(s.sitePrivacyReport))
	m.HandleFunc("PUT /api/sites/{id}/settings/{slug}", s.authed(s.siteSettingsSave))
	m.HandleFunc("POST /api/sites/{id}/settings/{slug}/options", s.authed(s.siteSettingsOptions))
	m.HandleFunc("POST /api/sites/{id}/settings/{slug}/action", s.authed(s.siteSettingsAction))
	m.HandleFunc("GET /api/security", s.authed(s.securityOverview))
	m.HandleFunc("POST /api/sites/{id}/security/check", s.authed(s.siteSecurityCheck))
	m.HandleFunc("POST /api/security/decide", s.authed(s.securityDecide))
	m.HandleFunc("GET /api/security/exceptions", s.authed(s.securityExceptions))
	m.HandleFunc("POST /api/security/exceptions", s.authed(s.securityExceptionAdd))
	m.HandleFunc("DELETE /api/security/exceptions/{id}", s.authed(s.securityExceptionDelete))
	m.HandleFunc("GET /api/sites/{id}/security/exceptions", s.authed(s.siteExceptions))
	m.HandleFunc("DELETE /api/sites/{id}/security/exceptions/{eid}", s.authed(s.siteExceptionDelete))
	m.HandleFunc("POST /api/sites/{id}/security/reset", s.authed(s.siteSecurityReset))
	m.HandleFunc("POST /api/sites/{id}/security/foreign-exception", s.authed(s.siteForeignException))
	m.HandleFunc("GET /api/advisories", s.authed(s.advisories))
	m.HandleFunc("PUT /api/settings/advisories", s.admin(s.settingsAdvisories))
	m.HandleFunc("POST /api/settings/advisories/sync", s.admin(s.settingsAdvisoriesSync))
	m.HandleFunc("POST /api/sites/{id}/security/decide", s.authed(s.siteFindingDecide))
	m.HandleFunc("POST /api/sites/{id}/security/fix", s.authed(s.siteFindingFix))
	m.HandleFunc("POST /api/sites/{id}/security/accept", s.authed(s.siteFindingAccept))
	m.HandleFunc("POST /api/sites/{id}/security/reopen", s.authed(s.siteFindingReopen))
	m.HandleFunc("POST /api/sites/{id}/manage", s.authed(s.siteManage))
	m.HandleFunc("POST /api/sites/{id}/media", s.authed(s.siteMediaUpload))

	m.HandleFunc("GET /api/repo/plugins", s.authed(s.repoPlugins))
	m.HandleFunc("GET /api/repo/plugins/{id}", s.authed(s.repoPlugin))
	m.HandleFunc("PATCH /api/repo/plugins/{id}", s.authed(s.repoPluginUpdate))
	m.HandleFunc("DELETE /api/repo/plugins/{id}", s.authed(s.repoPluginDelete))
	m.HandleFunc("POST /api/repo/plugins/{id}/archive", s.authed(s.repoPluginArchive(true)))
	m.HandleFunc("POST /api/repo/plugins/{id}/restore", s.authed(s.repoPluginArchive(false)))
	m.HandleFunc("PUT /api/repo/plugins/{id}/successor", s.authed(s.repoPluginSuccessor))
	m.HandleFunc("POST /api/repo/upload", s.authed(s.repoUpload))
	m.HandleFunc("POST /api/repo/sources", s.authed(s.sourceAdd))
	m.HandleFunc("PUT /api/repo/plugins/{id}/source", s.authed(s.sourceSet))
	m.HandleFunc("POST /api/repo/plugins/{id}/source/check", s.authed(s.sourceCheck))
	m.HandleFunc("DELETE /api/repo/plugins/{id}/source", s.authed(s.sourceRemove))
	m.HandleFunc("GET /api/bundles", s.authed(s.bundles))
	m.HandleFunc("POST /api/bundles", s.authed(s.bundleSave))
	m.HandleFunc("PUT /api/bundles/{id}", s.authed(s.bundleSave))
	m.HandleFunc("DELETE /api/bundles/{id}", s.authed(s.bundleDelete))
	m.HandleFunc("POST /api/repo/versions/{id}/release", s.authed(s.repoRelease))
	m.HandleFunc("POST /api/repo/versions/{id}/withdraw", s.authed(s.repoWithdraw))
	m.HandleFunc("DELETE /api/repo/versions/{id}", s.authed(s.repoVersionDelete))
	m.HandleFunc("GET /api/repo/versions/{id}/download", s.authed(s.repoDownload))
	m.HandleFunc("POST /api/repo/plugins/{id}/docs", s.authed(s.repoDocUpload))
	m.HandleFunc("POST /api/repo/docs/match", s.authed(s.repoDocsMatch))
	m.HandleFunc("GET /api/repo/docs/{id}/download", s.authed(s.repoDocDownload))
	m.HandleFunc("DELETE /api/repo/docs/{id}", s.authed(s.repoDocDelete))
	m.HandleFunc("GET /api/repo/categories", s.authed(s.categories))
	m.HandleFunc("DELETE /api/repo/categories/{id}", s.authed(s.categoryDelete))

	m.HandleFunc("GET /api/plugins", s.authed(s.pluginMatrix))
	m.HandleFunc("GET /api/plugins/{slug}/history", s.authed(s.pluginHistory))
	m.HandleFunc("PUT /api/sites/{id}/inventory-hours", s.admin(s.siteInventoryHours))
	m.HandleFunc("GET /api/store/search", s.authed(s.storeSearch))
	m.HandleFunc("GET /api/store/themes", s.authed(s.storeThemes))
	m.HandleFunc("GET /api/store/plugins/{slug}", s.authed(s.storePlugin))

	m.HandleFunc("GET /api/jobs", s.authed(s.jobs))
	m.HandleFunc("GET /api/jobs/running", s.authed(s.jobsRunning))
	m.HandleFunc("GET /api/jobs/live", s.authed(s.jobsLive))
	m.HandleFunc("GET /api/events", s.authed(s.eventsStream))
	m.HandleFunc("GET /api/system", s.admin(func(c *reqCtx) (any, error) { return s.app.System(), nil }))
	m.HandleFunc("POST /api/jobs", s.authed(s.jobCreate))
	m.HandleFunc("GET /api/sites/{id}/files", s.authed(s.filesList))
	m.HandleFunc("DELETE /api/sites/{id}/files", s.authed(s.filesDelete))
	m.HandleFunc("GET /api/sites/{id}/files/text", s.authed(s.filesText))
	m.HandleFunc("PUT /api/sites/{id}/files/text", s.authed(s.filesSave))
	m.HandleFunc("POST /api/sites/{id}/files/ticket", s.authed(s.filesTicket))
	m.HandleFunc("POST /api/sites/{id}/files/confirm", s.authed(s.filesConfirm))
	m.HandleFunc("GET /api/sites/{id}/files/download", s.authed(s.filesDownload))
	m.HandleFunc("PUT /api/sites/{id}/files/content", s.authed(s.filesUpload))
	m.HandleFunc("POST /api/sites/{id}/files/folder", s.authed(s.filesMkdir))
	m.HandleFunc("GET /api/sites/{id}/backups", s.authed(s.siteBackups))
	m.HandleFunc("GET /api/backups", s.authed(s.allBackups))
	m.HandleFunc("POST /api/backups/{id}/ticket", s.authed(s.backupTicketCreate))
	m.HandleFunc("GET /api/backups/tickets/{ticket}", s.authed(s.backupTicketState))
	m.HandleFunc("GET /api/backups/download", s.authed(s.backupDownload))
	m.HandleFunc("DELETE /api/backups/{id}", s.authed(s.backupDelete))
	m.HandleFunc("POST /api/backups/{id}/check", s.authed(s.backupCheck))
	m.HandleFunc("POST /api/backups/{id}/restore", s.authed(s.backupRestore))
	m.HandleFunc("POST /api/sites/{id}/backups/upload", s.authed(s.backupUploadStart))
	m.HandleFunc("PUT /api/backups/{id}/upload/{archive}", s.authed(s.backupUploadPiece))
	m.HandleFunc("POST /api/backups/{id}/upload/finish", s.authed(s.backupUploadFinish))
	m.HandleFunc("POST /api/backups/upload", s.authed(s.backupUploadFree))
	m.HandleFunc("GET /api/backup-settings", s.authed(s.backupSettingsList))
	m.HandleFunc("PUT /api/backup-settings", s.authed(s.backupSettingsChange))
	m.HandleFunc("GET /api/sites/{id}/backup-password", s.authed(s.backupPasswordGet))
	m.HandleFunc("PUT /api/sites/{id}/backup-password", s.authed(s.backupPasswordSet))
	m.HandleFunc("GET /api/restore-plugin", s.authed(s.restorePlugin))
	m.HandleFunc("GET /api/update-ignores", s.authed(s.updateIgnoreList))
	m.HandleFunc("POST /api/update-ignores", s.authed(s.updateIgnoreAdd))
	m.HandleFunc("DELETE /api/update-ignores/{id}", s.authed(s.updateIgnoreDelete))
	m.HandleFunc("GET /api/jobs/{id}", s.authed(s.jobGet))
	m.HandleFunc("GET /api/jobs/{id}/files", s.authed(s.jobFiles))
	m.HandleFunc("GET /api/job-items/{id}/file", s.authed(s.fetchedDownload))
	m.HandleFunc("POST /api/jobs/{id}/retry", s.authed(s.jobRetry))
	m.HandleFunc("POST /api/jobs/{id}/cancel", s.authed(s.jobCancel))
	m.HandleFunc("POST /api/jobs/cancel", s.authed(s.jobsCancel))
	m.HandleFunc("POST /api/jobs/{id}/dismiss", s.authed(s.jobDismiss))

	m.HandleFunc("GET /api/audit", s.admin(s.audit))
	m.HandleFunc("GET /api/notifications", s.authed(s.notifications))
	m.HandleFunc("POST /api/notifications/seen", s.authed(s.notificationsSeen))
	m.HandleFunc("GET /api/settings", s.admin(s.settingsGet))
	m.HandleFunc("PUT /api/settings/general", s.admin(s.settingsGeneral))
	m.HandleFunc("PUT /api/settings/oidc", s.admin(s.settingsOIDC))
	m.HandleFunc("POST /api/settings/oidc/check", s.admin(s.settingsOIDCCheck))
	m.HandleFunc("POST /api/settings/oidc/active", s.admin(s.settingsOIDCActive))
	m.HandleFunc("GET /api/settings/oidc/test", s.admin(s.settingsOIDCTest))
	m.HandleFunc("POST /api/settings/oidc/sync", s.admin(s.settingsOIDCSync))
	m.HandleFunc("POST /api/settings/oidc/provision", s.admin(s.settingsOIDCProvision))
	m.HandleFunc("GET /api/settings/oidc/orphans", s.admin(s.settingsOIDCOrphans))
	m.HandleFunc("POST /api/settings/oidc/orphans/delete", s.admin(s.settingsOIDCOrphansDelete))
	m.HandleFunc("GET /api/directory", s.admin(s.directory))
	m.HandleFunc("PUT /api/settings/paused", s.admin(s.settingsPaused))
	m.HandleFunc("POST /api/settings/rekey", s.admin(s.settingsRekey))
	m.HandleFunc("PUT /api/settings/mail", s.admin(s.settingsMail))
	m.HandleFunc("POST /api/settings/mail/test", s.admin(s.settingsMailTest))
	m.HandleFunc("PUT /api/settings/notify", s.admin(s.settingsNotify))
	m.HandleFunc("POST /api/settings/mail/mode", s.admin(s.settingsMailMode))
	m.HandleFunc("POST /api/settings/mail/check", s.admin(s.settingsMailCheck))
	m.HandleFunc("POST /api/settings/mail/connect", s.admin(s.settingsMailConnect))
	m.HandleFunc("POST /api/settings/mail/disconnect", s.admin(s.settingsMailDisconnect))
	m.HandleFunc("GET /api/mail/log", s.admin(s.mailLog))
	m.HandleFunc("GET /mail/oauth/callback", s.mailCallback)
	m.HandleFunc("PUT /api/settings/monitor", s.admin(s.settingsMonitor))
	m.HandleFunc("PUT /api/settings/security", s.admin(s.settingsSecurity))
	m.HandleFunc("PUT /api/settings/retention", s.admin(s.settingsRetention))
	m.HandleFunc("GET /api/activity", s.authed(s.activityList))
	m.HandleFunc("GET /api/activity.csv", s.authed(s.activityExport))
	m.HandleFunc("GET /api/activity/rules", s.authed(s.activityRules))
	m.HandleFunc("POST /api/activity/rules", s.authed(s.activityRuleSave))
	m.HandleFunc("PUT /api/activity/rules/{id}", s.authed(s.activityRuleSave))
	m.HandleFunc("DELETE /api/activity/rules/{id}", s.authed(s.activityRuleDelete))
	m.HandleFunc("GET /api/privacy", s.admin(s.privacyReport))
	m.HandleFunc("GET /api/privacy/report.md", s.admin(s.privacyExport))
	m.HandleFunc("GET /api/privacy/report.pdf", s.admin(s.privacyExportPDF))
	m.HandleFunc("GET /api/privacy/report.json", s.admin(s.privacyExportJSON))
	m.HandleFunc("GET /api/privacy/center", s.admin(s.privacyCenter))
	m.HandleFunc("GET /api/privacy/center/report", s.admin(s.privacyCenterReport))
	m.HandleFunc("POST /api/privacy/center/export.pdf", s.admin(s.privacyCenterExport))
	m.HandleFunc("GET /api/coupling", s.admin(s.couplingGet))
	m.HandleFunc("POST /api/coupling/tokens", s.admin(s.tokenCreate))
	m.HandleFunc("DELETE /api/coupling/tokens/{id}", s.admin(s.tokenDelete))
	m.HandleFunc("POST /api/coupling/remotes", s.admin(s.remoteCreate))
	m.HandleFunc("PATCH /api/coupling/remotes/{id}", s.admin(s.remoteUpdate))
	m.HandleFunc("DELETE /api/coupling/remotes/{id}", s.admin(s.remoteDelete))
	m.HandleFunc("POST /api/coupling/remotes/{id}/sync", s.admin(s.remoteSync))

	// Endpoints for coupled instances, authenticated by a coupling access instead of a session.
	const rv = "/api/remote/v1"
	m.HandleFunc("GET "+rv+"/info", s.remote(s.remoteInfo))
	m.HandleFunc("GET "+rv+"/sites", s.remote(s.sites))
	m.HandleFunc("GET "+rv+"/sites/{id}", s.remote(s.siteGet))
	m.HandleFunc("POST "+rv+"/sites/{id}/refresh", s.remote(s.siteRefresh))
	m.HandleFunc("POST "+rv+"/sites/{id}/login", s.remote(s.siteLogin))
	m.HandleFunc("POST "+rv+"/sites/{id}/embed-check", s.remote(s.siteEmbedCheck))
	m.HandleFunc("GET "+rv+"/sites/{id}/settings", s.remote(s.siteSettings))
	m.HandleFunc("PUT "+rv+"/sites/{id}/settings/{slug}", s.remote(s.siteSettingsSave))
	m.HandleFunc("POST "+rv+"/sites/{id}/settings/{slug}/options", s.remote(s.siteSettingsOptions))
	m.HandleFunc("POST "+rv+"/sites/{id}/settings/{slug}/action", s.remote(s.siteSettingsAction))
	m.HandleFunc("GET "+rv+"/sites/{id}/privacy", s.remote(s.sitePrivacyRaw))
	m.HandleFunc("GET "+rv+"/sites/{id}/activity", s.remote(s.siteActivity))
	m.HandleFunc("POST "+rv+"/sites/{id}/activity/fetch", s.remote(s.siteActivityFetch))
	m.HandleFunc("GET "+rv+"/sites/{id}/activity/{aid}/diff", s.remote(s.siteActivityDiff))
	m.HandleFunc("POST "+rv+"/sites/{id}/security/check", s.remote(s.siteSecurityCheck))
	m.HandleFunc("POST "+rv+"/sites/{id}/security/decide", s.remote(s.siteFindingDecide))
	m.HandleFunc("POST "+rv+"/sites/{id}/security/exceptions", s.remote(s.siteExceptionRemote))
	m.HandleFunc("POST "+rv+"/sites/{id}/security/reset", s.remote(s.siteSecurityReset))
	m.HandleFunc("GET "+rv+"/sites/{id}/security/exceptions", s.remote(s.siteExceptionsRemote))
	m.HandleFunc("DELETE "+rv+"/sites/{id}/security/exceptions/{eid}", s.remote(s.siteExceptionDeleteRemote))
	m.HandleFunc("POST "+rv+"/sites/{id}/manage", s.remote(s.siteManage))
	m.HandleFunc("POST "+rv+"/sites/{id}/command", s.remote(s.remoteSiteCommand))
	m.HandleFunc("POST "+rv+"/sites/{id}/media", s.remote(s.siteMediaUpload))
	m.HandleFunc("POST "+rv+"/jobs", s.remote(s.jobCreate))
	m.HandleFunc("GET "+rv+"/jobs/{id}", s.remote(s.jobGet))
	m.HandleFunc("POST "+rv+"/jobs/{id}/cancel", s.remote(s.jobCancel))
	m.HandleFunc("POST "+rv+"/packages", s.remote(s.remotePackage))
	m.HandleFunc("GET "+rv+"/repository", s.remote(s.remoteRepository))
	m.HandleFunc("GET "+rv+"/repository/versions/{id}/download", s.remote(s.remoteRepositoryDownload))

	m.HandleFunc("GET /api/export/sites.csv", s.authed(s.exportSites))
	m.HandleFunc("GET /api/export/plugins.csv", s.authed(s.exportPlugins))
	m.HandleFunc("GET /api/export/audit.csv", s.admin(s.exportAudit))
	m.HandleFunc("GET /api/mappings", s.admin(s.mappings))
	m.HandleFunc("POST /api/mappings", s.admin(s.mappingCreate))
	m.HandleFunc("DELETE /api/mappings/{id}", s.admin(s.mappingDelete))
	m.HandleFunc("GET /api/users", s.admin(s.users))
	m.HandleFunc("POST /api/users", s.admin(s.userCreate))
	m.HandleFunc("PUT /api/users/{id}/rights", s.admin(s.userRights))
	m.HandleFunc("POST /api/users/{id}/password", s.admin(s.userPassword))
	m.HandleFunc("POST /api/users/{id}/totp/start", s.admin(s.userTOTPStart))
	m.HandleFunc("POST /api/users/{id}/totp/enable", s.admin(s.userTOTPEnable))
	m.HandleFunc("POST /api/users/{id}/totp/off", s.admin(s.userSecondFactorOff))
	m.HandleFunc("POST /api/users/{id}/passkeys/off", s.admin(s.userPasskeysOff))
	m.HandleFunc("PATCH /api/users/{id}", s.admin(s.userUpdate))
	m.HandleFunc("DELETE /api/users/{id}", s.admin(s.userDelete))

	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.unknown_endpoint"))
	})
	m.HandleFunc("/", s.spa)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// form-action is intentionally not restricted: the backend hand-over posts a one-time token to the managed site.
		// Frames may show the sites that allow embedding (capability "embed") and nothing else.
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://ps.w.org https://s.w.org; frame-src 'self'"+s.app.FrameSources()+"; frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
		if !s.app.Cfg.AllowInsecure {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody(r))
		next.ServeHTTP(w, r)
	})
}

func maxBody(r *http.Request) int64 {
	if r.URL.Path == "/api/repo/upload" || (strings.HasPrefix(r.URL.Path, "/api/repo/plugins/") && strings.HasSuffix(r.URL.Path, "/docs")) {
		return 1 << 30
	}
	if strings.HasSuffix(r.URL.Path, "/media") && (strings.HasPrefix(r.URL.Path, "/api/sites/") || strings.HasPrefix(r.URL.Path, "/api/remote/v1/sites/")) {
		return 512 << 20 // several files in one form; each file is limited separately
	}
	if strings.HasPrefix(r.URL.Path, "/api/sites/") && strings.HasSuffix(r.URL.Path, "/files/content") {
		return app.FilesMaxUpload + 1
	}
	return 32 << 20
}

func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") || (strings.Contains(r.URL.Path, ".") && r.URL.Path != "/index.html") {
		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		s.static.ServeHTTP(w, r)
		return
	}
	if s.indexHTML == nil {
		http.Error(w, "The user interface is not part of this build.", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(s.indexHTML)
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.app.Store.Ping(r.Context()); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		writeJSON(w, map[string]string{"status": "unhealthy"})
		return
	}
	writeJSON(w, map[string]string{"status": "healthy", "version": s.app.Version})
}

// ---- request plumbing --------------------------------------------------------

func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	remote := net.ParseIP(host)
	if remote == nil || !s.trusted(remote) {
		if r.Header.Get("X-Forwarded-For") != "" {
			s.app.SawUntrustedProxy(remote)
		}
		return host
	}
	// Walk the forwarded chain from the right and take the first address that is not one of our proxies.
	parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil {
			break
		}
		if !s.trusted(ip) {
			return ip.String()
		}
	}
	return host
}

func (s *Server) trusted(ip net.IP) bool {
	for _, n := range s.app.Cfg.TrustedProxies {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func (s *Server) public(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &reqCtx{w: w, r: r, ip: s.clientIP(r)}
		s.finish(c, h)
	}
}

func (s *Server) authed(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := &reqCtx{w: w, r: r, ip: s.clientIP(r)}
		if err := s.loadSession(c); err != nil {
			writeError(w, err)
			return
		}
		if c.needsFactor && !factorSetupRoutes[r.Method+" "+r.URL.Path] {
			writeError(w, app.Fail(http.StatusForbidden, "SECOND_FACTOR_REQUIRED", "errors.second_factor_required"))
			return
		}
		s.finish(c, h)
	}
}

// factorSetupRoutes is what an account may call while it still has to set up its second factor:
// reading its session, signing out, confirming its sign-in, and the set-up itself.
var factorSetupRoutes = map[string]bool{
	"GET /api/session": true, "POST /api/logout": true, "POST /api/stepup": true,
	"GET /api/account/security": true, "PUT /api/account/language": true,
	"POST /api/account/totp/start": true, "POST /api/account/totp/enable": true,
	"POST /api/account/passkeys/start": true, "POST /api/account/passkeys/finish": true,
	"POST /api/account/backup-codes": true,
}

func (s *Server) admin(h handler) http.HandlerFunc {
	return s.authed(func(c *reqCtx) (any, error) {
		if !c.grants.Sysadmin {
			return nil, forbidden()
		}
		if s.hiddenTarget(c) {
			return nil, notFound()
		}
		return h(c)
	})
}

// hiddenTarget reports whether the site or group a request is about is hidden for the account.
func (s *Server) hiddenTarget(c *reqCtx) bool {
	id := c.r.PathValue("id")
	if id == "" || !c.grants.Hidden.Any() {
		return false
	}
	switch {
	case strings.HasPrefix(c.r.URL.Path, "/api/sites/"):
		site, err := s.app.Store.Site(id)
		return err == nil && c.grants.Hidden.Hides(site.ID, site.GroupID)
	case strings.HasPrefix(c.r.URL.Path, "/api/groups/"):
		gid, err := strconv.ParseInt(id, 10, 64)
		return err == nil && c.grants.Hidden.Groups[gid]
	}
	return false
}

func forbidden() error {
	return app.Fail(http.StatusForbidden, "FORBIDDEN", "errors.forbidden")
}

func notFound() error {
	return app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.not_found")
}

func (s *Server) finish(c *reqCtx, h handler) {
	res, err := h(c)
	if err == error(errHandled) {
		return
	}
	if err != nil {
		var ue *app.Error
		if !errors.As(err, &ue) {
			var ce *app.CommandError
			if errors.As(err, &ce) {
				err = app.Fail(http.StatusBadGateway, ce.Code, ce.Message)
			} else if errors.Is(err, store.ErrNotFound) {
				err = notFound()
			} else {
				id := "LH-" + time.Now().UTC().Format("060102-150405") + "-" + strings.ToUpper(keys.RandomToken(3))
				s.app.Log.Error("request failed", "error_id", id, "path", c.r.URL.Path, "error", err.Error())
				err = app.FailP(http.StatusInternalServerError, "INTERNAL", "errors.internal", lang.Params{"id": id})
			}
		}
		writeError(c.w, err)
		return
	}
	if res == nil {
		res = map[string]bool{"ok": true}
	}
	writeJSON(c.w, res)
}

func (c *reqCtx) actor() string { return c.user.Username }

func (c *reqCtx) bind(v any) error {
	dec := json.NewDecoder(io.LimitReader(c.r.Body, 4<<20))
	if err := dec.Decode(v); err != nil {
		return app.Invalid("errors.request_invalid")
	}
	return nil
}

func (c *reqCtx) pathInt(name string) (int64, error) {
	id, err := strconv.ParseInt(c.r.PathValue(name), 10, 64)
	if err != nil {
		return 0, notFound()
	}
	return id, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	var ue *app.Error
	if !errors.As(err, &ue) {
		ue = app.Fail(http.StatusInternalServerError, "INTERNAL", "errors.unexpected")
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(ue.Status)
	body := map[string]any{"code": ue.Code, "message": ue.Message}
	if ue.Key != "" {
		body["key"] = ue.Key
		if len(ue.Params) > 0 {
			body["params"] = ue.Params
		}
		if ue.Detail != "" {
			body["detail"] = ue.Detail
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"error": body})
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
