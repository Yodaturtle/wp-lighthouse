package mail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"strings"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// Security modes of the connection to the mail server.
const (
	SecurityStartTLS = "starttls"
	SecurityTLS      = "tls"
	SecurityNone     = "none"
)

// SMTPConfig describes the mail server and the sign-in there.
type SMTPConfig struct {
	Host     string
	Port     int
	Security string
	User     string
	Password string
	// OAuthToken signs in with SASL XOAUTH2 instead of a password.
	OAuthToken string
	// HelloName is announced to the server; it defaults to "localhost".
	HelloName string
	// RootCAs overrides the trusted certificate authorities (tests only).
	RootCAs *x509.CertPool
}

// Validate checks that the configuration is complete enough to connect.
func (c SMTPConfig) Validate() error {
	if strings.TrimSpace(c.Host) == "" || strings.ContainsAny(c.Host, " \r\n/") {
		return Fail("mail_errors.smtp_host", nil)
	}
	if c.Port < 1 || c.Port > 65535 {
		return Fail("mail_errors.smtp_port", nil)
	}
	switch c.Security {
	case SecurityStartTLS, SecurityTLS, SecurityNone:
	default:
		return Fail("mail_errors.smtp_security", nil)
	}
	if (c.User != "" || c.OAuthToken != "") && c.Security == SecurityNone {
		return Fail("mail_errors.auth_needs_tls", nil)
	}
	return nil
}

func (c SMTPConfig) client() (*gomail.Client, error) {
	hello := c.HelloName
	if hello == "" {
		hello = "localhost"
	}
	opts := []gomail.Option{
		gomail.WithPort(c.Port),
		gomail.WithTimeout(30 * time.Second),
		gomail.WithHELO(hello),
		// The certificate is always checked; there is no switch to skip it.
		gomail.WithTLSConfig(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12, RootCAs: c.RootCAs}),
	}
	switch c.Security {
	case SecurityTLS:
		opts = append(opts, gomail.WithSSL())
	case SecurityStartTLS:
		// No silent downgrade: without STARTTLS nothing is sent.
		opts = append(opts, gomail.WithTLSPolicy(gomail.TLSMandatory))
	default:
		opts = append(opts, gomail.WithTLSPolicy(gomail.NoTLS))
	}
	switch {
	case c.OAuthToken != "":
		opts = append(opts, gomail.WithSMTPAuth(gomail.SMTPAuthXOAUTH2), gomail.WithUsername(c.User), gomail.WithPassword(c.OAuthToken))
	case c.User != "":
		opts = append(opts, gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover), gomail.WithUsername(c.User), gomail.WithPassword(c.Password))
	}
	cl, err := gomail.NewClient(c.Host, opts...)
	if err != nil {
		return nil, Fail("mail_errors.smtp_settings", err)
	}
	return cl, nil
}

// dialError tells apart what went wrong while connecting and signing in.
func dialError(err error) error {
	text := strings.ToLower(err.Error())
	var netErr *net.OpError
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	switch {
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostErr), strings.Contains(text, "x509:"):
		return Fail("mail_errors.certificate", err)
	case strings.Contains(text, "starttls"):
		return Fail("mail_errors.no_starttls", err)
	case strings.Contains(text, "tls:"):
		return Fail("mail_errors.tls", err)
	case strings.Contains(text, "auth"), strings.Contains(text, "535"), strings.Contains(text, "534"):
		return Fail("mail_errors.auth_failed", err)
	case errors.As(err, &dnsErr), errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded):
		return Fail("mail_errors.unreachable", err)
	}
	return Fail("mail_errors.connect", err)
}

// CheckSMTP connects, signs in and leaves again without sending anything.
func CheckSMTP(ctx context.Context, c SMTPConfig) error {
	if err := c.Validate(); err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.DialWithContext(ctx); err != nil {
		return dialError(err)
	}
	cl.Close()
	return nil
}

// SendSMTP delivers one message.
func SendSMTP(ctx context.Context, c SMTPConfig, m Message) error {
	if err := c.Validate(); err != nil {
		return err
	}
	msg, err := m.build()
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return err
	}
	if err := cl.DialWithContext(ctx); err != nil {
		return dialError(err)
	}
	defer cl.Close()
	if err := cl.Send(msg); err != nil {
		var se *gomail.SendError
		if errors.As(err, &se) {
			switch se.Reason {
			case gomail.ErrSMTPMailFrom:
				return Fail("mail_errors.sender_rejected", err)
			case gomail.ErrSMTPRcptTo:
				return Fail("mail_errors.recipient_rejected", err)
			}
		}
		return Fail("mail_errors.not_accepted", err)
	}
	return nil
}

// Temporary reports whether a failed delivery is worth another attempt later.
func Temporary(err error) bool {
	var me *Error
	if errors.As(err, &me) {
		switch me.Key {
		case "mail_errors.smtp_host", "mail_errors.smtp_port", "mail_errors.smtp_security", "mail_errors.auth_needs_tls",
			"mail_errors.invalid_sender", "mail_errors.invalid_recipient", "mail_errors.invalid_reply_to", "mail_errors.incomplete",
			"mail_errors.not_connected", "mail_errors.ms_connection_expired", "mail_errors.ms_client_rejected", "mail_errors.ms_tenant_unknown",
			"mail_errors.ms_app_forbidden", "mail_errors.ms_account_forbidden", "mail_errors.ms_mailbox_unknown":
			return false
		}
	}
	var se *gomail.SendError
	if errors.As(err, &se) && !se.IsTemp() && se.Reason == gomail.ErrSMTPRcptTo {
		return false
	}
	return true
}
