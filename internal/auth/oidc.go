package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Provider profiles: what differs between identity providers beyond plain OpenID Connect.
const (
	ProfileKeycloak = "keycloak"
	ProfileEntra    = "entra"
	ProfileGeneric  = "generic"
)

// OIDCSettings is the configuration of the central sign-in in force.
type OIDCSettings struct {
	Enabled bool
	// Profile selects how claims are read and whether a directory can be queried.
	Profile      string
	Issuer       string
	ClientID     string
	ClientSecret string
	Scopes       string
	// Tenant is the directory id of the Entra profile; tokens of other tenants are rejected.
	Tenant string
	// ClaimPaths, ClaimUsername, ClaimName and ClaimEmail apply to the generic profile.
	ClaimPaths    string
	ClaimUsername string
	ClaimName     string
	ClaimEmail    string
	DisplayName   string
	// AutoRedirect sends visitors of the sign-in page straight to the provider.
	AutoRedirect bool
	// Tolerance is how far the clocks of provider and application may differ.
	Tolerance time.Duration
	// Keycloak is true for the Keycloak profile.
	Keycloak bool
}

// DefaultClaimPaths cover the usual places where identity providers put roles and groups.
const DefaultClaimPaths = "roles, groups, realm_access.roles, resource_access.{client_id}.roles"

// MaxTolerance bounds the clock difference that can be configured.
const MaxTolerance = 120 * time.Second

// Identity is the result of a completed OIDC sign-in.
type Identity struct {
	// Subject is the lasting key of the account at the provider: the subject, for Entra the
	// tenant and the object id.
	Subject string
	// LegacySubject is the plain subject where Subject is built differently, so that links
	// made before can be found once.
	LegacySubject string
	Username      string
	DisplayName   string
	Email         string
	// EmailVerified tells whether the provider vouches for the address.
	EmailVerified bool
	AuthTime      int64
	// Claims are the groups and roles the token carries.
	Claims []Claim
	// Overage is set when the provider left the groups out because there are too many.
	Overage bool
	// Raw holds the claims of the ID token for the sign-in test.
	Raw     map[string]any
	SID     string // session id at the provider, for signing out from there
	IDToken string // raw ID token, kept as hint for signing out at the provider
}

// OIDC caches the discovered provider for the current settings.
type OIDC struct {
	mu       sync.Mutex
	key      string
	provider *oidc.Provider
}

func (o *OIDC) providerFor(ctx context.Context, s OIDCSettings) (*oidc.Provider, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.provider != nil && o.key == s.Issuer {
		return o.provider, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	p, err := oidc.NewProvider(ctx, strings.TrimRight(s.Issuer, "/"))
	if err != nil {
		// Some providers publish the issuer with a trailing slash.
		p2, err2 := oidc.NewProvider(ctx, s.Issuer)
		if err2 != nil {
			return nil, fmt.Errorf("discovery failed: %w", err)
		}
		p = p2
	}
	o.provider, o.key = p, s.Issuer
	return p, nil
}

func (o *OIDC) oauthConfig(p *oidc.Provider, s OIDCSettings, redirectURL string) *oauth2.Config {
	scopes := []string{oidc.ScopeOpenID}
	for _, sc := range strings.Fields(strings.ReplaceAll(s.Scopes, ",", " ")) {
		if sc != oidc.ScopeOpenID {
			scopes = append(scopes, sc)
		}
	}
	return &oauth2.Config{ClientID: s.ClientID, ClientSecret: s.ClientSecret, Endpoint: p.Endpoint(), RedirectURL: redirectURL, Scopes: scopes}
}

// AuthURL builds the redirect to the identity provider. With fresh set the
// provider is asked to authenticate the user again instead of reusing its session.
func (o *OIDC) AuthURL(ctx context.Context, s OIDCSettings, redirectURL, state, nonce, verifier string, fresh bool) (string, error) {
	p, err := o.providerFor(ctx, s)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)}
	if fresh {
		opts = append(opts, oauth2.SetAuthURLParam("max_age", "0"), oauth2.SetAuthURLParam("prompt", "login"))
	}
	return o.oauthConfig(p, s, redirectURL).AuthCodeURL(state, opts...), nil
}

// Exchange completes the code flow and returns the verified identity.
func (o *OIDC) Exchange(ctx context.Context, s OIDCSettings, redirectURL, code, nonce, verifier string) (Identity, error) {
	var id Identity
	p, err := o.providerFor(ctx, s)
	if err != nil {
		return id, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	token, err := o.oauthConfig(p, s, redirectURL).Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return id, fmt.Errorf("code exchange failed: %w", err)
	}
	rawID, _ := token.Extra("id_token").(string)
	if rawID == "" {
		return id, errors.New("the provider returned no ID token")
	}
	// The clock of the provider may differ by the configured tolerance.
	tolerance := min(max(s.Tolerance, 0), MaxTolerance)
	verifyAt := func() time.Time { return time.Now().Add(-tolerance) }
	idToken, err := p.Verifier(&oidc.Config{ClientID: s.ClientID, Now: verifyAt}).Verify(ctx, rawID)
	if err != nil {
		return id, fmt.Errorf("ID token rejected: %w", err)
	}
	if idToken.Nonce != nonce {
		return id, errors.New("ID token nonce mismatch")
	}
	if !idToken.IssuedAt.IsZero() && idToken.IssuedAt.After(time.Now().Add(tolerance)) {
		return id, errors.New("ID token issued in the future")
	}
	id.IDToken = rawID
	claims := map[string]any{}
	if err := idToken.Claims(&claims); err != nil {
		return id, err
	}
	if azp, ok := claims["azp"].(string); ok && azp != s.ClientID {
		return id, errors.New("ID token issued to another client")
	}
	id.Raw = claims
	sources := []map[string]any{claims}

	// Keycloak and other providers put roles only into the access token or the userinfo
	// response. Both are merged when they can be verified. Entra tokens for other resources
	// are not meant to be read by the client; there the ID token is all there is.
	if s.Profile != ProfileEntra {
		if at, err := p.Verifier(&oidc.Config{SkipClientIDCheck: true, Now: verifyAt}).Verify(ctx, token.AccessToken); err == nil && at.Subject == idToken.Subject {
			m := map[string]any{}
			if at.Claims(&m) == nil && m["azp"] == s.ClientID {
				sources = append(sources, m)
			}
		}
		if ui, err := p.UserInfo(ctx, oauth2.StaticTokenSource(token)); err == nil && ui.Subject == idToken.Subject {
			m := map[string]any{}
			if ui.Claims(&m) == nil {
				sources = append(sources, m)
			}
		}
	}

	id.Subject = idToken.Subject
	userClaim, nameClaim, emailClaim := "preferred_username", "name", "email"
	if s.Profile == ProfileGeneric {
		userClaim, nameClaim, emailClaim = orDefault(s.ClaimUsername, userClaim), orDefault(s.ClaimName, nameClaim), orDefault(s.ClaimEmail, emailClaim)
	}
	id.Username = firstString(sources, userClaim, "preferred_username", "upn", "email")
	if id.Username == "" {
		id.Username = idToken.Subject
	}
	id.DisplayName = firstString(sources, nameClaim)
	if id.DisplayName == "" {
		id.DisplayName = id.Username
	}
	id.Email = firstString(sources, emailClaim)
	for _, src := range sources {
		if v, ok := src["email_verified"].(bool); ok && v {
			id.EmailVerified = true
		}
	}
	if v, ok := claims["auth_time"].(float64); ok {
		id.AuthTime = int64(v)
	} else if !idToken.IssuedAt.IsZero() {
		// Not every provider says when the user signed in (Microsoft Entra ID only as an
		// optional claim). The token was issued for this very request, so its time of issue
		// is the best statement available; a confirmation is requested with prompt=login.
		id.AuthTime = idToken.IssuedAt.Unix()
	}
	switch s.Profile {
	case ProfileKeycloak:
		id.Claims = KeycloakClaims(sources, s.ClientID)
	case ProfileEntra:
		if err := entraIdentity(&id, claims, s.Tenant); err != nil {
			return id, err
		}
	default:
		for _, v := range CollectClaimValues(sources, s.ClaimPaths, s.ClientID) {
			id.Claims = append(id.Claims, Claim{Name: v})
		}
	}
	id.SID, _ = claims["sid"].(string)
	return id, nil
}

func orDefault(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimSpace(v)
}

func firstString(sources []map[string]any, keys ...string) string {
	for _, k := range keys {
		for _, src := range sources {
			if v, ok := src[k].(string); ok && v != "" {
				return v
			}
		}
	}
	return ""
}

// CollectClaimValues gathers all strings found under the configured claim paths.
func CollectClaimValues(sources []map[string]any, paths, clientID string) []string {
	if strings.TrimSpace(paths) == "" {
		paths = DefaultClaimPaths
	}
	seen := map[string]bool{}
	out := []string{}
	for _, path := range strings.Split(paths, ",") {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		segments := strings.Split(path, ".")
		for i, seg := range segments {
			if seg == "{client_id}" {
				segments[i] = clientID
			}
		}
		for _, src := range sources {
			for _, v := range resolve(src, segments) {
				if !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		}
	}
	return out
}

func resolve(node any, segments []string) []string {
	if len(segments) == 0 {
		switch v := node.(type) {
		case string:
			return []string{v}
		case []any:
			out := []string{}
			for _, e := range v {
				if s, ok := e.(string); ok {
					out = append(out, s)
				}
			}
			return out
		}
		return nil
	}
	m, ok := node.(map[string]any)
	if !ok {
		return nil
	}
	// A key may itself contain dots (for example a client id), so every prefix is tried.
	for i := len(segments); i >= 1; i-- {
		if child, ok := m[strings.Join(segments[:i], ".")]; ok {
			if r := resolve(child, segments[i:]); r != nil {
				return r
			}
		}
	}
	return nil
}

// BackchannelLogoutEvent identifies a logout token (OpenID Connect Back-Channel Logout 1.0).
const BackchannelLogoutEvent = "http://schemas.openid.net/event/backchannel-logout"

// LogoutRequest is the content of a verified logout token.
type LogoutRequest struct {
	Subject string // the subject as stored for the account; empty when the token names only a session
	SID     string
	ID      string // the id of the token, which counts only once
}

// VerifyLogoutToken checks a logout token sent by the provider: signature, issuer, audience,
// the logout event, age, and that it is no ID token in disguise.
func (o *OIDC) VerifyLogoutToken(ctx context.Context, s OIDCSettings, raw string, now time.Time) (LogoutRequest, error) {
	var lr LogoutRequest
	p, err := o.providerFor(ctx, s)
	if err != nil {
		return lr, err
	}
	// Logout tokens need not carry an expiry; their age is checked below instead.
	tok, err := p.Verifier(&oidc.Config{ClientID: s.ClientID, SkipExpiryCheck: true}).Verify(ctx, raw)
	if err != nil {
		return lr, fmt.Errorf("logout token rejected: %w", err)
	}
	var claims struct {
		Events map[string]any `json:"events"`
		Nonce  *string        `json:"nonce"`
		SID    string         `json:"sid"`
		Exp    float64        `json:"exp"`
		JTI    string         `json:"jti"`
	}
	if err := tok.Claims(&claims); err != nil {
		return lr, err
	}
	if _, ok := claims.Events[BackchannelLogoutEvent]; !ok {
		return lr, errors.New("not a logout token")
	}
	if claims.Nonce != nil {
		return lr, errors.New("logout token carries a nonce")
	}
	if tok.Subject == "" && claims.SID == "" {
		return lr, errors.New("logout token names neither subject nor session")
	}
	if tok.IssuedAt.IsZero() || tok.IssuedAt.After(now.Add(time.Minute)) || now.Sub(tok.IssuedAt) > 5*time.Minute {
		return lr, errors.New("logout token too old or from the future")
	}
	if claims.Exp != 0 && now.After(time.Unix(int64(claims.Exp), 0).Add(time.Minute)) {
		return lr, errors.New("logout token expired")
	}
	lr.SID, lr.ID = claims.SID, claims.JTI
	if tok.Subject != "" {
		lr.Subject = tok.Subject
	}
	return lr, nil
}

// EndSessionURL returns the address that signs the user out at the provider and comes back to
// postLogout afterwards, or "" when the provider offers no such endpoint.
func (o *OIDC) EndSessionURL(ctx context.Context, s OIDCSettings, idToken, postLogout string) string {
	p, err := o.providerFor(ctx, s)
	if err != nil {
		return ""
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	if p.Claims(&meta) != nil || meta.EndSession == "" {
		return ""
	}
	u, err := url.Parse(meta.EndSession)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_id", s.ClientID)
	q.Set("post_logout_redirect_uri", postLogout)
	if idToken != "" {
		q.Set("id_token_hint", idToken)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// TestDiscovery reads the discovery document of the issuer anew; used by the connection check.
func (o *OIDC) TestDiscovery(ctx context.Context, s OIDCSettings) error {
	o.mu.Lock()
	o.provider, o.key = nil, ""
	o.mu.Unlock()
	_, err := o.providerFor(ctx, s)
	return err
}

// ClientState is what the provider said about client ID and secret.
type ClientState int

const (
	// ClientUnverified: the provider gave no answer that tells whether the secret is right.
	// Providers only do so for clients that may ask for a token of their own.
	ClientUnverified ClientState = iota
	ClientAccepted
	ClientRejected
)

// CheckClient asks the provider for a token of the client itself, which tells whether client ID
// and secret are accepted. The text is what the provider answered when it refused.
func (o *OIDC) CheckClient(ctx context.Context, s OIDCSettings, client *http.Client) (ClientState, string) {
	p, err := o.providerFor(ctx, s)
	if err != nil {
		return ClientUnverified, ""
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if client != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
	}
	cc := clientcredentials.Config{ClientID: s.ClientID, ClientSecret: s.ClientSecret, TokenURL: p.Endpoint().TokenURL}
	_, err = cc.Token(ctx)
	return tokenState(err)
}

// tokenState reads from the answer to a token request whether the provider knows the client.
func tokenState(err error) (ClientState, string) {
	if err == nil {
		return ClientAccepted, ""
	}
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return ClientUnverified, ""
	}
	text := re.ErrorDescription
	if len(text) > 200 {
		text = text[:200]
	}
	// "invalid_client" is the answer of the standard to a wrong secret. Keycloak answers
	// "unauthorized_client" both for a wrong secret and for a client without a service account
	// and tells them apart only in the description.
	if re.ErrorCode == "invalid_client" || strings.Contains(strings.ToLower(re.ErrorDescription), "invalid client") {
		return ClientRejected, text
	}
	return ClientUnverified, text
}
