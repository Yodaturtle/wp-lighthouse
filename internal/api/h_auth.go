package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"lighthouse/internal/lang"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

func (s *Server) state(c *reqCtx) (any, error) {
	oidc := s.app.OIDCSettings()
	initialized := s.app.Initialized()
	return map[string]any{
		"initialized":    initialized,
		"setup_recovery": !initialized && s.app.SetupNeedsRecovery(),
		"app_name":       s.app.AppName(),
		"version":        s.app.Version,
		"oidc_enabled":   oidc.Enabled,
		"passkeys":       s.app.PasskeysAvailable(),
		"oidc_name":      oidc.DisplayName,
		"oidc_auto":      oidc.Enabled && oidc.AutoRedirect,
		"language":       s.app.Language(),
		"languages":      lang.Codes(),
	}, nil
}

// postLogoutURL is where the identity provider sends the browser after signing out. The sign-in
// page then does not redirect to the provider again.
func (s *Server) postLogoutURL() string {
	return s.app.BaseURL() + "/logged-out"
}

func (s *Server) setup(c *reqCtx) (any, error) {
	if !s.loginLimiter.Allow("setup:" + c.ip) {
		s.app.AuthFailed(c.ip, "", app.AuthRateLimited, app.ScopeSetup)
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	var in struct {
		AppName  string `json:"app_name"`
		BaseURL  string `json:"base_url"`
		Username string `json:"username"`
		Password string `json:"password"`
		Recovery string `json:"recovery_key"`
		Language string `json:"language"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	recovery, err := s.app.Setup(in.AppName, in.BaseURL, in.Username, in.Password, in.Recovery, in.Language)
	var failure *app.Error
	if errors.As(err, &failure) && failure.Code == "RECOVERY_REQUIRED" {
		s.app.Store.Audit(strings.TrimSpace(in.Username), c.ip, "setup.denied", "", "@auditlog.setup_denied")
		s.app.AuthFailed(c.ip, strings.TrimSpace(in.Username), app.AuthInvalidRecoveryKey, app.ScopeSetup)
	}
	if err != nil {
		return nil, err
	}
	user, err := s.app.Store.LocalUserByName(strings.TrimSpace(in.Username))
	if err != nil {
		return nil, err
	}
	if err := s.startSession(c, user, auth.AdminGrants()); err != nil {
		return nil, err
	}
	return map[string]any{"recovery_key": recovery}, nil
}

func (s *Server) login(c *reqCtx) (any, error) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	denied := app.Fail(http.StatusUnauthorized, "LOGIN_FAILED", "errors.login_failed")
	ipKey, userKey := auth.BackoffKey("ip", c.ip), auth.BackoffKey("user", in.Username)
	if err := s.signInWait(c, in.Username, ipKey, userKey); err != nil {
		return nil, err
	}
	failed := func(name, detail, reason string) {
		s.signInAddr.Fail(ipKey)
		s.signIn.Fail(userKey)
		s.app.Store.Audit(name, c.ip, "login.failed", "", detail)
		s.app.AuthFailed(c.ip, name, reason, app.ScopeLogin)
	}
	user, err := s.app.Store.LocalUserByName(strings.TrimSpace(in.Username))
	if err != nil {
		// Spend comparable time for unknown users so the answer does not reveal which names exist.
		auth.VerifyPassword("$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHRzYWx0c2FsdA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", in.Password)
		failed(truncate(in.Username, 200), "@auditlog.login_failed_local", app.AuthInvalidCredentials)
		return nil, denied
	}
	// The password is checked for a locked account as well, so the time of the answer does not tell them apart.
	if right := auth.VerifyPassword(user.PasswordHash, in.Password); user.Disabled || !right {
		failed(user.Username, "@auditlog.login_failed_local", app.AuthInvalidCredentials)
		return nil, denied
	}
	// An account with a passkey or an authenticator app never signs in with its password alone.
	passkeys := s.app.HasPasskeys(user.ID)
	if passkeys || user.TOTPEnabled {
		if strings.TrimSpace(in.Code) == "" {
			// The password was right; only now the client learns what else is needed.
			if passkeys && s.app.PasskeysAvailable() {
				id, options, err := s.app.PasskeySecondStart(user)
				if err != nil {
					return nil, err
				}
				return map[string]any{"passkey_required": true, "id": id, "options": options, "code_allowed": user.TOTPEnabled}, nil
			}
			if !user.TOTPEnabled {
				// The passkeys of the account cannot be used under this address, and there is no code to take their place.
				failed(user.Username, "@auditlog.login_failed_passkey", app.AuthInvalidSecondFactor)
				return nil, app.Fail(http.StatusUnauthorized, "PASSKEY_UNAVAILABLE", "errors.passkey_unavailable_here")
			}
			return nil, app.Fail(http.StatusUnauthorized, "TOTP_REQUIRED", "errors.totp_required")
		}
		// A code stands in for the passkey only where the account has a second factor that issues codes.
		if !user.TOTPEnabled {
			failed(user.Username, "@auditlog.login_failed_totp", app.AuthInvalidSecondFactor)
			return nil, app.Fail(http.StatusUnauthorized, "TOTP_INVALID", "errors.code_wrong_or_used")
		}
		if err := s.checkSecondFactor(c, user, in.Code); err != nil {
			failed(user.Username, "@auditlog.login_failed_totp", app.AuthInvalidSecondFactor)
			return nil, err
		}
	}
	// The account starts over; the address keeps its failures until they run out by themselves,
	// so signing in with one account does not clear the way for guessing at another.
	s.signIn.Reset(userKey)
	if err := s.startSession(c, user, auth.LocalGrants(user.Rights)); err != nil {
		return nil, err
	}
	s.app.Store.Audit(user.Username, c.ip, "login", "", "@auditlog.login_local")
	s.app.AuthSuccess(c.ip, user.Username, "password")
	return nil, nil
}

// loginPasskeySecond completes a sign-in with password with the passkey of the account.
func (s *Server) loginPasskeySecond(c *reqCtx) (any, error) {
	var in passkeyAnswer
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	ipKey := auth.BackoffKey("ip", c.ip)
	if err := s.signInWait(c, "", ipKey, ""); err != nil {
		return nil, err
	}
	user, err := s.app.PasskeySecondFinish(in.ID, in.Credential)
	if err != nil {
		s.signInAddr.Fail(ipKey)
		if user.ID != 0 {
			s.signIn.Fail(auth.BackoffKey("user", user.Username))
		}
		s.app.Store.Audit(user.Username, c.ip, "login.failed", "", "@auditlog.login_failed_passkey")
		s.app.AuthFailed(c.ip, user.Username, app.AuthInvalidPasskey, app.ScopeLogin)
		return nil, err
	}
	if !s.app.LocalLoginEnabled() {
		return nil, app.Fail(http.StatusUnauthorized, "PASSKEY_FAILED", "errors.passkey_login_failed")
	}
	s.signIn.Reset(auth.BackoffKey("user", user.Username))
	if err := s.startSession(c, user, auth.LocalGrants(user.Rights)); err != nil {
		return nil, err
	}
	s.app.Store.Audit(user.Username, c.ip, "login", "", "@auditlog.login_password_passkey")
	s.app.AuthSuccess(c.ip, user.Username, "password+passkey")
	return nil, nil
}

// signInWait refuses a sign-in while the address or the account still has to wait after
// failed attempts, and says for how long.
// A sign-in that names no account yet passes an empty userKey.
func (s *Server) signInWait(c *reqCtx, name, ipKey, userKey string) error {
	wait := s.signInAddr.Wait(ipKey)
	if userKey != "" {
		wait = max(wait, s.signIn.Wait(userKey))
	}
	if wait <= 0 {
		return nil
	}
	s.app.AuthFailed(c.ip, truncate(name, 200), app.AuthRateLimited, app.ScopeLogin)
	seconds := int(wait.Seconds()) + 1
	c.w.Header().Set("Retry-After", strconv.Itoa(seconds))
	if seconds <= 90 {
		return app.FailP(http.StatusTooManyRequests, "RATE_LIMITED", "errors.sign_in_wait_seconds", lang.Params{"count": seconds})
	}
	return app.FailP(http.StatusTooManyRequests, "RATE_LIMITED", "errors.sign_in_wait_minutes", lang.Params{"count": (seconds + 59) / 60})
}

func (s *Server) logout(c *reqCtx) (any, error) {
	s.endSession(c)
	// A central account is signed out at the provider as well, otherwise the next visit would
	// sign it in again right away.
	if oidc := s.app.OIDCSettings(); oidc.Enabled && s.app.SignInConfig().ProviderLogout && c.user.Kind == "oidc" && c.sess.IDToken != "" {
		if target := s.app.OIDC.EndSessionURL(c.r.Context(), oidc, c.sess.IDToken, s.postLogoutURL()); target != "" {
			return map[string]any{"logout_url": target}, nil
		}
	}
	return nil, nil
}

func (s *Server) session(c *reqCtx) (any, error) {
	stepUpUntil := c.sess.StepUpAt + int64(app.StepUpWindow.Seconds())
	if !s.app.StepUpRequired() {
		stepUpUntil = c.sess.ExpiresAt
	}
	passkeys, _ := s.app.Store.Passkeys(c.user.ID)
	notices := []app.Notice{}
	if c.grants.Sysadmin {
		notices = s.app.AdminNotices()
	}
	return map[string]any{
		"notices":      notices,
		"user":         c.user,
		"passkeys":     len(passkeys),
		"grants":       c.grants,
		"has_access":   c.grants.Any(),
		"stepup_until": stepUpUntil,
		"app_name":     s.app.AppName(),
		"version":      s.app.Version,
		"paused":       s.app.Paused(),
		"language":     c.language().Code(),
		"security":     s.app.InstanceSecurity(),
		// The second factor: whether local accounts need one, and whether this one still has to set it up.
		"second_factor_required": s.app.SecondFactorRequired(),
		"second_factor_setup":    c.needsFactor,
	}, nil
}

// stepUpLocal confirms the password of a local account again.
func (s *Server) stepUpLocal(c *reqCtx) (any, error) {
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if c.user.Kind != "local" {
		return nil, app.Invalid("errors.confirm_via_central")
	}
	if !s.loginLimiter.Allow("stepup:" + c.ip) {
		s.app.AuthFailed(c.ip, c.actor(), app.AuthRateLimited, app.ScopeStepUp)
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	if !auth.VerifyPassword(c.user.PasswordHash, in.Password) {
		s.app.Store.Audit(c.actor(), c.ip, "stepup.failed", "", "@auditlog.stepup_failed")
		s.app.AuthFailed(c.ip, c.actor(), app.AuthInvalidCredentials, app.ScopeStepUp)
		return nil, app.Fail(http.StatusUnauthorized, "LOGIN_FAILED", "errors.password_wrong")
	}
	// Who has a passkey confirms with it, or with a code where the account has an authenticator app.
	if s.app.HasPasskeys(c.user.ID) && !c.user.TOTPEnabled {
		return nil, app.Fail(http.StatusUnauthorized, "PASSKEY_REQUIRED", "errors.confirm_with_passkey")
	}
	if c.user.TOTPEnabled {
		if err := s.checkSecondFactor(c, *c.user, in.Code); err != nil {
			s.app.Store.Audit(c.actor(), c.ip, "stepup.failed", "", "@auditlog.login_failed_totp")
			s.app.AuthFailed(c.ip, c.actor(), app.AuthInvalidSecondFactor, app.ScopeStepUp)
			return nil, err
		}
	}
	s.confirmed(c)
	s.markStepUp(c)
	return nil, nil
}

// ---- second factor of local accounts ----------------------------------------

// checkTOTP verifies a code of the authenticator app. Every code works once.
func (s *Server) checkTOTP(user store.User, code string) error {
	invalid := app.Fail(http.StatusUnauthorized, "TOTP_INVALID", "errors.code_wrong_or_used")
	secret, err := s.app.Keys.Decrypt(user.TOTPSecret)
	if err != nil || secret == "" {
		return invalid
	}
	step, ok := auth.VerifyTOTP(secret, code, time.Now())
	if !ok || !s.app.Store.UseTOTPStep(user.ID, step) {
		return invalid
	}
	return nil
}

// enableTOTP switches the second factor of an account on once a code proves that the secret
// arrived in an authenticator app.
func (s *Server) enableTOTP(user store.User, code string) error {
	secret, err := s.app.Keys.Decrypt(user.TOTPSecret)
	if err != nil {
		return err
	}
	step, ok := auth.VerifyTOTP(secret, code, time.Now())
	if !ok {
		return app.Fail(http.StatusUnauthorized, "TOTP_INVALID", "errors.code_wrong")
	}
	return s.app.Store.EnableTOTP(user.ID, step)
}

// localAccount makes sure the caller is a local account and knows its password.
func (s *Server) localAccount(c *reqCtx, password string) error {
	if c.user.Kind != "local" {
		return app.Invalid("errors.totp_central_account")
	}
	if !s.loginLimiter.Allow("stepup:" + c.ip) {
		return app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	if !auth.VerifyPassword(c.user.PasswordHash, password) {
		return app.Fail(http.StatusUnauthorized, "LOGIN_FAILED", "errors.password_wrong")
	}
	return nil
}

// confirmed forgets the failed attempts once password and, where needed, code were right.
func (s *Server) confirmed(c *reqCtx) { s.loginLimiter.Reset("stepup:" + c.ip) }

// totpStart creates a new secret. The second factor only becomes active once a code confirms it.
func (s *Server) totpStart(c *reqCtx) (any, error) {
	var in struct {
		Password string `json:"password"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.localAccount(c, in.Password); err != nil {
		return nil, err
	}
	if c.user.TOTPEnabled {
		return nil, app.Fail(http.StatusConflict, "TOTP_ACTIVE", "errors.totp_already_on")
	}
	secret, uri, err := auth.NewTOTPKey(s.app.AppName(), c.user.Username)
	if err != nil {
		return nil, err
	}
	enc, err := s.app.Keys.Encrypt(secret)
	if err != nil {
		return nil, err
	}
	if err := s.app.Store.SetTOTPSecret(c.user.ID, enc); err != nil {
		return nil, err
	}
	s.confirmed(c)
	return map[string]any{"secret": secret, "uri": uri}, nil
}

func (s *Server) totpEnable(c *reqCtx) (any, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if c.user.Kind != "local" || c.user.TOTPSecret == "" || c.user.TOTPEnabled {
		return nil, app.Invalid("errors.totp_not_started")
	}
	if !s.loginLimiter.Allow("stepup:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	if err := s.enableTOTP(*c.user, in.Code); err != nil {
		return nil, err
	}
	s.confirmed(c)
	s.app.Store.Audit(c.actor(), c.ip, "account.totp_on", "", "@auditlog.user_totp_on")
	return nil, nil
}

func (s *Server) totpDisable(c *reqCtx) (any, error) {
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.localAccount(c, in.Password); err != nil {
		return nil, err
	}
	if c.user.TOTPEnabled {
		if err := s.checkSecondFactor(c, *c.user, in.Code); err != nil {
			return nil, err
		}
	}
	if err := s.lastFactorKept(c, false); err != nil {
		return nil, err
	}
	if err := s.app.Store.ClearTOTP(c.user.ID); err != nil {
		return nil, err
	}
	s.confirmed(c)
	s.app.Store.Audit(c.actor(), c.ip, "account.totp_off", "", "@auditlog.user_totp_off")
	return nil, nil
}

func (s *Server) changePassword(c *reqCtx) (any, error) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if c.user.Kind != "local" {
		return nil, app.Invalid("errors.password_central_account")
	}
	if !s.loginLimiter.Allow("stepup:"+c.ip) || !auth.VerifyPassword(c.user.PasswordHash, in.Current) {
		return nil, app.Fail(http.StatusUnauthorized, "LOGIN_FAILED", "errors.current_password_wrong")
	}
	if err := auth.ValidatePassword(in.New); err != nil {
		return nil, app.Invalid(err.Error())
	}
	hash, err := auth.HashPassword(in.New)
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "account.password", "", "@auditlog.account_password")
	return nil, s.app.Store.SetPasswordHash(c.user.ID, hash, c.sess.Ref)
}

// ---- OpenID Connect ----------------------------------------------------------

func (s *Server) redirectURL() string { return s.app.BaseURL() + "/auth/oidc/callback" }

func (s *Server) oidcFail(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/#/login?error="+url.QueryEscape(code), http.StatusFound)
}

func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	settings := s.app.OIDCSettings()
	purpose := r.URL.Query().Get("purpose")
	// A test runs with the stored settings before they are switched on.
	if (!settings.Enabled && purpose != "test") || !s.app.Initialized() {
		s.oidcFail(w, r, "oidc_disabled")
		return
	}
	ip := s.clientIP(r)
	// Several people behind one office address sign in this way; the limit only stops floods.
	if !s.connLimiter.Allow("oidc:" + ip) {
		s.oidcFail(w, r, "rate_limited")
		return
	}
	st := store.OIDCState{
		State: keys.RandomToken(24), Nonce: keys.RandomToken(24), Verifier: keys.RandomToken(48),
		Purpose: "login", ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
	}
	switch purpose {
	case "stepup":
		c := &reqCtx{w: w, r: r, ip: ip}
		if err := s.loadSession(c); err != nil || c.user.Kind != "oidc" {
			s.oidcFail(w, r, "session")
			return
		}
		st.Purpose, st.SessionRef = "stepup", c.sess.Ref
		// In its own window the confirmation leaves the page that asked for it untouched.
		if r.URL.Query().Get("popup") == "1" {
			st.Purpose = "stepup-popup"
		}
	case "test":
		// Only an administrator tries the settings; the result goes to the session that asked.
		c := &reqCtx{w: w, r: r, ip: ip}
		if err := s.loadSession(c); err != nil || !c.grants.Sysadmin || c.needsFactor {
			s.oidcFail(w, r, "session")
			return
		}
		st.Purpose, st.SessionRef = "test", c.sess.Ref
	}
	fresh := strings.HasPrefix(st.Purpose, "stepup") || st.Purpose == "test"
	target, err := s.app.OIDC.AuthURL(r.Context(), settings, s.redirectURL(), st.State, st.Nonce, st.Verifier, fresh)
	if err != nil {
		s.app.Log.Warn("oidc discovery failed", "error", err.Error())
		if st.Purpose == "test" {
			s.app.KeepSignInTest(st.SessionRef, app.SignInTest{Error: "@errors.oidc_issuer_unreachable"})
			http.Redirect(w, r, "/#/signin-test", http.StatusFound)
			return
		}
		s.oidcFail(w, r, "provider")
		return
	}
	if err := s.app.Store.SaveOIDCState(st); err != nil {
		s.oidcFail(w, r, "internal")
		return
	}
	// The sign-in belongs to the browser that started it: only that browser holds this cookie,
	// so an answer of the provider that is passed to somebody else's browser is refused.
	http.SetCookie(w, &http.Cookie{
		Name: oidcStateCookie(st.State), Value: st.State, Path: "/auth/oidc", MaxAge: 600,
		HttpOnly: true, Secure: !s.app.Cfg.AllowInsecure, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, target, http.StatusFound)
}

// oidcStateCookie names the cookie that ties a sign-in at the provider to the browser. Every
// sign-in has its own, so two windows do not get in each other's way.
func oidcStateCookie(state string) string {
	var b strings.Builder
	for _, r := range state {
		if b.Len() >= 16 {
			break
		}
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return "lh_oidc_" + b.String()
}

// oidcStateBound reports whether the request comes from the browser that started the sign-in
// with this state, and removes the cookie of that sign-in.
func (s *Server) oidcStateBound(w http.ResponseWriter, r *http.Request, state string) bool {
	if state == "" {
		return false
	}
	name := oidcStateCookie(state)
	cookie, err := r.Cookie(name)
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/auth/oidc", MaxAge: -1, HttpOnly: true, Secure: !s.app.Cfg.AllowInsecure, SameSite: http.SameSiteLaxMode})
	return err == nil && subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(state)) == 1
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	c := &reqCtx{w: w, r: r, ip: s.clientIP(r)}
	bound := s.oidcStateBound(w, r, q.Get("state"))
	st, err := s.app.Store.TakeOIDCState(q.Get("state"))
	if err != nil || !bound {
		s.oidcFail(w, r, "state")
		return
	}
	if st.Purpose == "test" {
		s.signInTestCallback(c, st, q.Get("code"))
		return
	}
	if q.Get("code") == "" {
		s.oidcFail(w, r, "state")
		return
	}
	settings := s.app.OIDCSettings()
	if !settings.Enabled {
		s.oidcFail(w, r, "oidc_disabled")
		return
	}
	identity, err := s.app.OIDC.Exchange(r.Context(), settings, s.redirectURL(), q.Get("code"), st.Nonce, st.Verifier)
	if err != nil {
		s.app.Log.Warn("oidc sign-in failed", "error", err.Error())
		s.app.Store.Audit("", c.ip, "login.failed", "", "@auditlog.login_failed_central")
		s.app.AuthFailed(c.ip, "", app.AuthProviderFailed, app.ScopeLogin)
		s.oidcFail(w, r, "exchange")
		return
	}

	if strings.HasPrefix(st.Purpose, "stepup") {
		back := "/#/stepup?"
		if st.Purpose == "stepup-popup" {
			back += "popup=1&"
		}
		// The confirmation comes back in the browser that asked for it, with the same session.
		if err := s.loadSession(c); err != nil || c.sess.Ref == "" || c.sess.Ref != st.SessionRef {
			s.oidcFail(w, r, "session")
			return
		}
		link, err := s.app.Store.LinkedAccountBySubject(identity.Subject)
		// The provider must have authenticated the same person again just now.
		if err != nil || link.User.ID != c.user.ID || time.Now().Unix()-identity.AuthTime > 300 {
			s.app.Store.Audit(identity.Username, c.ip, "stepup.failed", "", "@auditlog.stepup_failed")
			s.app.AuthFailed(c.ip, identity.Username, app.AuthInvalidCredentials, app.ScopeStepUp)
			http.Redirect(w, r, back+"result=failed", http.StatusFound)
			return
		}
		s.markStepUp(c)
		http.Redirect(w, r, back+"result=ok", http.StatusFound)
		return
	}

	res, err := s.app.ResolveSignIn(r.Context(), identity, true)
	if err != nil {
		s.app.Log.Error("oidc sign-in failed", "error", err.Error())
		s.oidcFail(w, r, "internal")
		return
	}
	s.rememberClaims(auth.ClaimNames(res.Claims))
	if !res.Allowed() {
		name := identity.Username
		detail, reason, code := "@auditlog.login_no_access", app.AuthNoAccess, "no_access"
		if res.Reason == "errors.account_locked" {
			detail, reason, code = "@auditlog.login_locked", app.AuthAccountDisabled, "disabled"
		}
		s.app.Store.Audit(name, c.ip, "login.failed", "", detail)
		s.app.AuthFailed(c.ip, name, reason, app.ScopeLogin)
		s.oidcFail(w, r, code)
		return
	}
	if err := s.startSession(c, res.User, res.Grants, identity.SID, identity.IDToken); err != nil {
		s.oidcFail(w, r, "internal")
		return
	}
	s.app.RememberGrants(res.User.ID, res.Grants)
	s.app.Store.Audit(res.User.Username, c.ip, "login", "", "@auditlog.login_central")
	s.app.AuthSuccess(c.ip, res.User.Username, "oidc")
	http.Redirect(w, r, "/#/", http.StatusFound)
}

// signInTestCallback finishes a sign-in that only tries the settings. It shows what the
// provider sent and what a real sign-in would lead to; no session is started and nothing
// is stored about the account.
func (s *Server) signInTestCallback(c *reqCtx, st store.OIDCState, code string) {
	done := func(t app.SignInTest) {
		s.app.KeepSignInTest(st.SessionRef, t)
		http.Redirect(c.w, c.r, "/#/signin-test", http.StatusFound)
	}
	if err := s.loadSession(c); err != nil || !c.grants.Sysadmin || c.needsFactor || c.sess.Ref != st.SessionRef {
		s.oidcFail(c.w, c.r, "session")
		return
	}
	if code == "" {
		done(app.SignInTest{Error: "@signin_test.cancelled"})
		return
	}
	identity, err := s.app.OIDC.Exchange(c.r.Context(), s.app.OIDCSettings(), s.redirectURL(), code, st.Nonce, st.Verifier)
	if err != nil {
		s.app.Log.Warn("test sign-in failed", "error", err.Error())
		done(app.SignInTest{Error: lang.Ref("signin_test.exchange_failed", lang.Params{"detail": truncate(err.Error(), 300)})})
		return
	}
	res, err := s.app.ResolveSignIn(c.r.Context(), identity, false)
	if err != nil {
		done(app.SignInTest{Error: "@errors.unexpected"})
		return
	}
	s.app.MarkSignInTested()
	s.app.Store.Audit(c.actor(), c.ip, "settings.oidc", "", "@auditlog.signin_tested")
	done(app.SignInTest{OK: true, Subject: identity.Subject, Name: identity.DisplayName, Email: identity.Email, EmailVerified: identity.EmailVerified, Raw: identity.Raw, Result: &res})
}

// oidcFrontchannelLogout ends the session the identity provider names (OpenID Connect
// Front-Channel Logout 1.0). The provider loads this address in a hidden frame; the browser
// sends no cookie there, so the session is found by the session id of the provider alone.
// Calling it again or with an unknown session changes nothing.
func (s *Server) oidcFrontchannelLogout(w http.ResponseWriter, r *http.Request) {
	settings := s.app.OIDCSettings()
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Del("X-Frame-Options")
	ancestors := "'none'"
	if u, err := url.Parse(settings.Issuer); err == nil && u.Host != "" && settings.Enabled {
		ancestors = u.Scheme + "://" + u.Host
	}
	h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors "+ancestors)
	h.Set("Content-Type", "text/html; charset=utf-8")
	q := r.URL.Query()
	if settings.Enabled && q.Get("sid") != "" && strings.TrimRight(q.Get("iss"), "/") == strings.TrimRight(settings.Issuer, "/") {
		if n := s.app.Store.EndProviderSession(q.Get("sid")); n > 0 {
			s.app.Store.Audit("", s.clientIP(r), "logout.provider", "", lang.Ref("auditlog.provider_logout", lang.Params{"count": n}))
		}
	}
	w.Write([]byte("<!doctype html><title></title>"))
}

// oidcBackchannelLogout ends the sessions the identity provider reports as logged out
// (OpenID Connect Back-Channel Logout 1.0). Only a token signed by the provider counts.
func (s *Server) oidcBackchannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	reject := func(reason string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "invalid_request", "error_description": reason})
	}
	ip := s.clientIP(r)
	settings := s.app.OIDCSettings()
	if !settings.Enabled {
		reject("sign-in through the provider is switched off")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || r.PostForm.Get("logout_token") == "" {
		reject("logout_token missing")
		return
	}
	req, err := s.app.OIDC.VerifyLogoutToken(r.Context(), settings, r.PostForm.Get("logout_token"), time.Now())
	if err != nil {
		// Only failures count towards the limit, so a mass logout by the provider always goes through.
		if !s.loginLimiter.Allow("backchannel:" + ip) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		s.app.Log.Warn("back-channel logout rejected", "ip", ip, "error", err.Error())
		reject("invalid logout token")
		return
	}
	// Every logout token counts once.
	if req.ID != "" && !s.app.Store.UseNonce("oidc-logout", req.ID, time.Now().Add(10*time.Minute).Unix()) {
		reject("logout token already used")
		return
	}
	target := ""
	if link, err := s.app.Store.LinkedAccountBySubject(req.Subject); err == nil {
		target = link.User.Username
	}
	if n := s.app.Store.EndProviderSessions(req.Subject, req.SID); n > 0 {
		s.app.Store.Audit(target, ip, "logout.provider", target, lang.Ref("auditlog.provider_logout", lang.Params{"count": n}))
	}
	w.WriteHeader(http.StatusOK)
}

// rememberClaims keeps the role and group names seen during sign-ins so that the
// permission editor can offer them in its search dropdown.
func (s *Server) rememberClaims(values []string) {
	known := []string{}
	json.Unmarshal([]byte(s.app.Store.Setting("seen_claims", "[]")), &known)
	set := map[string]bool{}
	for _, v := range known {
		set[v] = true
	}
	changed := false
	for _, v := range values {
		if !set[v] && len(v) <= 200 {
			set[v], changed = true, true
		}
	}
	if !changed {
		return
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	if len(out) > 1000 {
		out = out[:1000]
	}
	raw, _ := json.Marshal(out)
	s.app.Store.SetSetting("seen_claims", string(raw))
}
