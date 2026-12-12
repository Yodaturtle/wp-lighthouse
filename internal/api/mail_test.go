package api_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/mail/smtptest"
	"lighthouse/internal/store"
)

type mailView struct {
	Status      string `json:"status"`
	Mode        string `json:"mode"`
	Method      string `json:"method"`
	HasPassword bool   `json:"has_password"`
	Password    string `json:"password"`
	Connection  struct {
		Address string `json:"address"`
		Expired bool   `json:"expired"`
	} `json:"connection"`
	CallbackURL string `json:"callback_url"`
}

type mailResult struct {
	Mail  mailView `json:"mail"`
	Error string   `json:"error"`
	Check struct {
		OK    bool `json:"ok"`
		Steps []struct {
			Key   string `json:"key"`
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		} `json:"steps"`
	} `json:"check"`
}

func (h *harness) mailSettings() mailView {
	h.t.Helper()
	var s struct {
		Mail mailView `json:"mail"`
	}
	h.must("GET", "/api/settings", nil, &s)
	return s.Mail
}

func (h *harness) mailLog(status string) []store.MailEntry {
	h.t.Helper()
	var out []store.MailEntry
	h.must("GET", "/api/mail/log?status="+status, nil, &out)
	return out
}

func (h *harness) noticeKeys() []string {
	h.t.Helper()
	var s struct {
		Notices []app.Notice `json:"notices"`
	}
	h.must("GET", "/api/session", nil, &s)
	var keys []string
	for _, n := range s.Notices {
		keys = append(keys, n.Key)
	}
	return keys
}

// waitLog waits until an entry of the mail log has the wanted status.
func (h *harness) waitLog(id int64, status string) store.MailEntry {
	h.t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		e, err := h.app.Store.MailEntryByID(id)
		if err == nil && e.Status == status {
			return e
		}
		if time.Now().After(end) {
			h.t.Fatalf("mail %d did not become %s: %+v", id, status, e)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMailModesLogAndQueue(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	if v := h.mailSettings(); v.Status != "unset" || v.Mode != "off" {
		t.Fatalf("fresh installation: %+v", v)
	}
	srv, _ := smtptest.New(false)
	defer srv.Close()
	srv.Set(func(o *smtptest.Options) { o.User, o.Password = "mailer", "mail-secret" })
	h.app.MailRoots = srv.Roots

	// Saving is not activating: incomplete settings are stored, nothing is checked.
	h.must("PUT", "/api/settings/mail", map[string]any{"method": "smtp", "host": srv.Host, "port": srv.Port, "security": "starttls"}, nil)
	if v := h.mailSettings(); v.Status != "saved" || v.Mode != "off" {
		t.Fatalf("saved settings: %+v", v)
	}
	for _, bad := range []map[string]any{
		{"from": "a@example.org\r\nBcc: b@example.org"}, {"from": "kein-absender"}, {"security": "ssl"}, {"port": 70000},
		{"user": "mailer", "security": "none"}, {"method": "fax"}, {"secret_expires": "morgen"}, {"log_days": -1}, {"log_days": 4000},
	} {
		if status, _ := h.call("PUT", "/api/settings/mail", bad, nil); status != 400 {
			t.Fatalf("accepted %v: %d", bad, status)
		}
	}
	// Live needs a working connection: with a wrong password the sign-in fails.
	h.must("PUT", "/api/settings/mail", map[string]any{"from": "lighthouse@example.org", "from_name": "Lighthouse Test", "user": "mailer", "password": "wrong"}, nil)
	var res mailResult
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "live"}, &res)
	if res.Mail.Mode != "off" || res.Check.OK || res.Error != "mail_settings.check_failed_not_live" {
		t.Fatalf("live without a working connection: %+v", res)
	}
	h.must("PUT", "/api/settings/mail", map[string]any{"password": "mail-secret"}, nil)
	if v := h.mailSettings(); !v.HasPassword || v.Password != "" {
		t.Fatalf("password stored or shown: %+v", v)
	}
	if stored := h.app.Store.Setting("smtp_password", ""); stored == "" || strings.Contains(stored, "mail-secret") {
		t.Fatalf("password not encrypted: %q", stored)
	}
	h.must("POST", "/api/settings/mail/check", map[string]any{}, &res)
	if !res.Check.OK || len(res.Check.Steps) != 2 || len(srv.Messages()) != 0 {
		t.Fatalf("check: %+v, %d messages", res.Check, len(srv.Messages()))
	}
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "live"}, &res)
	if res.Mail.Mode != "live" || res.Mail.Status != "live" {
		t.Fatalf("live: %+v", res.Mail)
	}

	// Each recipient gets a message of their own.
	h.app.Mail(app.MailContext{Trigger: "notify.test", Actor: "Lighthouse", Ref: "site-1"}, []string{"a@example.org", "b@example.org"}, "Hinweis", "Text")
	msgs := srv.Wait(2, 5*time.Second)
	if len(msgs) != 2 || len(msgs[0].To) != 1 || len(msgs[1].To) != 1 || msgs[0].To[0] == msgs[1].To[0] {
		t.Fatalf("one message per recipient: %+v", msgs)
	}
	sent := h.mailLog("sent")
	if len(sent) != 2 || sent[0].Trigger != "notify.test" || sent[0].Ref != "site-1" || sent[0].FromName != "Lighthouse Test" || sent[0].MessageID == "" || sent[0].Attempts != 1 {
		t.Fatalf("log of sent mail: %+v", sent)
	}

	// Simulation runs everything except the transport.
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "simulation"}, nil)
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"a@example.org"}, "Simuliert", "Text")
	time.Sleep(200 * time.Millisecond)
	if n := len(srv.Messages()); n != 2 {
		t.Fatalf("simulation sent mail: %d", n)
	}
	if sim := h.mailLog("simulated"); len(sim) != 1 || sim[0].Subject != "[Test] Simuliert" {
		t.Fatalf("simulated entry: %+v", sim)
	}
	if keys := strings.Join(h.noticeKeys(), ","); !strings.Contains(keys, "notices.mail_simulation") {
		t.Fatalf("no notice about the simulation: %s", keys)
	}
	// The test mail is always real.
	h.must("POST", "/api/settings/mail/test", map[string]any{"to": "probe@example.org"}, nil)
	if msgs = srv.Messages(); len(msgs) != 3 || msgs[2].To[0] != "probe@example.org" || !strings.Contains(msgs[2].Body, "Ausgelöst von: admin") {
		t.Fatalf("test mail in simulation: %+v", msgs)
	}
	if status, _ := h.call("POST", "/api/settings/mail/test", map[string]any{"to": "kein-empfaenger"}, nil); status != 400 {
		t.Fatalf("test mail to an invalid address: %d", status)
	}
	// Off: logged as not sent.
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "off"}, nil)
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"a@example.org"}, "Aus", "Text")
	if off := h.mailLog("not_sent"); len(off) != 1 || off[0].Mode != "off" {
		t.Fatalf("entry while off: %+v", off)
	}

	// A temporary failure is retried; the content is kept only while the message waits.
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "live"}, nil)
	srv.Set(func(o *smtptest.Options) { o.Password = "changed" })
	now := time.Now()
	h.app.SetClock(func() time.Time { return now })
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"a@example.org"}, "Später", "Text")
	waiting := h.mailLog("waiting")
	if len(waiting) != 1 {
		t.Fatalf("queued: %+v", waiting)
	}
	id := waiting[0].ID
	e := waitAttempts(t, h, id, 1)
	if e.Status != "waiting" || !strings.HasPrefix(e.Response, "mail_errors.auth_failed") {
		t.Fatalf("after the first attempt: %+v", e)
	}
	srv.Set(func(o *smtptest.Options) { o.Password = "mail-secret" })
	now = now.Add(2 * time.Minute)
	h.app.WakeMail()
	if e = h.waitLog(id, "sent"); e.Attempts != 2 {
		t.Fatalf("after the retry: %+v", e)
	}
	if due, _ := h.app.Store.DueMails(now.Add(time.Hour).Unix(), 10); len(due) != 0 {
		t.Fatalf("the content stayed queued: %+v", due)
	}
	// After the last retry the message counts as failed.
	srv.Set(func(o *smtptest.Options) { o.Password = "changed" })
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"a@example.org"}, "Nie", "Text")
	id = h.mailLog("waiting")[0].ID
	for i := 1; i <= 4; i++ {
		waitAttempts(t, h, id, i)
		now = now.Add(31 * time.Minute)
		h.app.WakeMail()
	}
	if e = h.waitLog(id, "failed"); e.Attempts != 4 {
		t.Fatalf("final failure: %+v", e)
	}
	if len(h.auditActions("mail.failed")) != 1 {
		t.Fatal("final failure not in the action log")
	}

	// Changed connection data of a live delivery are checked at once.
	h.must("PUT", "/api/settings/mail", map[string]any{"password": "still-wrong"}, &res)
	if res.Check.OK || len(res.Check.Steps) == 0 || res.Mail.Status != "live_error" {
		t.Fatalf("check after changing live settings: %+v", res)
	}
	// Only system administrators see and change the mail delivery.
	g1 := int64(1)
	op := h.asOIDCUser("manager", auth.ComputeGrants(auth.Names("ops"), []store.RoleMapping{{ClaimValue: "ops", Right: "manage", GroupID: &g1}}))
	for _, path := range []string{"/api/mail/log"} {
		if status, _ := op.call("GET", path, nil, nil); status != 403 {
			t.Fatalf("%s for a manager: %d", path, status)
		}
	}
	if status, _ := op.call("POST", "/api/settings/mail/mode", map[string]any{"mode": "off"}, nil); status != 403 {
		t.Fatalf("mode for a manager: %d", status)
	}
}

func waitAttempts(t *testing.T, h *harness, id int64, n int) store.MailEntry {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for {
		e, _ := h.app.Store.MailEntryByID(id)
		if e.Attempts >= n {
			return e
		}
		if time.Now().After(end) {
			t.Fatalf("mail %d: %d attempts, want %d", id, e.Attempts, n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMailMigrationKeepsDeliveryRunning(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	srv, _ := smtptest.New(false)
	defer srv.Close()
	h.app.MailRoots = srv.Roots
	// Settings as an earlier version stored them: no operating mode yet.
	for k, v := range map[string]string{"mail_method": "smtp", "smtp_host": srv.Host, "smtp_port": itoa(int64(srv.Port)), "smtp_security": "starttls",
		"mail_from": "lighthouse@example.org", "mail_to": "admin@example.org", "mail_mode": "", "mail_from_name": ""} {
		h.app.Store.SetSetting(k, v)
	}
	h.app.MigrateMailForTest()
	if v := h.mailSettings(); v.Mode != "live" || v.Status != "live" {
		t.Fatalf("migrated delivery: %+v", v)
	}
	if h.app.Store.Setting("mail_from_name", "") == "" {
		t.Fatal("no sender name after the migration")
	}
}

// fakeMS stands in for Microsoft: sign-in, Graph and the account of a person.
type fakeMS struct {
	mu       sync.Mutex
	srv      *httptest.Server
	secret   string
	refresh  string
	sent     []string
	callback string
}

func newFakeMS(t *testing.T, callback string) *fakeMS {
	f := &fakeMS{secret: "secret-1", refresh: "refresh-1", callback: callback}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/oauth2/v2.0/token"):
			r.ParseForm()
			if r.Form.Get("client_secret") != f.secret {
				w.WriteHeader(401)
				io.WriteString(w, `{"error":"invalid_client","error_description":"AADSTS7000215: Invalid client secret provided."}`)
				return
			}
			switch r.Form.Get("grant_type") {
			case "client_credentials":
				io.WriteString(w, `{"token_type":"Bearer","expires_in":3600,"access_token":"app-token"}`)
			case "authorization_code":
				if r.Form.Get("code") != "code-1" || r.Form.Get("code_verifier") == "" || r.Form.Get("redirect_uri") != f.callback {
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"invalid_grant","error_description":"bad code"}`)
					return
				}
				claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"person@example.org"}`))
				json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": "user-token", "refresh_token": f.refresh, "id_token": "x." + claims + ".y"})
			case "refresh_token":
				if r.Form.Get("refresh_token") != f.refresh {
					w.WriteHeader(400)
					io.WriteString(w, `{"error":"invalid_grant","error_description":"AADSTS700082: expired"}`)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": "user-token"})
			}
		case strings.HasSuffix(r.URL.Path, "/sendMail"):
			raw, _ := io.ReadAll(r.Body)
			mime, _ := base64.StdEncoding.DecodeString(string(raw))
			f.sent = append(f.sent, r.URL.Path+"\n"+r.Header.Get("Authorization")+"\n"+string(mime))
			w.WriteHeader(202)
		case r.URL.Path == "/v1.0/me":
			io.WriteString(w, `{"mail":"person@example.org"}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMS) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

func TestMailThroughMicrosoft(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	ms := newFakeMS(t, h.srv.URL+"/mail/oauth/callback")
	h.app.GraphLoginURL, h.app.GraphURL = ms.srv.URL, ms.srv.URL
	h.must("PUT", "/api/settings/notify", map[string]any{"to": "admin@example.org"}, nil)

	// Microsoft 365 as an application.
	h.must("PUT", "/api/settings/mail", map[string]any{"method": "m365", "tenant": "11111111-2222-3333-4444-555555555555", "client_id": "AAAAAAAA-bbbb-cccc-dddd-eeeeeeeeeeee",
		"client_secret": "wrong", "from": "lighthouse@example.org", "object_id": "99999999-2222-3333-4444-555555555555", "secret_expires": time.Now().AddDate(0, 0, 10).Format("2006-01-02")}, nil)
	var res mailResult
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "live"}, &res)
	if res.Mail.Mode != "off" || res.Check.Steps[len(res.Check.Steps)-1].Error != "mail_errors.ms_client_rejected" {
		t.Fatalf("wrong secret: %+v", res)
	}
	h.must("PUT", "/api/settings/mail", map[string]any{"client_secret": "secret-1"}, nil)
	h.must("POST", "/api/settings/mail/mode", map[string]any{"mode": "live"}, &res)
	if res.Mail.Mode != "live" {
		t.Fatalf("live through Microsoft 365: %+v", res)
	}
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"admin@example.org"}, "Graph", "Text")
	waitCount(t, ms, 1)
	if !strings.HasPrefix(ms.sent[0], "/v1.0/users/lighthouse@example.org/sendMail\nBearer app-token") || !strings.Contains(ms.sent[0], "Auto-Submitted: auto-generated") {
		t.Fatalf("sent through Graph: %q", ms.sent[0])
	}
	if keys := strings.Join(h.noticeKeys(), ","); !strings.Contains(keys, "notices.secret_expires") {
		t.Fatalf("no warning about the expiring secret: %s", keys)
	}

	// A connected Microsoft account, first through Graph.
	h.must("PUT", "/api/settings/mail", map[string]any{"method": "account", "account_kind": "organizations", "account_client_id": "CCCCCCCC-bbbb-cccc-dddd-eeeeeeeeeeee",
		"account_secret": "secret-1", "account_transport": "graph"}, &res)
	if res.Check.OK || res.Mail.Status != "live_error" {
		t.Fatalf("live without a connected account must fail its check: %+v", res)
	}
	var started struct {
		URL string `json:"url"`
	}
	h.must("POST", "/api/settings/mail/connect", map[string]any{}, &started)
	u, _ := url.Parse(started.URL)
	if u.Query().Get("code_challenge") == "" || u.Query().Get("redirect_uri") != h.srv.URL+"/mail/oauth/callback" || !strings.HasPrefix(started.URL, ms.srv.URL+"/organizations/") {
		t.Fatalf("sign-in address: %s", started.URL)
	}
	state := u.Query().Get("state")
	noFollow := &http.Client{Jar: h.client.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	callback := func(q string) string {
		resp, err := noFollow.Get(h.srv.URL + "/mail/oauth/callback?" + q)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.Header.Get("Location")
	}
	if loc := callback("state=other&code=code-1"); !strings.HasSuffix(loc, "mail_connect=failed") {
		t.Fatalf("foreign state: %s", loc)
	}
	if loc := callback("state=" + url.QueryEscape(state) + "&code=code-1"); !strings.HasSuffix(loc, "mail_connect=ok") {
		t.Fatalf("callback: %s", loc)
	}
	if loc := callback("state=" + url.QueryEscape(state) + "&code=code-1"); !strings.HasSuffix(loc, "mail_connect=failed") {
		t.Fatalf("a state is used once: %s", loc)
	}
	if v := h.mailSettings(); v.Connection.Address != "person@example.org" || v.Connection.Expired {
		t.Fatalf("connection: %+v", v)
	}
	if stored := h.app.Store.Setting("msa_refresh", ""); stored == "" || strings.Contains(stored, "refresh-1") {
		t.Fatalf("refresh token not encrypted: %q", stored)
	}
	h.must("POST", "/api/settings/mail/check", map[string]any{}, &res)
	if !res.Check.OK || len(res.Check.Steps) != 4 {
		t.Fatalf("check of the account: %+v", res.Check)
	}
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"admin@example.org"}, "Konto", "Text")
	waitCount(t, ms, 2)
	if !strings.HasPrefix(ms.sent[1], "/v1.0/me/sendMail\nBearer user-token") || !strings.Contains(ms.sent[1], "person@example.org") {
		t.Fatalf("sent as the account: %q", ms.sent[1])
	}

	// Through SMTP with XOAUTH2; the server name may carry a port.
	srv, _ := smtptest.New(false)
	defer srv.Close()
	srv.Set(func(o *smtptest.Options) { o.User, o.OAuthToken = "person@example.org", "user-token" })
	h.app.MailRoots = srv.Roots
	h.must("PUT", "/api/settings/mail", map[string]any{"account_transport": "smtp", "account_smtp_host": "127.0.0.1:" + itoa(int64(srv.Port))}, &res)
	if v := h.mailSettings(); v.Connection.Address != "" {
		t.Fatal("changing the transport must end the connection")
	}
	h.must("POST", "/api/settings/mail/connect", map[string]any{}, &started)
	u, _ = url.Parse(started.URL)
	if !strings.Contains(u.Query().Get("scope"), "SMTP.Send") {
		t.Fatalf("scopes for SMTP: %s", u.Query().Get("scope"))
	}
	callback("state=" + url.QueryEscape(u.Query().Get("state")) + "&code=code-1")
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"admin@example.org"}, "XOAUTH2", "Text")
	if msgs := srv.Wait(1, 5*time.Second); len(msgs) != 1 || msgs[0].User != "person@example.org" {
		t.Fatalf("sent through SMTP with XOAUTH2: %+v", msgs)
	}

	// An expired connection is shown and stops the delivery.
	ms.mu.Lock()
	ms.refresh = "revoked"
	ms.mu.Unlock()
	h.app.Mail(app.MailContext{Trigger: "notify.test"}, []string{"admin@example.org"}, "Abgelaufen", "Text")
	failed := h.waitLog(h.mailLog("")[0].ID, "failed")
	if !strings.HasPrefix(failed.Response, "mail_errors.ms_connection_expired") {
		t.Fatalf("expired connection: %+v", failed)
	}
	if v := h.mailSettings(); !v.Connection.Expired {
		t.Fatal("connection not marked as expired")
	}
	if keys := strings.Join(h.noticeKeys(), ","); !strings.Contains(keys, "notices.mail_connection_expired") {
		t.Fatalf("no notice about the expired connection: %s", keys)
	}
	h.must("POST", "/api/settings/mail/disconnect", map[string]any{}, nil)
	if v := h.mailSettings(); v.Connection.Address != "" {
		t.Fatal("disconnect left the account")
	}
}

func waitCount(t *testing.T, f *fakeMS, n int) {
	t.Helper()
	end := time.Now().Add(5 * time.Second)
	for f.count() < n {
		if time.Now().After(end) {
			t.Fatalf("%d messages at Microsoft, want %d", f.count(), n)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
