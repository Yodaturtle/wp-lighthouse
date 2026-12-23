package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/lang"
	"lighthouse/internal/store"
)

// ---- signing in with a passkey ---------------------------------------------------

// passkeyLoginStart hands out a challenge that names no account. The sign-in page asks for
// it when it opens, so the password manager can offer a passkey right in the name field.
func (s *Server) passkeyLoginStart(c *reqCtx) (any, error) {
	if !s.connLimiter.Allow("passkey:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	id, options, err := s.app.PasskeyLoginStart()
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "options": options}, nil
}

type passkeyAnswer struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Credential json.RawMessage `json:"credential"`
}

// passkeyLoginFinish signs a local account in. The device has verified its user, so neither
// password nor code of the second factor is asked for.
func (s *Server) passkeyLoginFinish(c *reqCtx) (any, error) {
	var in passkeyAnswer
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if !s.app.LocalLoginEnabled() {
		return nil, app.Fail(http.StatusUnauthorized, "PASSKEY_FAILED", "errors.passkey_login_failed")
	}
	// A passkey names its account only once it is verified, so failures count for the address.
	ipKey := auth.BackoffKey("ip", c.ip)
	if err := s.signInWait(c, "", ipKey, ""); err != nil {
		return nil, err
	}
	user, err := s.app.PasskeyLoginFinish(c.r.Context(), in.ID, in.Credential)
	if err != nil {
		s.signInAddr.Fail(ipKey)
		s.app.Store.Audit(user.Username, c.ip, "login.failed", "", "@auditlog.login_failed_passkey")
		s.app.AuthFailed(c.ip, user.Username, app.AuthInvalidPasskey, app.ScopeLogin)
		return nil, err
	}
	if err := s.startSession(c, user, auth.LocalGrants(user.Rights)); err != nil {
		return nil, err
	}
	s.app.Store.Audit(user.Username, c.ip, "login", "", "@auditlog.login_passkey")
	s.app.AuthSuccess(c.ip, user.Username, "passkey")
	return nil, nil
}

// ---- protection of the own account ------------------------------------------------

func (s *Server) localOnly(c *reqCtx) error {
	if c.user.Kind != "local" {
		return app.Invalid("errors.central_account_protected")
	}
	return nil
}

// accountSecurity says how the own account is protected.
func (s *Server) accountSecurity(c *reqCtx) (any, error) {
	passkeys, err := s.app.Store.Passkeys(c.user.ID)
	if err != nil {
		return nil, err
	}
	counts, err := s.app.Store.SecurityCountsByUser()
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"local":              c.user.Kind == "local",
		"totp_enabled":       c.user.TOTPEnabled,
		"passkeys":           passkeys,
		"passkeys_available": s.app.PasskeysAvailable(),
		"backup_total":       counts[c.user.ID].BackupTotal,
		"backup_left":        counts[c.user.ID].BackupLeft,
	}, nil
}

func (s *Server) passkeyAddStart(c *reqCtx) (any, error) {
	if err := s.localOnly(c); err != nil {
		return nil, err
	}
	if err := s.requireFreshAuth(c); err != nil {
		return nil, err
	}
	id, options, err := s.app.PasskeyRegisterStart(*c.user)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "options": options}, nil
}

func (s *Server) passkeyAddFinish(c *reqCtx) (any, error) {
	var in passkeyAnswer
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.localOnly(c); err != nil {
		return nil, err
	}
	if err := s.requireFreshAuth(c); err != nil {
		return nil, err
	}
	if err := s.app.PasskeyRegisterFinish(*c.user, in.ID, in.Name, in.Credential); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "account.passkey_add", "", "@auditlog.account_passkey_add")
	return nil, nil
}

func (s *Server) passkeyRename(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 60 {
		return nil, app.Invalid("errors.name_length")
	}
	ok, err := s.app.Store.RenamePasskey(c.user.ID, id, name)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, store.ErrNotFound
	}
	return nil, nil
}

func (s *Server) passkeyDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	if err := s.requireFreshAuth(c); err != nil {
		return nil, err
	}
	if err := s.lastFactorKept(c, true); err != nil {
		return nil, err
	}
	ok, err := s.app.Store.DeletePasskey(c.user.ID, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, store.ErrNotFound
	}
	s.app.Store.Audit(c.actor(), c.ip, "account.passkey_remove", "", "@auditlog.account_passkey_remove")
	return nil, nil
}

// lastFactorKept refuses to remove the last second factor of an account that needs one: the
// authenticator app while there is no passkey, or the last passkey while there is no app.
func (s *Server) lastFactorKept(c *reqCtx, passkey bool) error {
	if !s.app.SecondFactorRequired() || c.user.Kind != "local" || c.user.FactorExempt {
		return nil
	}
	passkeys, err := s.app.Store.Passkeys(c.user.ID)
	if err != nil {
		return err
	}
	if (passkey && !c.user.TOTPEnabled && len(passkeys) <= 1) || (!passkey && c.user.TOTPEnabled && len(passkeys) == 0) {
		return app.Fail(http.StatusConflict, "LAST_FACTOR", "errors.second_factor_keep")
	}
	return nil
}

// backupCodes creates a new set of backup codes and shows it once.
func (s *Server) backupCodes(c *reqCtx) (any, error) {
	if err := s.localOnly(c); err != nil {
		return nil, err
	}
	if err := s.requireFreshAuth(c); err != nil {
		return nil, err
	}
	if !c.user.TOTPEnabled {
		return nil, app.Invalid("errors.backup_codes_need_totp")
	}
	codes, err := s.app.NewBackupCodes(c.user.ID)
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "account.backup_codes", "", "@auditlog.account_backup_codes")
	return map[string]any{"codes": codes}, nil
}

// checkSecondFactor accepts the code of the authenticator app or, in its place, a backup code.
func (s *Server) checkSecondFactor(c *reqCtx, user store.User, code string) error {
	if app.IsBackupCode(code) {
		if !s.app.UseBackupCode(user.ID, code) {
			return app.Fail(http.StatusUnauthorized, "TOTP_INVALID", "errors.code_wrong_or_used")
		}
		s.app.Store.Audit(user.Username, c.ip, "account.backup_code_used", "", "@auditlog.account_backup_code_used")
		return nil
	}
	return s.checkTOTP(user, code)
}

// stepUpPasskeyStart and stepUpPasskeyFinish confirm a sensitive action with a passkey in
// place of password and code.
func (s *Server) stepUpPasskeyStart(c *reqCtx) (any, error) {
	if err := s.localOnly(c); err != nil {
		return nil, err
	}
	id, options, err := s.app.PasskeyConfirmStart(*c.user)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "options": options}, nil
}

func (s *Server) stepUpPasskeyFinish(c *reqCtx) (any, error) {
	var in passkeyAnswer
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.localOnly(c); err != nil {
		return nil, err
	}
	if !s.loginLimiter.Allow("stepup:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_attempts")
	}
	if err := s.app.PasskeyConfirmFinish(*c.user, in.ID, in.Credential); err != nil {
		s.app.Store.Audit(c.actor(), c.ip, "stepup.failed", "", "@auditlog.stepup_failed_passkey")
		s.app.AuthFailed(c.ip, c.actor(), app.AuthInvalidPasskey, app.ScopeStepUp)
		return nil, err
	}
	s.confirmed(c)
	s.markStepUp(c)
	return nil, nil
}

// ---- accounts managed by an administrator -------------------------------------------

// userView is an account with what an administrator needs to know about its protection.
type userView struct {
	store.User
	Passkeys    int `json:"passkeys"`
	BackupTotal int `json:"backup_total"`
	BackupLeft  int `json:"backup_left"`
	// Local accounts: system administrator, or the rights set for the account.
	Sysadmin bool         `json:"sysadmin"`
	Rights   *auth.Grants `json:"rights,omitempty"`
	// Accounts of the identity provider: "linked" or "no_access", with reason and time.
	Link         string `json:"link,omitempty"`
	OrphanReason string `json:"orphan_reason,omitempty"`
	OrphanedAt   int64  `json:"orphaned_at,omitempty"`
}

func (s *Server) users(c *reqCtx) (any, error) {
	users, err := s.app.Store.Users()
	if err != nil {
		return nil, err
	}
	counts, err := s.app.Store.SecurityCountsByUser()
	if err != nil {
		return nil, err
	}
	links, err := s.app.Store.Links()
	if err != nil {
		return nil, err
	}
	out := make([]userView, 0, len(users))
	for _, u := range users {
		k := counts[u.ID]
		view := userView{User: u, Passkeys: k.Passkeys, BackupTotal: k.BackupTotal, BackupLeft: k.BackupLeft}
		if l, ok := links[u.ID]; ok {
			view.Link, view.OrphanReason, view.OrphanedAt = linkState(l), l.OrphanReason, l.OrphanedAt
		}
		if u.Kind == "local" {
			g := auth.LocalGrants(u.Rights)
			view.Sysadmin = g.Sysadmin
			if !g.Sysadmin {
				view.Rights = &g
			}
		}
		out = append(out, view)
	}
	return out, nil
}

// userCreate adds a local account: a system administrator, or an account that gets its rights
// afterwards and can do nothing until then.
func (s *Server) userCreate(c *reqCtx) (any, error) {
	var in struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		// Restricted creates the account without rights; they are set with userRights.
		Restricted bool `json:"restricted"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(in.Username)
	if name == "" || len([]rune(name)) > 60 || strings.ContainsAny(name, " \t\r\n") {
		return nil, app.Invalid("errors.username_format")
	}
	if _, err := s.app.Store.LocalUserByName(name); err == nil {
		return nil, app.Invalid("errors.username_taken")
	}
	if err := auth.ValidatePassword(in.Password); err != nil {
		return nil, app.Invalid(err.Error())
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	display := strings.TrimSpace(in.DisplayName)
	if display == "" {
		display = name
	}
	// A restricted account never exists with full rights, not even for a moment.
	rights, detail := "", "@auditlog.user_local_created"
	if in.Restricted {
		rights, detail = "{}", "@auditlog.user_local_restricted"
	}
	id, err := s.app.Store.CreateLocalUserWithRights(name, display, hash, rights)
	if err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.create", name, detail)
	return map[string]any{"id": id}, nil
}

// userRights sets what a local account may do: everything (system administrator), or rights on
// the repository and on site groups as the rights of the central sign-in know them.
func (s *Server) userRights(c *reqCtx) (any, error) {
	var in struct {
		Sysadmin   bool            `json:"sysadmin"`
		Repository bool            `json:"repository"`
		All        int             `json:"all"`
		AllLogin   bool            `json:"all_login"`
		Groups     map[string]int  `json:"groups"`
		Login      map[string]bool `json:"login"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	user, err := s.managedLocal(c)
	if err != nil {
		return nil, err
	}
	rights, detail := "", "@auditlog.rights_sysadmin"
	if !in.Sysadmin {
		if user.ID == c.user.ID {
			return nil, app.Invalid("errors.own_rights_fixed")
		}
		if n, _ := s.app.Store.LocalAdmins(user.ID); n == 0 {
			return nil, app.Fail(http.StatusConflict, "LAST_ADMIN", "errors.emergency_account_kept")
		}
		groups, err := s.app.Store.Groups()
		if err != nil {
			return nil, err
		}
		known := map[int64]bool{}
		for _, g := range groups {
			known[g.ID] = true
		}
		if in.All < auth.LevelNone || in.All > auth.LevelManage {
			return nil, app.Invalid("errors.right_invalid")
		}
		g := auth.Grants{Repository: in.Repository, All: in.All, AllLogin: in.AllLogin, Groups: map[int64]int{}, Login: map[int64]bool{}}
		for key, level := range in.Groups {
			id, err := strconv.ParseInt(key, 10, 64)
			if err != nil || !known[id] || level < auth.LevelNone || level > auth.LevelManage {
				return nil, app.Invalid("errors.group_or_right_invalid")
			}
			if level > in.All {
				g.Groups[id] = level
			}
		}
		for key, on := range in.Login {
			id, err := strconv.ParseInt(key, 10, 64)
			if err != nil || !known[id] {
				return nil, app.Invalid("errors.group_invalid")
			}
			// Opening a backend needs at least the right to see the site.
			if on && !in.AllLogin && max(in.All, g.Groups[id]) >= auth.LevelRead {
				g.Login[id] = true
			}
		}
		// Groups the administrator has hidden are not in the form; the rights on them stay as they were.
		if c.grants.Hidden.Any() {
			before := auth.LocalGrants(user.Rights)
			for id := range c.grants.Hidden.Groups {
				delete(g.Groups, id)
				delete(g.Login, id)
				if level := before.Groups[id]; !before.Sysadmin && level > g.All {
					g.Groups[id] = level
				}
				if !before.Sysadmin && before.Login[id] && !g.AllLogin && max(g.All, g.Groups[id]) >= auth.LevelRead {
					g.Login[id] = true
				}
			}
		}
		if g.AllLogin && g.All < auth.LevelRead && len(g.Groups) == 0 {
			g.AllLogin = false
		}
		raw, _ := json.Marshal(g)
		rights, detail = string(raw), "@auditlog.rights_restricted"
	}
	keep := ""
	if user.ID == c.user.ID {
		keep = c.sess.Ref
	}
	if err := s.app.Store.SetUserRights(user.ID, rights, keep); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.rights", user.Username, detail)
	return nil, nil
}

// managedLocal loads the local account an administrator is about to change.
func (s *Server) managedLocal(c *reqCtx) (store.User, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return store.User{}, err
	}
	if err := s.requireFreshAuth(c); err != nil {
		return store.User{}, err
	}
	user, err := s.app.Store.User(id)
	if err != nil {
		return store.User{}, err
	}
	if user.Kind != "local" {
		return store.User{}, app.Invalid("errors.central_account_managed")
	}
	return user, nil
}

// userPassword sets a new password for a local account and ends its sessions.
func (s *Server) userPassword(c *reqCtx) (any, error) {
	var in struct {
		Password string `json:"password"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	user, err := s.managedLocal(c)
	if err != nil {
		return nil, err
	}
	if err := auth.ValidatePassword(in.Password); err != nil {
		return nil, app.Invalid(err.Error())
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	keep := ""
	if user.ID == c.user.ID {
		keep = c.sess.Ref
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.password", user.Username, "@auditlog.user_password")
	return nil, s.app.Store.SetPasswordHash(user.ID, hash, keep)
}

// userSecondFactorOff removes the second factor of a local account together with its backup codes.
func (s *Server) userSecondFactorOff(c *reqCtx) (any, error) {
	user, err := s.managedLocal(c)
	if err != nil {
		return nil, err
	}
	if err := s.app.Store.ClearTOTP(user.ID); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.totp_off", user.Username, "@auditlog.user_totp_off")
	return nil, nil
}

// userPasskeysOff removes the passkeys of a local account, e.g. after a device was lost.
func (s *Server) userPasskeysOff(c *reqCtx) (any, error) {
	user, err := s.managedLocal(c)
	if err != nil {
		return nil, err
	}
	n := s.app.Store.DeletePasskeys(user.ID)
	s.app.Store.Audit(c.actor(), c.ip, "user.passkeys_off", user.Username, "@auditlog.user_passkeys_off")
	return map[string]any{"removed": n}, nil
}

// userTOTPStart creates the secret of the second factor for another account. The
// administrator passes it on; it only counts once a code from it was entered.
func (s *Server) userTOTPStart(c *reqCtx) (any, error) {
	user, err := s.managedLocal(c)
	if err != nil {
		return nil, err
	}
	if user.TOTPEnabled {
		return nil, app.Fail(http.StatusConflict, "TOTP_ACTIVE", "errors.totp_already_on")
	}
	secret, uri, err := auth.NewTOTPKey(s.app.AppName(), user.Username)
	if err != nil {
		return nil, err
	}
	enc, err := s.app.Keys.Encrypt(secret)
	if err != nil {
		return nil, err
	}
	if err := s.app.Store.SetTOTPSecret(user.ID, enc); err != nil {
		return nil, err
	}
	return map[string]any{"secret": secret, "uri": uri}, nil
}

func (s *Server) userTOTPEnable(c *reqCtx) (any, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	user, err := s.managedLocal(c)
	if err != nil {
		return nil, err
	}
	if user.TOTPSecret == "" || user.TOTPEnabled {
		return nil, app.Invalid("errors.totp_not_started")
	}
	if err := s.enableTOTP(user, in.Code); err != nil {
		return nil, err
	}
	s.app.Store.Audit(c.actor(), c.ip, "user.totp_on", user.Username, "@auditlog.user_totp_on")
	return nil, nil
}

// accountPrefs returns what the signed-in account set up for itself in the interface.
// accountLanguage stores the language the person wants the interface in; "" follows the instance.
func (s *Server) accountLanguage(c *reqCtx) (any, error) {
	var in struct {
		Language string `json:"language"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if in.Language != "" && !lang.Valid(in.Language) {
		return nil, app.Invalid("errors.language_unknown")
	}
	return nil, s.app.Store.SetUserLanguage(c.user.ID, in.Language)
}

func (s *Server) accountPrefs(c *reqCtx) (any, error) {
	return json.RawMessage(s.app.Store.UserPrefs(c.user.ID)), nil
}

// accountPrefsSave stores them: one JSON object of limited size, kept as it comes.
func (s *Server) accountPrefsSave(c *reqCtx) (any, error) {
	var in map[string]json.RawMessage
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(in)
	if len(raw) > 8192 {
		return nil, app.Invalid("errors.view_settings_too_large")
	}
	return nil, s.app.Store.SetUserPrefs(c.user.ID, string(raw))
}
