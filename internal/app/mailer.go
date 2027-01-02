package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"lighthouse/internal/config"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/mail"
	"lighthouse/internal/store"
)

// Every mail of Lighthouse goes through Mail (notifications) or SendTestMail; there is no
// other way out. The operating mode decides what happens to a message:
//   - off: nothing is sent; the message is logged as not sent.
//   - simulation: everything runs up to the hand-over to the transport; logged as simulated.
//   - live: the message is queued and sent by the mail worker, with retries.

// Operating modes of the mail delivery.
const (
	MailOff        = "off"
	MailSimulation = "simulation"
	MailLive       = "live"
)

// Ways of sending mail.
const (
	MailSMTP    = "smtp"
	MailM365    = "m365"    // Microsoft 365 as an application (Graph, client credentials)
	MailAccount = "account" // a connected Microsoft account (Graph or SMTP with XOAUTH2)
)

// Pauses before the retries of a message that could not be sent.
var mailRetries = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// MailConfig is the stored mail configuration with its secrets decrypted.
type MailConfig struct {
	Mode     string `json:"mode"`
	Method   string `json:"method"`
	From     string `json:"from"`
	FromName string `json:"from_name"`
	ReplyTo  string `json:"reply_to"`
	LogDays  int    `json:"log_days"`
	// SMTP
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
	// Microsoft 365 (application)
	Tenant       string `json:"tenant"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	ObjectID     string `json:"object_id"`
	// Microsoft account (connected)
	AccountKind      string `json:"account_kind"`
	AccountClientID  string `json:"account_client_id"`
	AccountSecret    string `json:"account_secret,omitempty"`
	AccountTransport string `json:"account_transport"`
	AccountSMTPHost  string `json:"account_smtp_host"`
	// SecretExpires is the optional expiry date of the client secret of the chosen way.
	SecretExpires string `json:"secret_expires"`
}

// MailConnection is the state of a connected Microsoft account.
type MailConnection struct {
	Address     string `json:"address"`
	ConnectedAt int64  `json:"connected_at"`
	RefreshedAt int64  `json:"refreshed_at"`
	Expired     bool   `json:"expired"`
	refresh     string
}

// MailCheck is the result of the last connection check of the mail delivery.
type MailCheck = Check

// NotifySettings say who gets notifications and about what.
type NotifySettings struct {
	To        string `json:"to"`
	JobFailed bool   `json:"job_failed"`
	Auto      bool   `json:"auto"`
	Reach     bool   `json:"reach"`
	Findings  bool   `json:"findings"`
	// Changes and SiteMail are what sites report: changes made there without Lighthouse, and
	// e-mails of WordPress reported instead of sent.
	Changes  bool `json:"changes"`
	SiteMail bool `json:"site_mail"`
	// Comments: comments that wait for a decision, from CommentsFrom on; 0 announces none.
	Comments     bool `json:"comments"`
	CommentsFrom int  `json:"comments_from"`
}

// mailer holds the state of the delivery that is not stored.
type mailer struct {
	wake   chan struct{}
	mu     sync.Mutex
	states map[string]oauthState
}

type oauthState struct {
	verifier string
	userID   int64
	created  time.Time
}

func newMailer() *mailer {
	return &mailer{wake: make(chan struct{}, 1), states: map[string]oauthState{}}
}

func (a *App) microsoft() mail.Microsoft {
	return mail.Microsoft{LoginURL: a.GraphLoginURL, GraphURL: a.GraphURL}
}

func flagSetting(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// MailConfig loads the mail configuration in force: what is stored, with the secrets the
// environment gives in place of the stored ones.
func (a *App) MailConfig() MailConfig {
	c := a.storedMailConfig()
	if v := a.Cfg.Secret(config.SecretSMTPPassword); v != "" {
		c.Password = v
	}
	if v := a.Cfg.Secret(config.SecretM365Client); v != "" {
		c.ClientSecret = v
	}
	if v := a.Cfg.Secret(config.SecretAccountClient); v != "" {
		c.AccountSecret = v
	}
	return c
}

// storedMailConfig loads the mail configuration as it was saved through the interface.
func (a *App) storedMailConfig() MailConfig {
	s := a.Store.Setting
	port, _ := strconv.Atoi(s("smtp_port", "587"))
	days, _ := strconv.Atoi(s("mail_log_days", "90"))
	password, _ := a.Keys.Decrypt(s("smtp_password", ""))
	secret, _ := a.Keys.Decrypt(s("m365_secret", ""))
	accountSecret, _ := a.Keys.Decrypt(s("msa_secret", ""))
	c := MailConfig{
		Mode: s("mail_mode", MailOff), Method: s("mail_method", MailSMTP), From: s("mail_from", ""), FromName: s("mail_from_name", a.AppName()),
		ReplyTo: s("mail_reply_to", ""), LogDays: days,
		Host: s("smtp_host", ""), Port: port, Security: s("smtp_security", mail.SecurityStartTLS), User: s("smtp_user", ""), Password: password,
		Tenant: s("m365_tenant", ""), ClientID: s("m365_client", ""), ClientSecret: secret, ObjectID: s("m365_object_id", ""),
		AccountKind: s("msa_kind", mail.AccountWork), AccountClientID: s("msa_client", ""), AccountSecret: accountSecret,
		AccountTransport: s("msa_transport", mail.TransportGraph), AccountSMTPHost: s("msa_smtp_host", ""),
		SecretExpires: s("mail_secret_expires", ""),
	}
	if c.AccountSMTPHost == "" {
		c.AccountSMTPHost = defaultAccountSMTP(c.AccountKind)
	}
	if !validRetention(c.LogDays) {
		c.LogDays = 90
	}
	return c
}

func defaultAccountSMTP(kind string) string {
	if kind == mail.AccountPersonal {
		return mail.SMTPPersonal
	}
	return mail.SMTPWork
}

// MailConnection returns the connected Microsoft account, if any.
func (a *App) MailConnection() MailConnection {
	s := a.Store.Setting
	refresh, _ := a.Keys.Decrypt(s("msa_refresh", ""))
	at, _ := strconv.ParseInt(s("msa_connected_at", "0"), 10, 64)
	ref, _ := strconv.ParseInt(s("msa_refreshed_at", "0"), 10, 64)
	return MailConnection{Address: s("msa_address", ""), ConnectedAt: at, RefreshedAt: ref, Expired: s("msa_expired", "") == "1", refresh: refresh}
}

// NotifySettings loads who is notified about what.
func (a *App) NotifySettings() NotifySettings {
	s := a.Store.Setting
	return NotifySettings{To: s("mail_to", ""), JobFailed: s("notify_job_failed", "1") == "1", Auto: s("notify_auto", "1") == "1",
		Reach: s("notify_reach", "1") == "1", Findings: s("notify_findings", "1") == "1",
		Changes: s("notify_changes", "0") == "1", SiteMail: s("notify_site_mail", "0") == "1",
		Comments: s("notify_comments", "1") == "1", CommentsFrom: a.commentsFrom()}
}

// LastMailCheck returns the result of the last connection check.
func (a *App) LastMailCheck() MailCheck {
	var c MailCheck
	if raw := a.Store.Setting("mail_check", ""); raw != "" {
		decodeJSON(raw, &c)
	}
	return c
}

// MailComplete reports whether the chosen way has everything it needs; it does not connect.
func (c MailConfig) MailComplete(conn MailConnection) bool {
	if _, err := mail.ParseAddress(c.From); err != nil && c.Method != MailAccount {
		return false
	}
	switch c.Method {
	case MailM365:
		return mail.ValidTenant(c.Tenant) && mail.ValidClientID(c.ClientID) && c.ClientSecret != ""
	case MailAccount:
		return mail.ValidClientID(c.AccountClientID) && c.AccountSecret != "" && conn.refresh != "" && !conn.Expired
	}
	return c.Host != "" && c.Port > 0
}

// MailStatus names the state shown at the top of the mail settings.
func (a *App) MailStatus() string {
	c, conn := a.MailConfig(), a.MailConnection()
	check := a.LastMailCheck()
	switch {
	case c.Mode == MailLive && (!check.OK || (c.Method == MailAccount && conn.Expired)):
		return "live_error"
	case c.Mode == MailLive:
		return "live"
	case c.Mode == MailSimulation:
		return "simulation"
	case c.Host != "" || c.Tenant != "" || c.AccountClientID != "":
		return "saved"
	}
	return "unset"
}

// migrateMail fills the settings that came with the operating mode for installations that
// sent mail before: a configured delivery keeps running.
func (a *App) migrateMail() {
	if _, err := a.Store.LookupSetting("mail_mode"); err != nil {
		return
	}
	if v, _ := a.Store.LookupSetting("mail_mode"); v != "" {
		return
	}
	c := a.MailConfig()
	mode := MailOff
	if c.MailComplete(a.MailConnection()) {
		mode = MailLive
		// The connection worked before; the first check of this version confirms it.
		a.Store.SetSetting("mail_check", encodeJSON(MailCheck{At: a.Clock().Unix(), OK: true}))
	}
	a.Store.SetSetting("mail_mode", mode)
	if a.Store.Setting("mail_from_name", "") == "" {
		a.Store.SetSetting("mail_from_name", a.AppName())
	}
}

// SaveMailConfig stores the mail configuration without checking the connection. Incomplete
// settings are allowed; only values that could change the header of a message are refused.
// An empty secret keeps the stored one as long as it would go to the same place.
func (a *App) SaveMailConfig(in MailConfig) error {
	cur := a.storedMailConfig()
	trim := strings.TrimSpace
	in.From, in.FromName, in.ReplyTo = trim(in.From), trim(in.FromName), trim(in.ReplyTo)
	in.Host, in.User, in.Tenant, in.ObjectID = trim(in.Host), trim(in.User), trim(in.Tenant), strings.ToLower(trim(in.ObjectID))
	in.ClientID, in.AccountClientID, in.AccountSMTPHost = strings.ToLower(trim(in.ClientID)), strings.ToLower(trim(in.AccountClientID)), trim(in.AccountSMTPHost)
	in.SecretExpires = trim(in.SecretExpires)
	switch in.Method {
	case MailSMTP, MailM365, MailAccount:
	default:
		return Invalid("mail_settings.invalid_method")
	}
	for _, v := range []string{in.From, in.FromName, in.ReplyTo, in.Host, in.User, in.Tenant, in.ClientID, in.AccountClientID, in.AccountSMTPHost, in.ObjectID} {
		if strings.ContainsAny(v, "\r\n") {
			return Invalid("mail_settings.line_break")
		}
	}
	if in.From != "" {
		if _, err := mail.ParseAddress(in.From); err != nil {
			return Invalid("mail_settings.invalid_from")
		}
	}
	if in.ReplyTo != "" {
		if _, err := mail.ParseAddress(in.ReplyTo); err != nil {
			return Invalid("mail_settings.invalid_reply_to")
		}
	}
	if in.Tenant != "" && !mail.ValidTenant(in.Tenant) {
		return Invalid("mail_settings.invalid_tenant")
	}
	for _, id := range []string{in.ClientID, in.AccountClientID, in.ObjectID} {
		if id != "" && !mail.ValidClientID(id) {
			return Invalid("mail_settings.invalid_client_id")
		}
	}
	if in.Port == 0 {
		in.Port = 587
	}
	if in.Port < 1 || in.Port > 65535 {
		return Invalid("mail_settings.invalid_port")
	}
	switch in.Security {
	case mail.SecurityStartTLS, mail.SecurityTLS, mail.SecurityNone:
	default:
		return Invalid("mail_settings.invalid_security")
	}
	if in.User != "" && in.Security == mail.SecurityNone {
		return Invalid("mail_settings.auth_needs_tls")
	}
	if !mail.ValidAccountKind(in.AccountKind) {
		in.AccountKind = mail.AccountWork
	}
	if in.AccountTransport != mail.TransportSMTP {
		in.AccountTransport = mail.TransportGraph
	}
	if in.AccountSMTPHost == "" {
		in.AccountSMTPHost = defaultAccountSMTP(in.AccountKind)
	}
	if !ValidExpiry(in.SecretExpires) {
		return Invalid("mail_settings.invalid_expiry")
	}
	if !validRetention(in.LogDays) {
		return Invalid("mail_settings.invalid_log_days")
	}
	// A stored secret is never sent to a different server or application.
	if in.Password == "" && in.Host == cur.Host && in.User == cur.User && in.Port == cur.Port {
		in.Password = cur.Password
	}
	if in.User == "" {
		in.Password = ""
	}
	if in.ClientSecret == "" && in.Tenant == cur.Tenant && in.ClientID == cur.ClientID {
		in.ClientSecret = cur.ClientSecret
	}
	if in.AccountSecret == "" && in.AccountClientID == cur.AccountClientID && in.AccountKind == cur.AccountKind {
		in.AccountSecret = cur.AccountSecret
	}
	// A secret given by the environment is not entered here; what was stored before stays.
	if a.Cfg.Secret(config.SecretSMTPPassword) != "" {
		in.Password = cur.Password
	}
	if a.Cfg.Secret(config.SecretM365Client) != "" {
		in.ClientSecret = cur.ClientSecret
	}
	if a.Cfg.Secret(config.SecretAccountClient) != "" {
		in.AccountSecret = cur.AccountSecret
	}
	enc := func(v string) (string, error) { return a.Keys.Encrypt(v) }
	pw, err := enc(in.Password)
	if err != nil {
		return err
	}
	sec, err := enc(in.ClientSecret)
	if err != nil {
		return err
	}
	asec, err := enc(in.AccountSecret)
	if err != nil {
		return err
	}
	// Another application or a different way of signing in cannot use the old connection.
	conn := a.MailConnection()
	if conn.refresh != "" && (in.AccountClientID != cur.AccountClientID || in.AccountKind != cur.AccountKind || in.AccountTransport != cur.AccountTransport) {
		a.disconnectMail()
	}
	for k, v := range map[string]string{
		"mail_method": in.Method, "mail_from": in.From, "mail_from_name": in.FromName, "mail_reply_to": in.ReplyTo, "mail_log_days": strconv.Itoa(in.LogDays),
		"smtp_host": in.Host, "smtp_port": strconv.Itoa(in.Port), "smtp_security": in.Security, "smtp_user": in.User, "smtp_password": pw,
		"m365_tenant": in.Tenant, "m365_client": in.ClientID, "m365_secret": sec, "m365_object_id": in.ObjectID,
		"msa_kind": in.AccountKind, "msa_client": in.AccountClientID, "msa_secret": asec, "msa_transport": in.AccountTransport, "msa_smtp_host": in.AccountSMTPHost,
		"mail_secret_expires": in.SecretExpires,
	} {
		if err := a.Store.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

// ConnectionChanged reports whether two configurations reach a different place.
func (c MailConfig) ConnectionChanged(o MailConfig) bool {
	return c.Method != o.Method || c.From != o.From || c.Host != o.Host || c.Port != o.Port || c.Security != o.Security || c.User != o.User ||
		c.Password != o.Password || c.Tenant != o.Tenant || c.ClientID != o.ClientID || c.ClientSecret != o.ClientSecret ||
		c.AccountKind != o.AccountKind || c.AccountClientID != o.AccountClientID || c.AccountSecret != o.AccountSecret ||
		c.AccountTransport != o.AccountTransport || c.AccountSMTPHost != o.AccountSMTPHost
}

// SaveNotifySettings stores who is notified about what.
func (a *App) SaveNotifySettings(in NotifySettings) error {
	to, err := mail.ParseRecipients(in.To)
	if err != nil {
		return Invalid("mail_settings.invalid_recipients")
	}
	if in.CommentsFrom < 0 || in.CommentsFrom > maxCommentsFrom {
		return InvalidP("errors.comments_from", lang.Params{"max": maxCommentsFrom})
	}
	for k, v := range map[string]string{
		"mail_to": strings.Join(to, ", "), "notify_job_failed": flagSetting(in.JobFailed), "notify_auto": flagSetting(in.Auto),
		"notify_reach": flagSetting(in.Reach), "notify_findings": flagSetting(in.Findings),
		"notify_changes": flagSetting(in.Changes), "notify_site_mail": flagSetting(in.SiteMail),
		"notify_comments": flagSetting(in.Comments), "notify_comments_from": strconv.Itoa(in.CommentsFrom),
	} {
		if err := a.Store.SetSetting(k, v); err != nil {
			return err
		}
	}
	return nil
}

// SetMailMode switches the operating mode. Live needs a successful check first.
func (a *App) SetMailMode(ctx context.Context, mode, actor string) (MailCheck, error) {
	switch mode {
	case MailOff, MailSimulation:
		a.Store.SetSetting("mail_mode", mode)
		a.wakeMailer()
		return a.LastMailCheck(), nil
	case MailLive:
		check := a.CheckMail(ctx, actor)
		if !check.OK {
			return check, Fail(409, "MAIL_CHECK_FAILED", "mail_settings.check_failed_not_live")
		}
		a.Store.SetSetting("mail_mode", MailLive)
		a.wakeMailer()
		return check, nil
	}
	return MailCheck{}, Invalid("mail_settings.invalid_mode")
}

// smtpConfig is the SMTP side of the configuration.
func (a *App) smtpConfig(c MailConfig) mail.SMTPConfig {
	hello := "localhost"
	if u, err := url.Parse(a.BaseURL()); err == nil && u.Hostname() != "" {
		hello = u.Hostname()
	}
	return mail.SMTPConfig{Host: c.Host, Port: c.Port, Security: c.Security, User: c.User, Password: c.Password, HelloName: hello, RootCAs: a.MailRoots}
}

// accountSMTP is the SMTP side of a connected account: port 587 with STARTTLS, unless the
// server is given as host:port.
func (a *App) accountSMTP(c MailConfig, address, token string) mail.SMTPConfig {
	host, port := c.AccountSMTPHost, 587
	if h, p, err := net.SplitHostPort(host); err == nil {
		if n, err := strconv.Atoi(p); err == nil {
			host, port = h, n
		}
	}
	return mail.SMTPConfig{Host: host, Port: port, Security: mail.SecurityStartTLS, User: address, OAuthToken: token, HelloName: a.smtpConfig(c).HelloName, RootCAs: a.MailRoots}
}

func (c MailConfig) app() mail.AppConfig {
	return mail.AppConfig{Tenant: c.Tenant, ClientID: c.ClientID, Secret: c.ClientSecret}
}

// MailCallbackURL is where Microsoft returns after connecting an account.
func (a *App) MailCallbackURL() string { return a.BaseURL() + "/mail/oauth/callback" }

func (a *App) account(c MailConfig) mail.AccountConfig {
	return mail.AccountConfig{Kind: c.AccountKind, ClientID: c.AccountClientID, Secret: c.AccountSecret, RedirectURL: a.MailCallbackURL(), Transport: c.AccountTransport}
}

// accountToken fetches an access token for the connected account and keeps a refresh token
// that Microsoft handed out with it. A refused refresh marks the connection as expired.
func (a *App) accountToken(ctx context.Context, c MailConfig) (string, MailConnection, error) {
	conn := a.MailConnection()
	if conn.refresh == "" {
		return "", conn, mail.Fail("mail_errors.not_connected", nil)
	}
	tok, err := a.microsoft().Refresh(ctx, a.account(c), conn.refresh)
	if err != nil {
		var me *mail.Error
		if errors.As(err, &me) && me.Key == "mail_errors.ms_connection_expired" && !conn.Expired {
			a.Store.SetSetting("msa_expired", "1")
			a.Store.Audit(systemActor, "", "mail.expired", "", "@auditlog.mail_expired")
		}
		return "", conn, err
	}
	if tok.RefreshToken != "" && tok.RefreshToken != conn.refresh {
		if enc, err := a.Keys.Encrypt(tok.RefreshToken); err == nil {
			a.Store.SetSetting("msa_refresh", enc)
		}
	}
	a.Store.SetSetting("msa_refreshed_at", strconv.FormatInt(a.Clock().Unix(), 10))
	a.Store.SetSetting("msa_expired", "")
	conn.RefreshedAt, conn.Expired = a.Clock().Unix(), false
	return tok.AccessToken, conn, nil
}

// deliver hands one message to the chosen way.
func (a *App) deliver(ctx context.Context, c MailConfig, m mail.Message) error {
	switch c.Method {
	case MailM365:
		return a.microsoft().SendAsApp(ctx, c.app(), m)
	case MailAccount:
		token, conn, err := a.accountToken(ctx, c)
		if err != nil {
			return err
		}
		m.From = conn.Address
		if c.AccountTransport == mail.TransportSMTP {
			return mail.SendSMTP(ctx, a.accountSMTP(c, conn.Address, token), m)
		}
		return a.microsoft().SendAsAccount(ctx, token, m)
	}
	return mail.SendSMTP(ctx, a.smtpConfig(c), m)
}

// MailContext tells the log what caused a message.
type MailContext struct {
	Trigger string // stable key, such as "job.failed" or "site.unreachable"
	Actor   string
	Ref     string // the object concerned, such as a site or a job
}

// sender returns the address a message goes out from.
func (a *App) sender(c MailConfig) string {
	if c.Method == MailAccount {
		return a.MailConnection().Address
	}
	return c.From
}

// message builds a message to one recipient.
func (a *App) message(c MailConfig, to, subject, body string) mail.Message {
	from := a.sender(c)
	body = strings.TrimRight(body, "\n") + "\n\n-- \n" + a.AppName() + "\n" + a.BaseURL() + "\n"
	return mail.Message{From: from, FromName: c.FromName, ReplyTo: c.ReplyTo, To: []string{to}, Subject: "[" + a.AppName() + "] " + subject,
		Body: body, MessageID: mail.NewMessageID(from), Date: a.Clock()}
}

func entryOf(c MailConfig, mc MailContext, m mail.Message, status string) store.MailEntry {
	return store.MailEntry{Trigger: mc.Trigger, Actor: mc.Actor, Ref: mc.Ref, From: m.From, FromName: m.FromName, To: strings.Join(m.To, ", "),
		ReplyTo: m.ReplyTo, Subject: m.Subject, MessageID: m.MessageID, Method: c.Method, Mode: c.Mode, Status: status}
}

// errorText stores a failure in the log as the key of its text and the answer of the server.
func errorText(err error) string {
	var me *mail.Error
	if errors.As(err, &me) && me.Key != "" {
		if me.Detail != "" {
			return me.Key + "|" + me.Detail
		}
		return me.Key
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

// Mail sends a message to each recipient separately, as the operating mode says. Nobody sees
// the addresses of the others.
func (a *App) Mail(mc MailContext, recipients []string, subject, body string) {
	c := a.MailConfig()
	queued := false
	for _, to := range recipients {
		m := a.message(c, to, subject, body)
		switch c.Mode {
		case MailLive:
			a.Store.AddMail(entryOf(c, mc, m, store.MailWaiting), m.Body, a.Clock().Unix())
			queued = true
		case MailSimulation:
			a.Store.AddMail(entryOf(c, mc, m, store.MailSimulated), "", 0)
		default:
			a.Store.AddMail(entryOf(c, mc, m, store.MailNotSent), "", 0)
		}
	}
	if queued {
		a.wakeMailer()
	}
}

// SendTestMail sends a real message to one address, whatever the operating mode, and waits.
func (a *App) SendTestMail(ctx context.Context, to, actor string) error {
	addr, err := mail.ParseAddress(to)
	if err != nil {
		return Invalid("mail_settings.invalid_test_recipient")
	}
	c := a.MailConfig()
	m := a.message(c, addr, lang.T("mail_texts.test_subject", nil), lang.T("mail_texts.test_body", lang.Params{"actor": actor}))
	entry := entryOf(c, MailContext{Trigger: "mail.test", Actor: actor}, m, store.MailWaiting)
	entry.Attempts = 1
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	err = a.deliver(ctx, c, m)
	entry.Status, entry.Response = store.MailSent, ""
	if err != nil {
		entry.Status, entry.Response = store.MailFailed, errorText(err)
	}
	a.Store.AddMail(entry, "", 0)
	if err != nil {
		return a.mailFailure(err)
	}
	return nil
}

// mailFailure turns a failed delivery into an error for the interface.
func (a *App) mailFailure(err error) error {
	var me *mail.Error
	if errors.As(err, &me) && me.Key != "" {
		e := FailP(502, "MAIL", me.Key, nil)
		if me.Detail != "" {
			e.Detail = me.Detail
			e.Message += " (" + me.Detail + ")"
		}
		return e
	}
	return Fail(502, "MAIL", err.Error())
}

// CheckMail tests the connection of the chosen way without sending anything and keeps the result.
func (a *App) CheckMail(ctx context.Context, actor string) MailCheck {
	c := a.MailConfig()
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	check := MailCheck{At: a.Clock().Unix(), OK: true}
	step := func(key string, err error) bool {
		s := CheckStep{Key: key, OK: err == nil}
		if err != nil {
			var me *mail.Error
			if errors.As(err, &me) && me.Key != "" {
				s.Error, s.Detail = me.Key, me.Detail
			} else if ae, ok := err.(*Error); ok && ae.Key != "" {
				s.Error = ae.Key
			} else {
				s.Error = "mail_errors.connect"
				s.Detail = err.Error()
			}
			check.OK = false
		}
		check.Steps = append(check.Steps, s)
		return err == nil
	}
	sender := func() error {
		if _, err := mail.ParseAddress(c.From); err != nil {
			return Invalid("mail_settings.missing_from")
		}
		return nil
	}
	switch c.Method {
	case MailM365:
		if step("mail_check.settings", firstErr(sender(), c.app().Validate())) {
			_, err := a.microsoft().AppToken(c.app())
			step("mail_check.ms_signin", err)
		}
	case MailAccount:
		conn := a.MailConnection()
		var settingsErr error
		if !mail.ValidClientID(c.AccountClientID) || c.AccountSecret == "" {
			settingsErr = mail.Fail("mail_errors.incomplete", nil)
		}
		if step("mail_check.settings", settingsErr) && step("mail_check.connected", connErr(conn)) {
			token, conn, err := a.accountToken(ctx, c)
			if step("mail_check.ms_token", err) {
				if c.AccountTransport == mail.TransportSMTP {
					step("mail_check.smtp_signin", mail.CheckSMTP(ctx, a.accountSMTP(c, conn.Address, token)))
				} else {
					_, err := a.microsoft().Me(ctx, token)
					step("mail_check.ms_account", err)
				}
			}
		}
	default:
		if step("mail_check.settings", firstErr(sender(), a.smtpConfig(c).Validate())) {
			step("mail_check.smtp_signin", mail.CheckSMTP(ctx, a.smtpConfig(c)))
		}
	}
	a.Store.SetSetting("mail_check", encodeJSON(check))
	entry := store.MailEntry{Trigger: "mail.check", Actor: actor, From: a.sender(c), Method: c.Method, Mode: c.Mode, Status: store.MailChecked, Attempts: 1}
	if !check.OK {
		last := check.Steps[len(check.Steps)-1]
		entry.Status, entry.Response = store.MailFailed, last.Error
		if last.Detail != "" {
			entry.Response += "|" + last.Detail
		}
	}
	a.Store.AddMail(entry, "", 0)
	return check
}

func connErr(conn MailConnection) error {
	if conn.refresh == "" {
		return mail.Fail("mail_errors.not_connected", nil)
	}
	if conn.Expired {
		return mail.Fail("mail_errors.ms_connection_expired", nil)
	}
	return nil
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

// WakeMail lets the mail worker look at the queue at once.
func (a *App) WakeMail() { a.wakeMailer() }

func (a *App) wakeMailer() {
	select {
	case a.mailer.wake <- struct{}{}:
	default:
	}
}

// mailWorker sends queued messages, retries failed ones, keeps the log short and the
// connection of a Microsoft account alive.
func (a *App) mailWorker() {
	defer a.workers.Done()
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	lastHousekeeping := time.Time{}
	// The first round waits for the first message or tick; messages left from before a
	// restart go out with it.
	for {
		select {
		case <-a.stop:
			return
		case <-a.mailer.wake:
		case <-ticker.C:
		}
		a.sendDueMail()
		if time.Since(lastHousekeeping) > time.Hour {
			lastHousekeeping = time.Now()
			a.mailHousekeeping()
		}
	}
}

func (a *App) sendDueMail() {
	due, err := a.Store.DueMails(a.Clock().Unix(), 20)
	if err != nil || len(due) == 0 {
		return
	}
	c := a.MailConfig()
	for _, q := range due {
		e := q.Entry
		if c.Mode != MailLive {
			// Switched off or to simulation while the message waited.
			status := store.MailNotSent
			if c.Mode == MailSimulation {
				status = store.MailSimulated
			}
			a.Store.FinishMail(e.ID, status, "mail_errors.mode_changed", e.Attempts, 0)
			continue
		}
		m := mail.Message{From: a.sender(c), FromName: e.FromName, ReplyTo: e.ReplyTo, To: strings.Split(e.To, ", "), Subject: e.Subject,
			Body: q.Body, MessageID: e.MessageID, Date: time.Unix(e.CreatedAt, 0)}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		err := a.deliver(ctx, c, m)
		cancel()
		attempts := e.Attempts + 1
		switch {
		case err == nil:
			a.Store.FinishMail(e.ID, store.MailSent, "", attempts, 0)
		case mail.Temporary(err) && attempts <= len(mailRetries):
			a.Store.FinishMail(e.ID, store.MailWaiting, errorText(err), attempts, a.Clock().Add(mailRetries[attempts-1]).Unix())
		default:
			a.Store.FinishMail(e.ID, store.MailFailed, errorText(err), attempts, 0)
			a.Log.Warn("mail not delivered", "subject", e.Subject, "error", err.Error())
			a.Store.Audit(systemActor, "", "mail.failed", "", lang.Pair(e.Subject, err.Error()))
		}
	}
}

// mailHousekeeping removes old log entries and renews the connection of a Microsoft account
// once a week, so a connection that is rarely used does not expire.
func (a *App) mailHousekeeping() {
	c := a.MailConfig()
	if c.LogDays != KeepForever {
		a.Store.PruneMailLog(a.Clock().AddDate(0, 0, -c.LogDays).Unix())
	}
	if c.Method != MailAccount {
		return
	}
	conn := a.MailConnection()
	if conn.refresh == "" || conn.Expired || a.Clock().Unix()-conn.RefreshedAt < int64((7*24*time.Hour).Seconds()) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if _, _, err := a.accountToken(ctx, c); err != nil {
		a.Log.Warn("renewing the mail connection failed", "error", err.Error())
	}
}

// StartMailConnection begins connecting a Microsoft account and returns the address of the
// sign-in window. The state ties the answer to this person and expires after ten minutes.
func (a *App) StartMailConnection(userID int64) (string, error) {
	c := a.MailConfig()
	if !mail.ValidClientID(c.AccountClientID) || c.AccountSecret == "" {
		return "", Invalid("mail_settings.account_incomplete")
	}
	if a.BaseURL() == "" {
		return "", Invalid("mail_settings.base_url_missing")
	}
	state, verifier := keys.RandomToken(24), oauth2.GenerateVerifier()
	a.mailer.mu.Lock()
	for k, s := range a.mailer.states {
		if time.Since(s.created) > 10*time.Minute {
			delete(a.mailer.states, k)
		}
	}
	a.mailer.states[state] = oauthState{verifier: verifier, userID: userID, created: time.Now()}
	a.mailer.mu.Unlock()
	return a.microsoft().AuthURL(a.account(c), state, verifier), nil
}

// FinishMailConnection completes the connection with the code Microsoft returned.
func (a *App) FinishMailConnection(ctx context.Context, userID int64, state, code, actor string) error {
	a.mailer.mu.Lock()
	st, ok := a.mailer.states[state]
	delete(a.mailer.states, state)
	a.mailer.mu.Unlock()
	if !ok || st.userID != userID || time.Since(st.created) > 10*time.Minute {
		return Invalid("mail_settings.connect_state_invalid")
	}
	c := a.MailConfig()
	tok, err := a.microsoft().Exchange(ctx, a.account(c), code, st.verifier)
	if err != nil {
		return a.mailFailure(err)
	}
	address := mail.AddressFromIDToken(tok)
	if c.AccountTransport == mail.TransportGraph {
		if me, err := a.microsoft().Me(ctx, tok.AccessToken); err == nil && me != "" {
			address = me
		}
	}
	if _, err := mail.ParseAddress(address); err != nil {
		return Invalid("mail_settings.connect_no_address")
	}
	enc, err := a.Keys.Encrypt(tok.RefreshToken)
	if err != nil {
		return err
	}
	now := strconv.FormatInt(a.Clock().Unix(), 10)
	for k, v := range map[string]string{"msa_refresh": enc, "msa_address": address, "msa_connected_at": now, "msa_refreshed_at": now, "msa_expired": ""} {
		a.Store.SetSetting(k, v)
	}
	a.Store.Audit(actor, "", "settings.mail", "", lang.Ref("auditlog.mail_account_connected", lang.Params{"address": address}))
	return nil
}

// DisconnectMail forgets the connected account.
func (a *App) DisconnectMail(actor string) {
	address := a.MailConnection().Address
	a.disconnectMail()
	a.Store.Audit(actor, "", "settings.mail", "", lang.Ref("auditlog.mail_account_disconnected", lang.Params{"address": address}))
}

func (a *App) disconnectMail() {
	for _, k := range []string{"msa_refresh", "msa_address", "msa_connected_at", "msa_refreshed_at", "msa_expired"} {
		a.Store.SetSetting(k, "")
	}
}

// mailNotices lists standing hints about the mail delivery.
func (a *App) mailNotices() []Notice {
	c := a.MailConfig()
	var out []Notice
	if c.Mode == MailSimulation {
		out = append(out, Notice{Key: "notices.mail_simulation", Kind: "warn"})
	}
	if c.Method == MailAccount && c.Mode != MailOff && a.MailConnection().Expired {
		out = append(out, Notice{Key: "notices.mail_connection_expired", Kind: "error"})
	}
	return out
}

func encodeJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func decodeJSON(raw string, v any) { json.Unmarshal([]byte(raw), v) }

// MigrateMailForTest runs the migration of the mail settings again (tests only).
func (a *App) MigrateMailForTest() { a.migrateMail() }
