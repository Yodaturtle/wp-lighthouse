package mail

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// Two ways through Microsoft:
//   - as an application (OAuth 2.0 client credentials): an application of the tenant sends from a
//     mailbox through Microsoft Graph, without any person signed in;
//   - as a connected account (OAuth 2.0 authorization code with PKCE): a person signs in once and
//     agrees; the refresh token then lets Lighthouse send as that account, through Microsoft Graph
//     or through SMTP with XOAUTH2.

// Kinds of accounts of a connection, used as the authority of the sign-in.
const (
	AccountWork     = "organizations"
	AccountPersonal = "consumers"
	AccountBoth     = "common"
)

// Transports of a connected account.
const (
	TransportGraph = "graph"
	TransportSMTP  = "smtp"
)

// SMTP servers of Microsoft for a connected account.
const (
	SMTPWork     = "smtp.office365.com"
	SMTPPersonal = "smtp-mail.outlook.com"
)

var (
	tenantPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)
	clientPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
)

// ValidTenant reports whether the value can name a tenant: its ID or one of its domains.
func ValidTenant(s string) bool { return tenantPattern.MatchString(s) }

// ValidClientID reports whether the value has the form of an application (client) ID.
func ValidClientID(s string) bool { return clientPattern.MatchString(s) }

// ValidAccountKind reports whether the value is one of the kinds of accounts.
func ValidAccountKind(s string) bool {
	return s == AccountWork || s == AccountPersonal || s == AccountBoth
}

// Microsoft holds the addresses of the sign-in and of Microsoft Graph; tests replace them.
type Microsoft struct {
	LoginURL string
	GraphURL string
	HTTP     *http.Client
}

func (ms Microsoft) login() string {
	if ms.LoginURL != "" {
		return strings.TrimRight(ms.LoginURL, "/")
	}
	return "https://login.microsoftonline.com"
}

func (ms Microsoft) graph() string {
	if ms.GraphURL != "" {
		return strings.TrimRight(ms.GraphURL, "/")
	}
	return "https://graph.microsoft.com"
}

func (ms Microsoft) httpClient() *http.Client {
	if ms.HTTP != nil {
		return ms.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// ctx carries the HTTP client to golang.org/x/oauth2.
func (ms Microsoft) ctx(parent context.Context) context.Context {
	return context.WithValue(parent, oauth2.HTTPClient, ms.httpClient())
}

// AppConfig is an application of a tenant that sends without a person signed in.
type AppConfig struct {
	Tenant   string
	ClientID string
	Secret   string
}

// Validate checks that everything needed to sign in is there.
func (c AppConfig) Validate() error {
	if !ValidTenant(c.Tenant) || !ValidClientID(c.ClientID) || c.Secret == "" {
		return Fail("mail_errors.incomplete", nil)
	}
	return nil
}

// Token sources are kept per application and secret, so a token is reused until it expires.
var (
	appMu      sync.Mutex
	appSources = map[string]oauth2.TokenSource{}
)

func (ms Microsoft) appKey(c AppConfig) string {
	sum := sha256.Sum256([]byte(c.Secret))
	return ms.login() + "|" + c.Tenant + "|" + c.ClientID + "|" + hex.EncodeToString(sum[:8])
}

func (ms Microsoft) appSource(c AppConfig) oauth2.TokenSource {
	key := ms.appKey(c)
	appMu.Lock()
	defer appMu.Unlock()
	if src, ok := appSources[key]; ok {
		return src
	}
	cc := clientcredentials.Config{
		ClientID: c.ClientID, ClientSecret: c.Secret,
		TokenURL: ms.login() + "/" + url.PathEscape(c.Tenant) + "/oauth2/v2.0/token",
		Scopes:   []string{"https://graph.microsoft.com/.default"},
		// The secret goes in the body, as Microsoft documents it.
		AuthStyle: oauth2.AuthStyleInParams,
	}
	src := cc.TokenSource(ms.ctx(context.Background()))
	appSources[key] = src
	return src
}

func (ms Microsoft) forgetApp(c AppConfig) {
	appMu.Lock()
	delete(appSources, ms.appKey(c))
	appMu.Unlock()
}

// tokenError tells apart why Microsoft refused a sign-in.
func tokenError(err error) error {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		desc := re.ErrorDescription
		if i := strings.Index(desc, "Trace ID"); i > 0 {
			desc = desc[:i]
		}
		said := answer(strings.TrimSpace(re.ErrorCode + " " + desc))
		switch {
		case re.ErrorCode == "invalid_client" || re.ErrorCode == "unauthorized_client":
			return Fail("mail_errors.ms_client_rejected", said)
		case re.ErrorCode == "invalid_grant":
			return Fail("mail_errors.ms_connection_expired", said)
		case re.Response != nil && re.Response.StatusCode == http.StatusNotFound, strings.Contains(desc, "AADSTS90002"), strings.Contains(desc, "AADSTS900023"):
			return Fail("mail_errors.ms_tenant_unknown", said)
		}
		return Fail("mail_errors.ms_signin_failed", said)
	}
	return Fail("mail_errors.ms_unreachable", err)
}

// AppToken signs the application in and returns an access token for Microsoft Graph.
func (ms Microsoft) AppToken(c AppConfig) (string, error) {
	if err := c.Validate(); err != nil {
		return "", err
	}
	tok, err := ms.appSource(c).Token()
	if err != nil {
		ms.forgetApp(c)
		return "", tokenError(err)
	}
	return tok.AccessToken, nil
}

// SendAsApp delivers a message from the mailbox m.From through Microsoft Graph.
func (ms Microsoft) SendAsApp(ctx context.Context, c AppConfig, m Message) error {
	for attempt := 0; ; attempt++ {
		token, err := ms.AppToken(c)
		if err != nil {
			return err
		}
		err = ms.sendMIME(ctx, token, "/v1.0/users/"+url.PathEscape(m.From)+"/sendMail", m)
		var ge *graphError
		// A token that Graph no longer accepts is replaced once.
		if errors.As(err, &ge) && ge.status == http.StatusUnauthorized && attempt == 0 {
			ms.forgetApp(c)
			continue
		}
		return graphFailure(err, true)
	}
}

// AccountConfig is the registered application through which a person connects an account.
type AccountConfig struct {
	Kind        string // AccountWork, AccountPersonal or AccountBoth
	ClientID    string
	Secret      string
	RedirectURL string
	Transport   string // TransportGraph or TransportSMTP
}

// Scopes lists the delegated permissions the connection asks for.
func (c AccountConfig) Scopes() []string {
	if c.Transport == TransportSMTP {
		return []string{"https://outlook.office.com/SMTP.Send", "offline_access", "openid", "email"}
	}
	return []string{"https://graph.microsoft.com/Mail.Send", "offline_access", "https://graph.microsoft.com/User.Read"}
}

func (ms Microsoft) oauth(c AccountConfig) *oauth2.Config {
	base := ms.login() + "/" + url.PathEscape(c.Kind) + "/oauth2/v2.0"
	return &oauth2.Config{
		ClientID: c.ClientID, ClientSecret: c.Secret, RedirectURL: c.RedirectURL, Scopes: c.Scopes(),
		Endpoint: oauth2.Endpoint{AuthURL: base + "/authorize", TokenURL: base + "/token", AuthStyle: oauth2.AuthStyleInParams},
	}
}

// AuthURL is the address of the sign-in window; verifier is the PKCE secret kept for Exchange.
func (ms Microsoft) AuthURL(c AccountConfig, state, verifier string) string {
	return ms.oauth(c).AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oauth2.SetAuthURLParam("prompt", "select_account"))
}

// Exchange turns the code of the sign-in into tokens.
func (ms Microsoft) Exchange(ctx context.Context, c AccountConfig, code, verifier string) (*oauth2.Token, error) {
	tok, err := ms.oauth(c).Exchange(ms.ctx(ctx), code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, tokenError(err)
	}
	if tok.RefreshToken == "" {
		return nil, Fail("mail_errors.ms_no_refresh_token", nil)
	}
	return tok, nil
}

// Refresh fetches a new access token; Microsoft may hand out a new refresh token with it.
func (ms Microsoft) Refresh(ctx context.Context, c AccountConfig, refreshToken string) (*oauth2.Token, error) {
	tok, err := ms.oauth(c).TokenSource(ms.ctx(ctx), &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		return nil, tokenError(err)
	}
	return tok, nil
}

// SendAsAccount delivers a message as the connected account through Microsoft Graph.
func (ms Microsoft) SendAsAccount(ctx context.Context, accessToken string, m Message) error {
	return graphFailure(ms.sendMIME(ctx, accessToken, "/v1.0/me/sendMail", m), false)
}

// Me returns the mail address of the connected account.
func (ms Microsoft) Me(ctx context.Context, accessToken string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ms.graph()+"/v1.0/me?$select=mail,userPrincipalName", nil)
	if err != nil {
		return "", Fail("mail_errors.ms_graph_unreachable", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := ms.httpClient().Do(req)
	if err != nil {
		return "", Fail("mail_errors.ms_graph_unreachable", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", graphFailure(&graphError{status: resp.StatusCode, said: graphText(body)}, false)
	}
	var me struct {
		Mail string `json:"mail"`
		UPN  string `json:"userPrincipalName"`
	}
	json.Unmarshal(body, &me)
	if me.Mail != "" {
		return me.Mail, nil
	}
	return me.UPN, nil
}

// AddressFromIDToken reads the mail address from the ID token Microsoft returned with the
// tokens. The token came directly from the token endpoint over TLS, so it is not checked again;
// the address only serves as the display and the sender.
func AddressFromIDToken(tok *oauth2.Token) string {
	raw, _ := tok.Extra("id_token").(string)
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
		Pref  string `json:"preferred_username"`
	}
	json.Unmarshal(payload, &claims)
	if claims.Email != "" {
		return claims.Email
	}
	if strings.Contains(claims.Pref, "@") {
		return claims.Pref
	}
	return ""
}

type graphError struct {
	status int
	said   string
	cause  error
}

func (e *graphError) Error() string { return e.said }

func graphText(body []byte) string {
	var g struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &g) == nil && g.Error.Code != "" {
		return strings.TrimSpace(g.Error.Code + " " + g.Error.Message)
	}
	return ""
}

// sendMIME hands the complete message to Graph. Sent as MIME, the header of the message
// (Message-ID, Auto-Submitted, name of the sender) stays exactly as built.
func (ms Microsoft) sendMIME(ctx context.Context, token, path string, m Message) error {
	raw, err := m.MIME()
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ms.graph()+path, bytes.NewReader([]byte(base64.StdEncoding.EncodeToString(raw))))
	if err != nil {
		return &graphError{cause: err}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")
	resp, err := ms.httpClient().Do(req)
	if err != nil {
		return &graphError{cause: err}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK {
		return nil
	}
	return &graphError{status: resp.StatusCode, said: graphText(body)}
}

// graphFailure explains an answer of Graph; asApp selects the explanations for an application.
func graphFailure(err error, asApp bool) error {
	var ge *graphError
	if err == nil || !errors.As(err, &ge) {
		return err
	}
	said := answer(ge.said)
	switch {
	case ge.cause != nil:
		return Fail("mail_errors.ms_graph_unreachable", ge.cause)
	case ge.status == http.StatusUnauthorized:
		return Fail("mail_errors.ms_graph_unauthorized", said)
	case ge.status == http.StatusForbidden && asApp:
		return Fail("mail_errors.ms_app_forbidden", said)
	case ge.status == http.StatusForbidden:
		return Fail("mail_errors.ms_account_forbidden", said)
	case ge.status == http.StatusNotFound:
		return Fail("mail_errors.ms_mailbox_unknown", said)
	case ge.status == http.StatusTooManyRequests || ge.status >= 500:
		return Fail("mail_errors.ms_busy", said)
	}
	return Fail("mail_errors.ms_rejected", said)
}
