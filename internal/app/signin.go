package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"regexp"
	"strings"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/config"
	"lighthouse/internal/lang"
)

// States of the central sign-in, as shown at the top of its settings.
const (
	SignInUnset       = "unset"
	SignInSaved       = "saved"
	SignInActive      = "active"
	SignInActiveError = "active_error"
)

// SignInConfig is what the interface stores for the central sign-in, without the secret.
type SignInConfig struct {
	Profile     string `json:"profile"`
	DisplayName string `json:"display_name"`
	// Server and Realm describe a Keycloak, Tenant an Entra directory, Issuer any other provider.
	Server   string `json:"server"`
	Realm    string `json:"realm"`
	Tenant   string `json:"tenant"`
	Issuer   string `json:"issuer"`
	ClientID string `json:"client_id"`
	// SecretExpires is the day the client secret runs out, if it does.
	SecretExpires string `json:"secret_expires"`
	// AutoRedirect sends visitors without a session straight to the provider.
	AutoRedirect bool `json:"auto_redirect"`
	// ProviderLogout also signs out at the provider.
	ProviderLogout bool `json:"provider_logout"`
	AutoCreate     bool `json:"auto_create"`
	LinkByEmail    bool `json:"link_by_email"`
	// TrustEmail takes over the address of an account also where the provider does not vouch
	// for it. With that address the person signs in as their own WordPress account on a site.
	TrustEmail   bool `json:"trust_email"`
	OrphanDelete bool `json:"orphan_delete"`
	OrphanDays   int  `json:"orphan_days"`
	// Directory lets the application read groups, roles and accounts at the provider.
	Directory   bool   `json:"directory"`
	SyncAuto    bool   `json:"sync_auto"`
	SyncMinutes int    `json:"sync_minutes"`
	Scopes      string `json:"scopes"`
	// ClaimPaths and the three claim names apply to the generic profile.
	ClaimPaths    string `json:"claim_paths"`
	ClaimUsername string `json:"claim_username"`
	ClaimName     string `json:"claim_name"`
	ClaimEmail    string `json:"claim_email"`
	// Tolerance is the accepted clock difference in seconds.
	Tolerance    int `json:"tolerance"`
	SessionHours int `json:"session_hours"`
}

// SignInInput is a SignInConfig with a new client secret. An empty secret keeps the stored one
// as long as it would go to the same provider and client.
type SignInInput struct {
	SignInConfig
	ClientSecret string `json:"client_secret"`
}

const (
	defaultOIDCScopes  = "openid profile email"
	defaultOrphanDays  = 30
	defaultSyncMinutes = 60
	defaultTolerance   = 30
)

// ProfileName is the name of a provider profile, used where no display name is set.
func ProfileName(profile string) string {
	switch profile {
	case auth.ProfileKeycloak:
		return "Keycloak"
	case auth.ProfileEntra:
		return "Microsoft Entra ID"
	}
	return "OpenID Connect"
}

var legacyButton = regexp.MustCompile(`^Mit (.+) anmelden$`)

// SignInConfig returns the stored configuration. Settings of versions before the provider
// profiles are taken over once: what was entered stays, the new options start with the
// behaviour these versions had.
func (a *App) SignInConfig() SignInConfig {
	c := SignInConfig{ProviderLogout: true, AutoCreate: true, OrphanDays: defaultOrphanDays, SyncMinutes: defaultSyncMinutes,
		Scopes: defaultOIDCScopes, ClaimPaths: auth.DefaultClaimPaths, Tolerance: defaultTolerance, SessionHours: int(SessionLifetime.Hours())}
	if raw := a.Store.Setting("oidc_config", ""); raw != "" {
		decodeJSON(raw, &c)
	} else {
		c.Issuer = a.Store.Setting("oidc_issuer", "")
		c.ClientID = a.Store.Setting("oidc_client_id", "")
		c.Scopes = a.Store.Setting("oidc_scopes", defaultOIDCScopes)
		c.ClaimPaths = a.Store.Setting("oidc_claim_paths", auth.DefaultClaimPaths)
		c.AutoRedirect = a.Store.Setting("oidc_auto_redirect", "") == "1"
		c.SecretExpires = a.Store.Setting("oidc_secret_expires", "")
		if m := legacyButton.FindStringSubmatch(a.Store.Setting("oidc_button_label", "")); m != nil {
			c.DisplayName = m[1]
		}
		if a.Store.Setting("oidc_keycloak", "") == "1" {
			c.Directory, c.SyncAuto = true, true
			if base, realm, ok := auth.KeycloakRealm(c.Issuer); ok {
				c.Server, c.Realm = base, realm
			}
		}
	}
	c.Profile = a.Store.ProviderProfile()
	switch c.Profile {
	case auth.ProfileKeycloak, auth.ProfileEntra:
	default:
		c.Profile = auth.ProfileGeneric
	}
	return c
}

// issuer derives the issuer of the tokens from what the profile asks for.
func (a *App) issuer(c SignInConfig) string {
	switch c.Profile {
	case auth.ProfileKeycloak:
		if c.Server == "" || c.Realm == "" {
			return ""
		}
		return strings.TrimRight(c.Server, "/") + "/realms/" + c.Realm
	case auth.ProfileEntra:
		if !auth.ValidTenant(c.Tenant) {
			return ""
		}
		return a.Entra.Issuer(c.Tenant)
	}
	return c.Issuer
}

// DisplayName is the name of the provider on the sign-in button and in hints.
func (c SignInConfig) Name() string {
	if strings.TrimSpace(c.DisplayName) != "" {
		return strings.TrimSpace(c.DisplayName)
	}
	return ProfileName(c.Profile)
}

// OIDCSettings loads the sign-in configuration in force: what is stored, with the client
// secret of the environment in place of the stored one when it is given.
func (a *App) OIDCSettings() auth.OIDCSettings {
	c := a.SignInConfig()
	secret := a.Cfg.Secret(config.SecretOIDCClient)
	if secret == "" {
		secret = a.storedOIDCSecret()
	}
	return auth.OIDCSettings{
		Enabled: a.Store.Setting("oidc_enabled", "") == "1", Profile: c.Profile, Issuer: a.issuer(c), ClientID: c.ClientID, ClientSecret: secret,
		Scopes: c.Scopes, Tenant: strings.ToLower(c.Tenant), ClaimPaths: c.ClaimPaths, ClaimUsername: c.ClaimUsername, ClaimName: c.ClaimName, ClaimEmail: c.ClaimEmail,
		DisplayName: c.Name(), AutoRedirect: c.AutoRedirect, Tolerance: time.Duration(c.Tolerance) * time.Second, Keycloak: c.Profile == auth.ProfileKeycloak,
	}
}

// storedOIDCSecret is the client secret saved through the interface.
func (a *App) storedOIDCSecret() string {
	secret, _ := a.Keys.Decrypt(a.Store.Setting("oidc_client_secret", ""))
	return secret
}

// LastSignInCheck returns the result of the last connection check of the central sign-in.
func (a *App) LastSignInCheck() Check {
	var c Check
	if raw := a.Store.Setting("oidc_check", ""); raw != "" {
		decodeJSON(raw, &c)
	}
	return c
}

// SignInStatus names the state shown at the top of the sign-in settings.
func (a *App) SignInStatus() string {
	s := a.OIDCSettings()
	check := a.LastSignInCheck()
	switch {
	case s.Enabled && check.At != 0 && !check.OK:
		return SignInActiveError
	case s.Enabled:
		return SignInActive
	case s.Issuer != "" || s.ClientID != "":
		return SignInSaved
	}
	return SignInUnset
}

// connectionMark names the connection a check or a test belongs to, without showing the secret.
func connectionMark(s auth.OIDCSettings) string {
	sum := sha256.Sum256([]byte(s.Profile + "\x00" + s.Issuer + "\x00" + s.ClientID + "\x00" + s.ClientSecret))
	return hex.EncodeToString(sum[:8])
}

// SaveSignIn stores the settings of the central sign-in without contacting the provider.
// Incomplete settings are allowed. It reports whether the connection data changed, so the
// caller can check an active sign-in right away.
func (a *App) SaveSignIn(in SignInInput) (bool, error) {
	before := a.OIDCSettings()
	c := in.SignInConfig
	for _, v := range []*string{&c.DisplayName, &c.Server, &c.Realm, &c.Tenant, &c.Issuer, &c.ClientID, &c.SecretExpires, &c.Scopes,
		&c.ClaimPaths, &c.ClaimUsername, &c.ClaimName, &c.ClaimEmail} {
		*v = strings.TrimSpace(*v)
		if len(*v) > 500 || strings.ContainsAny(*v, "\r\n\x00") {
			return false, Invalid("signin_settings.invalid_value")
		}
	}
	if len(in.ClientSecret) > 2000 {
		return false, Invalid("signin_settings.invalid_value")
	}
	switch c.Profile {
	case auth.ProfileKeycloak, auth.ProfileEntra, auth.ProfileGeneric:
	default:
		return false, Invalid("signin_settings.profile_unknown")
	}
	if !ValidExpiry(c.SecretExpires) {
		return false, Invalid("errors.expiry_invalid")
	}
	if c.Tenant != "" && !auth.ValidTenant(c.Tenant) {
		return false, Invalid("errors.entra_tenant_invalid")
	}
	if strings.ContainsAny(c.Realm, "/?#") {
		return false, Invalid("signin_settings.invalid_value")
	}
	c.Server = strings.TrimRight(c.Server, "/")
	if c.Scopes == "" {
		c.Scopes = defaultOIDCScopes
	}
	if c.ClaimPaths == "" {
		c.ClaimPaths = auth.DefaultClaimPaths
	}
	clamp := func(v *int, low, high, fallback int) {
		if *v < low || *v > high {
			*v = fallback
		}
	}
	clamp(&c.OrphanDays, 1, 3650, defaultOrphanDays)
	clamp(&c.SyncMinutes, 5, 10080, defaultSyncMinutes)
	clamp(&c.Tolerance, 0, int(auth.MaxTolerance.Seconds()), defaultTolerance)
	clamp(&c.SessionHours, 1, MaxSessionHours, int(SessionLifetime.Hours()))
	// Only Keycloak and Entra have a directory to read.
	if c.Profile == auth.ProfileGeneric {
		c.Directory = false
	}
	if !c.Directory {
		c.SyncAuto = false
	}
	// A stored secret is never sent to a different provider or client. A secret given by the
	// environment is not entered here; what was stored before stays.
	stored := a.storedOIDCSecret()
	secret := in.ClientSecret
	switch {
	case a.Cfg.Secret(config.SecretOIDCClient) != "":
		secret = stored
	case secret == "" && a.issuer(c) == before.Issuer && c.ClientID == before.ClientID:
		secret = stored
	}
	enc, err := a.Keys.Encrypt(secret)
	if err != nil {
		return false, err
	}
	if err := a.Store.SetProviderProfile(c.Profile); err != nil {
		return false, err
	}
	for k, v := range map[string]string{"oidc_config": encodeJSON(c), "oidc_client_secret": enc, "session_max_hours": itoa(c.SessionHours)} {
		if err := a.Store.SetSetting(k, v); err != nil {
			return false, err
		}
	}
	after := a.OIDCSettings()
	return connectionMark(after) != connectionMark(before), nil
}

// CheckSignIn tests the connection to the provider step by step and keeps the result. Nobody
// is signed in by it.
func (a *App) CheckSignIn(ctx context.Context) Check {
	s := a.OIDCSettings()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	check := Check{At: a.Clock().Unix(), OK: true}
	step := func(key, failure, detail string) bool {
		st := CheckStep{Key: key, OK: failure == "", Error: failure, Detail: detail}
		if failure != "" {
			check.OK = false
		}
		check.Steps = append(check.Steps, st)
		return st.OK
	}
	clientChecked := a.runSignInSteps(ctx, s, step, func(key, detail string) {
		check.Steps = append(check.Steps, CheckStep{Key: key, Skipped: true, Detail: detail})
	})
	a.Store.SetSetting("oidc_check", encodeJSON(check))
	a.Store.SetSetting("oidc_client_checked", map[bool]string{true: connectionMark(s), false: ""}[check.OK && clientChecked])
	return check
}

// runSignInSteps reports whether the provider accepted client id and secret.
func (a *App) runSignInSteps(ctx context.Context, s auth.OIDCSettings, step func(key, failure, detail string) bool, skip func(key, detail string)) bool {
	// Redirect and logout addresses are built from the public address alone.
	failure := ""
	if _, err := a.NormalizeURL(a.BaseURL()); err != nil {
		failure = "signin_check.err_public_address"
	}
	if !step("signin_check.public_address", failure, "") {
		return false
	}
	failure = ""
	switch {
	case s.Issuer == "" || s.ClientID == "" || s.ClientSecret == "":
		failure = "errors.oidc_required"
	default:
		if _, err := a.NormalizeURL(s.Issuer); err != nil {
			failure = "errors.oidc_issuer_invalid"
		}
	}
	if !step("signin_check.settings", failure, "") {
		return false
	}
	if err := a.OIDC.TestDiscovery(ctx, s); err != nil {
		step("signin_check.discovery", "errors.oidc_issuer_unreachable", shortError(err))
		return false
	}
	step("signin_check.discovery", "", "")
	accepted := false
	state, answer := a.OIDC.CheckClient(ctx, s, nil)
	if s.Profile == auth.ProfileEntra {
		state, answer = a.Entra.CheckClient(ctx, s)
	}
	switch state {
	case auth.ClientAccepted:
		step("signin_check.client", "", "")
		accepted = true
	case auth.ClientRejected:
		step("signin_check.client", "signin_check.err_client_rejected", answer)
		return false
	default:
		skip("signin_check.client", answer)
	}
	reader := a.directoryReader()
	if reader == nil {
		return accepted
	}
	// Reading the directory must work before it is relied on.
	dir, err := reader.Load(ctx, a.OIDC, s, 0)
	if err != nil {
		key := "errors.directory_unreachable"
		if de, ok := err.(*auth.DirectoryError); ok {
			if k, _, isRef := lang.Parse(de.Message); isRef {
				key = k
			}
		}
		step("signin_check.directory", key, "")
		return accepted
	}
	groups, roles := dir.Count()
	detail := lang.Ref("signin_check.directory_found", lang.Params{"groups": groups, "roles": roles})
	step("signin_check.directory", "", detail)
	// What the service account may not read is named; the rest is used.
	for _, part := range dir.Missing {
		skip(directoryParts[part], "@signin_check.part_unavailable")
	}
	return accepted
}

// directoryParts names the parts of a directory in the result of a check.
var directoryParts = map[string]string{
	auth.PartGroups:     "signin_check.part_groups",
	auth.PartRealmRoles: "signin_check.part_realm_roles",
	auth.PartAppRoles:   "signin_check.part_app_roles",
	auth.PartUsers:      "signin_check.part_users",
}

// SignInTested reports whether a test sign-in went through with the connection data in force.
func (a *App) SignInTested() bool {
	mark := a.Store.Setting("oidc_tested", "")
	return mark != "" && mark == connectionMark(a.OIDCSettings())
}

// MarkSignInTested records a test sign-in that went through.
func (a *App) MarkSignInTested() {
	a.Store.SetSetting("oidc_tested", connectionMark(a.OIDCSettings()))
}

// SetSignInActive switches the central sign-in on or off. Switching on runs the connection
// check first; when it fails nothing changes and the failed check is returned with the error.
// Where the provider could not confirm client id and secret, a test sign-in has to have gone
// through as well.
func (a *App) SetSignInActive(ctx context.Context, active bool) (Check, error) {
	if !active {
		if err := a.Store.SetSetting("oidc_enabled", "0"); err != nil {
			return Check{}, err
		}
		a.Store.EndLinkedSessions()
		return a.LastSignInCheck(), nil
	}
	check := a.CheckSignIn(ctx)
	if !check.OK {
		return check, Fail(http.StatusConflict, "SIGNIN_CHECK_FAILED", "signin_settings.activation_refused")
	}
	if a.Store.Setting("oidc_client_checked", "") != connectionMark(a.OIDCSettings()) && !a.SignInTested() {
		return check, Fail(http.StatusConflict, "SIGNIN_CHECK_FAILED", "signin_settings.activation_needs_test")
	}
	if err := a.Store.SetSetting("oidc_enabled", "1"); err != nil {
		return check, err
	}
	// Mappings entered by name are bound to their group or role right away.
	a.Directory(ctx, 0)
	return check, nil
}

// shortError is the text of an error, cut to what fits next to a step of a check.
func shortError(err error) string {
	text := err.Error()
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}
