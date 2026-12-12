package mail

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"testing"

	"golang.org/x/oauth2"

	"lighthouse/internal/mail/smtptest"
)

func testMessage(to ...string) Message {
	return Message{From: "lighthouse@example.org", FromName: "Lighthouse Test", ReplyTo: "help@example.org", To: to,
		Subject: "Prüfung  mit\tLeerzeichen", Body: "Zeile eins\nÄnderung zwei\n", MessageID: NewMessageID("lighthouse@example.org")}
}

func keyOf(err error) string {
	var me *Error
	if errors.As(err, &me) {
		return me.Key
	}
	return ""
}

func TestAddresses(t *testing.T) {
	if a, err := ParseAddress(" Admin <admin@example.org> "); err != nil || a != "admin@example.org" {
		t.Fatalf("address with name: %q %v", a, err)
	}
	for _, bad := range []string{"", "kein-at", "a@example.org\r\nBcc: b@example.org"} {
		if _, err := ParseAddress(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	list, err := ParseRecipients("a@example.org; B@example.org,\nb@example.org")
	if err != nil || len(list) != 2 {
		t.Fatalf("recipients: %v %v", list, err)
	}
	if !strings.HasSuffix(NewMessageID("x@example.org"), "@example.org>") {
		t.Fatal("message id without the domain of the sender")
	}
}

func TestSMTPDelivery(t *testing.T) {
	srv, err := smtptest.New(false)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.Set(func(o *smtptest.Options) { o.User, o.Password = "mailer", "secret" })
	cfg := SMTPConfig{Host: srv.Host, Port: srv.Port, Security: SecurityStartTLS, User: "mailer", Password: "secret", RootCAs: srv.Roots}
	ctx := context.Background()
	if err := CheckSMTP(ctx, cfg); err != nil {
		t.Fatalf("check: %v", err)
	}
	if n := len(srv.Messages()); n != 0 {
		t.Fatalf("a check sent %d messages", n)
	}
	m := testMessage("admin@example.org")
	if err := SendSMTP(ctx, cfg, m); err != nil {
		t.Fatalf("send: %v", err)
	}
	got := srv.Messages()
	if len(got) != 1 || !got[0].TLS || got[0].User != "mailer" || got[0].From != "lighthouse@example.org" {
		t.Fatalf("delivered: %+v", got)
	}
	h := got[0].Header
	from, _ := mail.ParseAddress(h.Get("From"))
	if from == nil || from.Name != "Lighthouse Test" || h.Get("Auto-Submitted") != "auto-generated" || !strings.Contains(h.Get("Reply-To"), "help@example.org") ||
		h.Get("Message-Id") != m.MessageID || got[0].Subject != "Prüfung mit Leerzeichen" || got[0].Body != "Zeile eins\nÄnderung zwei\n" {
		t.Fatalf("header or body wrong: %v subject %q body %q", h, got[0].Subject, got[0].Body)
	}

	// Failures name what went wrong.
	cases := []struct {
		name   string
		change func(*smtptest.Options)
		cfg    SMTPConfig
		key    string
	}{
		{"wrong password", nil, SMTPConfig{Host: srv.Host, Port: srv.Port, Security: SecurityStartTLS, User: "mailer", Password: "wrong", RootCAs: srv.Roots}, "mail_errors.auth_failed"},
		{"no STARTTLS", func(o *smtptest.Options) { o.NoStartTLS = true }, cfg, "mail_errors.no_starttls"},
		{"unknown certificate", nil, SMTPConfig{Host: srv.Host, Port: srv.Port, Security: SecurityStartTLS, User: "mailer", Password: "secret"}, "mail_errors.certificate"},
		{"password without encryption", nil, SMTPConfig{Host: srv.Host, Port: srv.Port, Security: SecurityNone, User: "mailer", Password: "secret"}, "mail_errors.auth_needs_tls"},
		{"nobody there", nil, SMTPConfig{Host: "127.0.0.1", Port: 1, Security: SecurityStartTLS, RootCAs: srv.Roots}, "mail_errors.unreachable"},
	}
	for _, c := range cases {
		srv.Set(func(o *smtptest.Options) { o.NoStartTLS = false })
		if c.change != nil {
			srv.Set(c.change)
		}
		if err := CheckSMTP(ctx, c.cfg); keyOf(err) != c.key {
			t.Fatalf("%s: got %v, want %s", c.name, err, c.key)
		}
	}
	srv.Set(func(o *smtptest.Options) { o.NoStartTLS, o.RejectRcpt = false, "nobody@example.org" })
	err = SendSMTP(ctx, cfg, testMessage("nobody@example.org"))
	if keyOf(err) != "mail_errors.recipient_rejected" {
		t.Fatalf("rejected recipient: %v", err)
	}
}

func TestSMTPImplicitTLSAndXOAUTH2(t *testing.T) {
	srv, err := smtptest.New(true)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.Set(func(o *smtptest.Options) { o.User, o.OAuthToken = "person@example.org", "access-1" })
	cfg := SMTPConfig{Host: srv.Host, Port: srv.Port, Security: SecurityTLS, User: "person@example.org", OAuthToken: "access-1", RootCAs: srv.Roots}
	if err := SendSMTP(context.Background(), cfg, testMessage("admin@example.org")); err != nil {
		t.Fatalf("XOAUTH2 over TLS: %v", err)
	}
	if got := srv.Messages(); len(got) != 1 || !got[0].TLS || got[0].User != "person@example.org" {
		t.Fatalf("delivered: %+v", got)
	}
	cfg.OAuthToken = "stale"
	if err := CheckSMTP(context.Background(), cfg); keyOf(err) != "mail_errors.auth_failed" {
		t.Fatalf("stale token: %v", err)
	}
}

// fakeMicrosoft stands in for the sign-in of Microsoft and for Microsoft Graph.
type fakeMicrosoft struct {
	mu        sync.Mutex
	srv       *httptest.Server
	secret    string
	tokens    int
	refreshes int
	sent      []string // decoded MIME messages
	paths     []string
	rejectAs  int
	expired   map[string]bool
	refresh   string // the valid refresh token of the connected account
	verifier  string
}

const tenant = "11111111-2222-3333-4444-555555555555"

func newFakeMicrosoft(t *testing.T) *fakeMicrosoft {
	f := &fakeMicrosoft{secret: "s3cret-value", expired: map[string]bool{}, refresh: "refresh-1"}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			r.ParseForm()
			if r.Form.Get("client_secret") != f.secret {
				w.WriteHeader(401)
				io.WriteString(w, `{"error":"invalid_client","error_description":"AADSTS7000215: Invalid client secret provided. Trace ID: abc"}`)
				return
			}
			switch r.Form.Get("grant_type") {
			case "client_credentials":
				if !strings.HasPrefix(r.URL.Path, "/"+tenant+"/") {
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"invalid_request","error_description":"AADSTS90002: Tenant 'x' not found. Trace ID: abc"}`)
					return
				}
				f.tokens++
				json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": "app-" + string(rune('0'+f.tokens))})
			case "authorization_code":
				if r.Form.Get("code") != "code-1" || r.Form.Get("code_verifier") != f.verifier || r.Form.Get("redirect_uri") != "https://lh.example.org/mail/oauth/callback" {
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"invalid_grant","error_description":"AADSTS70008: bad code"}`)
					return
				}
				claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"person@example.org"}`))
				json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": "user-1", "refresh_token": f.refresh, "id_token": "x." + claims + ".y"})
			case "refresh_token":
				if r.Form.Get("refresh_token") != f.refresh {
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"invalid_grant","error_description":"AADSTS700082: The refresh token has expired."}`)
					return
				}
				f.refreshes++
				f.refresh = "refresh-" + string(rune('1'+f.refreshes))
				json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": "user-2", "refresh_token": f.refresh})
			}
		case strings.HasSuffix(r.URL.Path, "/sendMail"):
			f.paths = append(f.paths, r.URL.EscapedPath())
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if token == "" || f.expired[token] {
				w.WriteHeader(401)
				io.WriteString(w, `{"error":{"code":"InvalidAuthenticationToken","message":"Lifetime validation failed, the token is expired."}}`)
				return
			}
			if f.rejectAs != 0 {
				w.WriteHeader(f.rejectAs)
				io.WriteString(w, `{"error":{"code":"ErrorAccessDenied","message":"Access is denied."}}`)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			decoded, err := base64.StdEncoding.DecodeString(string(raw))
			if r.Header.Get("Content-Type") != "text/plain" || err != nil {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":{"code":"ErrorMimeContentInvalid","message":"bad"}}`)
				return
			}
			f.sent = append(f.sent, string(decoded))
			w.WriteHeader(202)
		case r.URL.Path == "/v1.0/me":
			json.NewEncoder(w).Encode(map[string]any{"mail": "person@example.org", "userPrincipalName": "person@example.org"})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestMicrosoftApplication(t *testing.T) {
	f := newFakeMicrosoft(t)
	ms := Microsoft{LoginURL: f.srv.URL, GraphURL: f.srv.URL}
	app := AppConfig{Tenant: tenant, ClientID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", Secret: f.secret}
	ctx := context.Background()
	m := testMessage("admin@example.org")
	if err := ms.SendAsApp(ctx, app, m); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := ms.SendAsApp(ctx, app, m); err != nil {
		t.Fatalf("second send: %v", err)
	}
	f.mu.Lock()
	if f.tokens != 1 || len(f.sent) != 2 || f.paths[0] != "/v1.0/users/lighthouse@example.org/sendMail" {
		t.Fatalf("token reuse or path: tokens=%d sent=%d paths=%v", f.tokens, len(f.sent), f.paths)
	}
	parsed, err := mail.ReadMessage(strings.NewReader(f.sent[0]))
	f.mu.Unlock()
	if err != nil || parsed.Header.Get("Auto-Submitted") != "auto-generated" || !strings.Contains(parsed.Header.Get("From"), "Lighthouse Test") {
		t.Fatalf("MIME header: %v %v", parsed, err)
	}
	// An expired token is replaced once.
	f.mu.Lock()
	f.expired["app-1"] = true
	f.mu.Unlock()
	if err := ms.SendAsApp(ctx, app, m); err != nil {
		t.Fatalf("send after the token expired: %v", err)
	}
	f.mu.Lock()
	f.rejectAs = 403
	f.mu.Unlock()
	if err := ms.SendAsApp(ctx, app, m); keyOf(err) != "mail_errors.ms_app_forbidden" {
		t.Fatalf("forbidden mailbox: %v", err)
	}
	bad := app
	bad.Secret = "wrong-secret"
	if _, err := ms.AppToken(bad); keyOf(err) != "mail_errors.ms_client_rejected" || !strings.Contains(err.Error(), "AADSTS7000215") || strings.Contains(err.Error(), "Trace ID") {
		t.Fatalf("wrong secret: %v", err)
	}
	other := app
	other.Tenant = "99999999-2222-3333-4444-555555555555"
	if _, err := ms.AppToken(other); keyOf(err) != "mail_errors.ms_tenant_unknown" {
		t.Fatalf("unknown tenant: %v", err)
	}
	if _, err := ms.AppToken(AppConfig{Tenant: "kein mandant"}); keyOf(err) != "mail_errors.incomplete" {
		t.Fatalf("incomplete: %v", err)
	}
}

func TestMicrosoftAccount(t *testing.T) {
	f := newFakeMicrosoft(t)
	ms := Microsoft{LoginURL: f.srv.URL, GraphURL: f.srv.URL}
	acc := AccountConfig{Kind: AccountWork, ClientID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", Secret: f.secret, RedirectURL: "https://lh.example.org/mail/oauth/callback", Transport: TransportGraph}
	verifier := oauth2.GenerateVerifier()
	f.verifier = verifier
	u, err := url.Parse(ms.AuthURL(acc, "state-1", verifier))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Path != "/organizations/oauth2/v2.0/authorize" || q.Get("state") != "state-1" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" ||
		!strings.Contains(q.Get("scope"), "Mail.Send") || !strings.Contains(q.Get("scope"), "offline_access") {
		t.Fatalf("sign-in address: %s", u)
	}
	smtpScopes := strings.Join(AccountConfig{Transport: TransportSMTP}.Scopes(), " ")
	if !strings.Contains(smtpScopes, "https://outlook.office.com/SMTP.Send") || !strings.Contains(smtpScopes, "email") {
		t.Fatalf("SMTP scopes: %s", smtpScopes)
	}
	ctx := context.Background()
	if _, err := ms.Exchange(ctx, acc, "code-1", "other-verifier"); err == nil {
		t.Fatal("a wrong verifier was accepted")
	}
	tok, err := ms.Exchange(ctx, acc, "code-1", verifier)
	if err != nil || tok.RefreshToken != "refresh-1" || AddressFromIDToken(tok) != "person@example.org" {
		t.Fatalf("exchange: %+v %v", tok, err)
	}
	if me, err := ms.Me(ctx, tok.AccessToken); err != nil || me != "person@example.org" {
		t.Fatalf("me: %q %v", me, err)
	}
	next, err := ms.Refresh(ctx, acc, "refresh-1")
	if err != nil || next.RefreshToken != "refresh-2" {
		t.Fatalf("refresh: %+v %v", next, err)
	}
	if err := ms.SendAsAccount(ctx, next.AccessToken, testMessage("admin@example.org")); err != nil {
		t.Fatalf("send as account: %v", err)
	}
	if f.paths[len(f.paths)-1] != "/v1.0/me/sendMail" {
		t.Fatalf("path: %v", f.paths)
	}
	if _, err := ms.Refresh(ctx, acc, "refresh-1"); keyOf(err) != "mail_errors.ms_connection_expired" {
		t.Fatalf("used refresh token: %v", err)
	}
}

func TestTemporaryFailures(t *testing.T) {
	if Temporary(Fail("mail_errors.invalid_sender", nil)) || !Temporary(Fail("mail_errors.unreachable", nil)) {
		t.Fatal("classification of failures")
	}
}
