// Package app holds the business logic of Lighthouse: pairing and talking to
// sites, the plugin repository and the job runner. The HTTP layer only
// translates requests into calls on App.
package app

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"lighthouse/internal/lang"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/config"
	"lighthouse/internal/events"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
	"lighthouse/internal/wid"
	"lighthouse/internal/wporg"
	"lighthouse/internal/wpvuln"
)

// Error is a failure that is safe to show to the user.
type Error struct {
	Status  int
	Code    string
	Message string
	// Key and Params name the text in the language pack; Message is its rendering.
	Key    string
	Params lang.Params
	// Detail is what another system answered; it is shown after the text, untranslated.
	Detail string
}

func (e *Error) Error() string { return e.Message }

// Fail creates a user facing error. text is a key of the language pack or a reference to one; a
// text that is neither is passed on as it is (messages relayed from sites and coupled instances).
func Fail(status int, code, text string) *Error {
	if key, params, ok := lang.Parse(text); ok {
		return FailP(status, code, key, params)
	}
	return FailP(status, code, text, nil)
}

// FailP creates a user facing error from a key of the language pack and its values.
func FailP(status int, code, key string, params lang.Params) *Error {
	if !lang.Has(key) {
		return &Error{Status: status, Code: code, Message: key}
	}
	return &Error{Status: status, Code: code, Message: lang.T(key, params), Key: key, Params: params}
}

// Invalid is a shorthand for a validation error.
func Invalid(text string) *Error { return Fail(http.StatusBadRequest, "INVALID", text) }

// InvalidP is a validation error with values for the text.
func InvalidP(key string, params lang.Params) *Error {
	return FailP(http.StatusBadRequest, "INVALID", key, params)
}

// App wires the services together.
type App struct {
	Cfg   *config.Config
	Store *store.Store
	Keys  *keys.Ring
	OIDC  *auth.OIDC
	// Keycloak reads groups and client roles when the provider is a Keycloak realm.
	Keycloak *auth.Keycloak
	// Entra reads groups, app roles and accounts when the provider is Microsoft Entra ID.
	Entra *auth.Entra
	// tests keeps the results of test sign-ins; syncMu lets one synchronisation run at a time.
	tests  signInTests
	syncMu sync.Mutex
	WPOrg  *wporg.Client
	// WID reads the security advisories of CERT-Bund.
	WID *wid.Client
	// WPVuln reads the known vulnerabilities of plugins.
	WPVuln *wpvuln.Client
	// clock is the time the application works with; tests replace it while it runs.
	clock   atomic.Pointer[func() time.Time]
	Log     *slog.Logger
	Version string
	// MailRoots overrides the certificate authorities trusted for the mail server (tests only).
	MailRoots *x509.CertPool
	// GraphLoginURL and GraphURL override the addresses of Microsoft for mail through Microsoft 365 (tests only).
	GraphLoginURL string
	GraphURL      string
	// Probe is the HTTP client of the reachability check.
	Probe *http.Client
	// PullWait is how long an interactive request waits for a site in pull mode. It stays
	// below the usual read timeout of reverse proxies.
	PullWait time.Duration

	siteHTTP     *http.Client
	remoteHTTP   *http.Client
	wake         *wakeup
	active       *activeItems
	createMu     sync.Mutex // one job at a time is checked against the open ones and stored
	stop         chan struct{}
	workers      sync.WaitGroup
	sharing      sync.Map // sites whose notes are being left on the site
	sharePending sync.Map // sites whose notes changed meanwhile
	uploadMu     sync.Mutex
	// fetchMu serialises fetching packages from the repositories of coupled instances.
	fetchMu sync.Mutex
	// pushMu serialises handing plugins over to coupled instances.
	pushMu sync.Mutex
	// alerted remembers when new findings of a site were last reported.
	alertMu sync.Mutex
	// siteLocks: one lock per site, so that a report and the findings derived from it are written in order.
	siteLocks sync.Map
	alerted   map[string]time.Time
	// Cached list of the origins that may be framed, see FrameSources.
	frameMu  sync.Mutex
	frameAt  time.Time
	frameSrc string
	syncing  sync.Mutex
	securing sync.Mutex
	// refreshing guards the automatic inventory; tried remembers the last attempt per site.
	refreshing sync.Mutex
	tried      map[string]int64
	pull       *pullQueue
	jobLimit   atomic.Int32 // parts of jobs worked on at the same time
	// recoverySent notes when the hash of a recovery key was last sent to a site.
	recoverySent sync.Map
	// routes: how sites are reached (directly or through a gateway); gatewayHTTP talks to gateways.
	routes      routeTable
	gatewayHTTP *http.Client
	transfers   transfers
	// pendingValues holds the values of settings jobs; they are not written to the database.
	pendingValues pendingValues
	advisories    advisoryCache
	pluginVulns   pluginVulnCache
	// Events tells open windows about changes; see the stream under /api/events.
	Events *events.Hub
	// setupMu lets only one first-run setup run at a time.
	setupMu sync.Mutex
	// mailer holds the queue signal and pending connections of the mail delivery.
	mailer *mailer
	// loginLog receives sign-in events when LIGHTHOUSE_LOGIN_LOG is set.
	loginLog *loginLog
	// proxy is the reverse proxy seen in front that is not entered as trusted.
	proxy proxySeen
	// poolLocks: one lock per pool of backup objects; built keeps archives put together from them.
	poolLocks sync.Map
	built     builtCache
	// storages keeps opened storages for a while; storageAuth the sign-ins at providers under
	// way; poolSync the pools whose transfer to their storage runs.
	storages    storageCache
	storageAuth sync.Map
	poolSync    sync.Map
	// activityBusy: sites whose activity is being fetched; activityAgain: fetch once more after.
	activityBusy  sync.Map
	activityAgain sync.Map
}

// New creates the application services.
func New(cfg *config.Config, st *store.Store, ring *keys.Ring, log *slog.Logger, version string) (*App, error) {
	a := &App{
		Cfg: cfg, Store: st, Keys: ring, OIDC: &auth.OIDC{}, Keycloak: &auth.Keycloak{}, Entra: &auth.Entra{}, WPOrg: wporg.New(""), WID: wid.New(""), WPVuln: wpvuln.New(""), Log: log, Version: version,
		wake: newWakeup(), active: newActiveItems(), stop: make(chan struct{}), pull: newPullQueue(),
		siteHTTP: &http.Client{
			// Redirects are not followed: a signed command must only ever reach the paired endpoint.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	a.Probe = newProbeClient()
	// Requests to sites take the route of the site: directly or through a gateway.
	a.gatewayHTTP = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
	a.siteHTTP.Transport = newRouteTransport(a, http.DefaultTransport)
	a.Probe.Transport = newRouteTransport(a, a.Probe.Transport)
	a.Events = events.New(maxEventStreams)
	st.OnChange = a.Events.Publish
	a.PullWait = 40 * time.Second
	a.remoteHTTP = newRemoteClient()
	if _, err := st.SetSettingIfMissing("instance_id", newUUID()); err != nil {
		return nil, err
	}
	st.ResetRunningItems("@command.restarted", "@jobs.cancelled_restart")
	st.SkipBrokenChains("@jobs.msg_step_skipped")
	a.mailer = newMailer()
	a.migrateMail()
	if err := a.startLoginLog(); err != nil {
		return nil, err
	}
	a.markInstalled()
	if public, present := ring.Installed(); present {
		if stored, err := st.LookupSetting("recovery_public"); err == nil && stored != "" && stored != public {
			log.Warn("the key directory belongs to a different installation than the database")
		}
	}
	if cfg.ResetTOTP {
		// The way in with the password alone: second factor, backup codes and passkeys go.
		if n := st.ClearAllTOTP(); n > 0 {
			log.Warn("second factor removed from local accounts; remove LIGHTHOUSE_RESET_TOTP again", "accounts", n)
			st.Audit(systemActor, "", "account.totp_reset", "", "@auditlog.totp_reset_env")
		}
		if n := st.DeleteAllPasskeys(); n > 0 {
			log.Warn("passkeys removed from local accounts; remove LIGHTHOUSE_RESET_TOTP again", "passkeys", n)
			st.Audit(systemActor, "", "account.passkeys_reset", "", "@auditlog.passkeys_reset_env")
		}
	}
	lang.SetDefault(a.Language())
	return a, nil
}

// Start launches the background workers.
func (a *App) Start() {
	a.ImportBundledConnector()
	a.CleanTransfers(true)
	a.jobLimit.Store(int32(a.JobWorkers()))
	for i := 0; i < MaxJobWorkers; i++ {
		a.workers.Add(1)
		go a.jobWorker(i)
	}
	a.pruneBuilt(true)
	a.migrateActivityRules()
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		a.ConvertBackups()
	}()
	a.workers.Add(3)
	go a.housekeeping()
	go a.monitor()
	go a.mailWorker()
	// A new version may show more of an evaluation (such as the day of an advisory); it is
	// computed again once from the stored reports, without mail.
	if a.Version != "" && a.Store.Setting("evaluated_with", "") != a.Version {
		a.workers.Add(1)
		go func() {
			defer a.workers.Done()
			a.recomputeOwnSites(true)
			a.Store.SetSetting("evaluated_with", a.Version)
		}()
	}
}

// maxEventStreams limits the open live streams of all windows together.
const maxEventStreams = 200

// Shutdown stops the background workers and waits for running commands.
func (a *App) Shutdown(ctx context.Context) {
	a.Events.Close()
	close(a.stop)
	done := make(chan struct{})
	go func() { a.workers.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (a *App) housekeeping() {
	defer a.workers.Done()
	// Sessions that ran out while the service was stopped and entries beyond their retention
	// period go right at the start.
	a.Store.PurgeExpired()
	a.EnforceRetention()
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-a.stop:
			return
		case <-ticker.C:
			ticks++
			if ticks%36 == 0 {
				a.startRepositorySync()
			}
			a.Store.PurgeExpired()
			a.CleanTransfers(false)
			a.EnforceRetention()
			a.identityTick()
			a.checkSources()
			a.pruneBuilt(false)
			a.checkBackupsTick()
			a.syncPendingPools()
			a.activityDigestTick()
			a.gatewayCheckTick()
		}
	}
}

// InstanceID returns the stable identifier of this installation.
func (a *App) InstanceID() string { return a.Store.Setting("instance_id", "") }

// Initialized reports whether the first-run setup has been completed. A read error counts
// as set up, so the setup never opens because the database could not be read.
func (a *App) Initialized() bool {
	v, err := a.Store.LookupSetting("initialized")
	if err != nil {
		a.Log.Error("setup state unreadable", "err", err)
		return true
	}
	return v == "1"
}

// SetupNeedsRecovery reports whether the key directory belongs to an installation that was
// set up before; a new setup then needs that installation's recovery key.
func (a *App) SetupNeedsRecovery() bool {
	_, present := a.Keys.Installed()
	return present
}

// markInstalled writes the installation marker into the key directory when it is missing,
// also for installations set up before the marker existed.
func (a *App) markInstalled() {
	if _, present := a.Keys.Installed(); present {
		return
	}
	v, err := a.Store.LookupSetting("initialized")
	if err != nil || v != "1" {
		return
	}
	public, err := a.Store.LookupSetting("recovery_public")
	if err != nil || public == "" {
		return
	}
	if err := a.Keys.MarkInstalled(public, a.Clock().Unix()); err != nil {
		a.Log.Error("installation marker not written", "err", err)
	}
}

// BaseURL returns the public address of Lighthouse without a trailing slash.
func (a *App) BaseURL() string { return strings.TrimRight(a.Store.Setting("base_url", ""), "/") }

// AppName returns the configured display name.
func (a *App) AppName() string { return a.Store.Setting("app_name", DefaultAppName) }

// DefaultAppName is what the instance is called until somebody names it.
const DefaultAppName = "WP Lighthouse"

// Language is the language of the instance: of the sign-in page, of mails and documents, and
// of the interface for everybody who chose none.
func (a *App) Language() string { return a.Store.Setting("language", lang.Base) }

// SetLanguage chooses the language of the instance.
func (a *App) SetLanguage(code string) error {
	if !lang.Valid(code) {
		return Invalid("errors.language_unknown")
	}
	a.Store.SetSetting("language", code)
	lang.SetDefault(code)
	return nil
}

// Go runs work in the background; stopping Lighthouse waits for it.
func (a *App) Go(work func()) {
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		work()
	}()
}

// Paused reports whether sending commands to sites is halted.
func (a *App) Paused() bool { return a.Store.Setting("paused", "") == "1" }

// LocalLoginEnabled reports whether local accounts may sign in. They always may: the way in
// without the identity provider must not depend on a setting or on the environment.
func (a *App) LocalLoginEnabled() bool { return true }

// StepUpRequired reports whether sensitive actions need a fresh authentication.
func (a *App) StepUpRequired() bool { return a.Store.Setting("stepup_required", "1") == "1" }

// SecondFactorRequired reports whether local accounts need a second factor (authenticator app
// or passkey) to work with the instance.
func (a *App) SecondFactorRequired() bool {
	return a.Store.Setting("second_factor_required", "0") == "1"
}

// HasSecondFactor reports whether an account signs in with more than its password.
func (a *App) HasSecondFactor(user store.User) bool {
	if user.TOTPEnabled {
		return true
	}
	passkeys, err := a.Store.Passkeys(user.ID)
	return err == nil && len(passkeys) > 0
}

// NeedsSecondFactor reports whether an account has to set up a second factor before it may do
// anything else: one is required, the account is local, has none and is not exempt. Central
// accounts are protected at the identity provider.
func (a *App) NeedsSecondFactor(user store.User) bool {
	return a.SecondFactorRequired() && user.Kind == "local" && !user.FactorExempt && !a.HasSecondFactor(user)
}

// StepUpWindow is how long a fresh authentication stays valid.
const StepUpWindow = 15 * time.Minute

// Setup performs the first-run initialisation and returns the private recovery key.
// The key is shown exactly once; only its public half is stored, in the database and in the
// key directory. When the key directory already belongs to an installation, the setup needs
// that installation's recovery key and keeps it; no new key is returned then.
func (a *App) Setup(appName, baseURL, username, password, recoveryKey, language string) (string, error) {
	a.setupMu.Lock()
	defer a.setupMu.Unlock()
	initialized := Fail(http.StatusConflict, "ALREADY_INITIALIZED", "errors.already_initialized")
	if a.Initialized() {
		return "", initialized
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return "", Invalid("errors.username_missing")
	}
	if err := auth.ValidatePassword(password); err != nil {
		return "", Invalid(err.Error())
	}
	baseURL, err := a.NormalizeURL(baseURL)
	if err != nil {
		return "", Invalid("errors.base_url_invalid")
	}
	if language == "" {
		language = a.Language()
	} else if !lang.Valid(language) {
		return "", Invalid("errors.language_unknown")
	}
	private, public := "", ""
	if known, present := a.Keys.Installed(); present {
		given, err := keys.PublicFromSeed(strings.TrimSpace(recoveryKey))
		if known == "" || err != nil || given != known {
			return "", Fail(http.StatusForbidden, "RECOVERY_REQUIRED", "errors.recovery_key_wrong_installation")
		}
		public = known
	} else {
		if private, public, err = keys.NewRecoveryKey(); err != nil {
			return "", err
		}
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(appName) == "" {
		appName = DefaultAppName
	}
	settings := map[string]string{"app_name": strings.TrimSpace(appName), "base_url": baseURL, "recovery_public": public, "language": language}
	if err := a.Store.Initialize(username, hash, settings); err != nil {
		if errors.Is(err, store.ErrInitialized) {
			return "", initialized
		}
		return "", err
	}
	if private != "" {
		if err := a.Keys.MarkInstalled(public, a.Clock().Unix()); err != nil {
			// The next start writes the marker from the database.
			a.Log.Error("installation marker not written", "err", err)
		}
	}
	lang.SetDefault(language)
	if groups, _ := a.Store.Groups(); len(groups) == 0 {
		a.Store.CreateGroup(lang.T("sites.default_group", nil))
	}
	if private == "" {
		a.Store.Audit(username, "", "setup", "", "@auditlog.setup_recovery")
	} else {
		a.Store.Audit(username, "", "setup", "", "@auditlog.setup")
	}
	return private, nil
}

// NormalizeURL validates an http(s) address and strips trailing slashes.
func (a *App) NormalizeURL(raw string) (string, error) {
	u, err := parseHTTPURL(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "https" && !a.Cfg.AllowInsecure {
		return "", errors.New("https required")
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/"), nil
}

func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Clock is the current time as the application sees it.
func (a *App) Clock() time.Time {
	if fn := a.clock.Load(); fn != nil {
		return (*fn)()
	}
	return time.Now()
}

// SetClock replaces the time the application works with.
func (a *App) SetClock(fn func() time.Time) {
	a.clock.Store(&fn)
}

// siteLock returns the lock of a site for one kind of work ("report", "findings"), so that two
// reports or two recomputations of the findings of one site are not written interleaved.
func (a *App) siteLock(kind, siteID string) *sync.Mutex {
	mu, _ := a.siteLocks.LoadOrStore(kind+":"+siteID, &sync.Mutex{})
	return mu.(*sync.Mutex)
}
