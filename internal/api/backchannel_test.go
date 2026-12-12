package api_test

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/auth/oidctest"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

func TestBackchannelLogout(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	secret, _ := h.app.Keys.Encrypt("client-secret")
	for k, v := range map[string]string{"oidc_enabled": "1", "oidc_issuer": p.URL, "oidc_client_id": "Lighthouse", "oidc_client_secret": secret} {
		h.app.Store.SetSetting(k, v)
	}
	session := func(subject, sid string) string {
		user, err := h.app.Store.UpsertOIDCUser(subject, subject, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return h.injectSession(user.ID, auth.Grants{}, time.Now().Unix(), map[string]string{"sid": sid})
	}
	alive := h.sessionWorks
	send := func(token string) int {
		resp, err := http.PostForm(h.srv.URL+"/auth/oidc/backchannel-logout", url.Values{"logout_token": {token}})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("answer may be cached")
		}
		return resp.StatusCode
	}
	logout := func(claims map[string]any) map[string]any {
		m := map[string]any{"iss": p.URL, "aud": "Lighthouse", "iat": time.Now().Unix(), "jti": keys.RandomToken(8),
			"events": map[string]any{auth.BackchannelLogoutEvent: map[string]any{}}}
		for k, v := range claims {
			m[k] = v
		}
		return m
	}

	a1, a2 := session("anna", "kc-1"), session("anna", "kc-2")
	b1 := session("bert", "kc-3")
	// Forged or malformed requests change nothing.
	if send("") != 400 || send("abc") != 400 || send(oidctest.SignWith(p.Key, logout(map[string]any{"sub": "anna", "aud": "Andere"}))) != 400 {
		t.Fatal("invalid logout token accepted")
	}
	if !alive(a1) || !alive(a2) || !alive(b1) {
		t.Fatal("a rejected logout ended sessions")
	}

	// A logout naming one provider session ends every session of that account, and only those.
	if code := send(p.Sign(logout(map[string]any{"sub": "anna", "sid": "kc-1"}))); code != 200 {
		t.Fatalf("valid logout: %d", code)
	}
	if alive(a1) || alive(a2) || !alive(b1) {
		t.Fatal("wrong sessions ended")
	}
	if status, _ := h.call("GET", "/api/session", nil, nil); status != 200 {
		t.Fatal("the local administrator was logged out")
	}
	// A token with only the provider session works too.
	if code := send(p.Sign(logout(map[string]any{"sid": "kc-3"}))); code != 200 || alive(b1) {
		t.Fatalf("logout by session id: %d", code)
	}
	var audit struct{ Entries []store.AuditEntry }
	h.must("GET", "/api/audit?q=logout.provider", nil, &audit)
	if len(audit.Entries) != 2 || audit.Entries[1].Target != "anna" {
		t.Fatalf("audit: %+v", audit.Entries)
	}

	// Without central sign-in the endpoint refuses.
	h.app.Store.SetSetting("oidc_enabled", "")
	if code := send(p.Sign(logout(map[string]any{"sub": "anna"}))); code != 400 {
		t.Fatalf("logout accepted although central sign-in is off: %d", code)
	}
}
