package api_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/auth"
	"lighthouse/internal/auth/oidctest"
)

func TestSignOutAtProviderAndDirectRedirect(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	p := oidctest.New()
	defer p.Close()
	p.Secret = "s"
	h.must("PUT", "/api/settings/oidc", map[string]any{"issuer": p.URL, "client_id": "Lighthouse", "client_secret": "s", "auto_redirect": true}, nil)
	h.must("POST", "/api/settings/oidc/active", map[string]any{"active": true}, nil)
	var state map[string]any
	h.must("GET", "/api/state", nil, &state)
	if state["oidc_auto"] != true {
		t.Fatalf("direct redirect not announced: %v", state)
	}

	user, err := h.app.Store.UpsertOIDCUser("anna", "anna", "", "")
	if err != nil {
		t.Fatal(err)
	}
	token := h.injectSession(user.ID, auth.Grants{}, time.Now().Unix(), map[string]string{"idt": "id-token-anna"})
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/logout", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", h.srv.URL)
	for _, c := range h.client.Jar.Cookies(mustURL(h.srv.URL)) {
		req.AddCookie(&http.Cookie{Name: c.Name, Value: token})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		LogoutURL string `json:"logout_url"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	u, err := url.Parse(out.LogoutURL)
	if resp.StatusCode != 200 || err != nil || !strings.HasPrefix(out.LogoutURL, p.URL+"/logout") {
		t.Fatalf("no sign-out at the provider: %d %q", resp.StatusCode, out.LogoutURL)
	}
	q := u.Query()
	if q.Get("id_token_hint") != "id-token-anna" || q.Get("client_id") != "Lighthouse" || !strings.HasSuffix(q.Get("post_logout_redirect_uri"), "/logged-out") {
		t.Fatalf("sign-out parameters wrong: %v", q)
	}
	if h.sessionWorks(token) {
		t.Fatal("session survived the sign-out")
	}
	// A local account just ends its session.
	var local map[string]any
	h.must("POST", "/api/logout", map[string]any{}, &local)
	if local["logout_url"] != nil {
		t.Fatalf("local account sent to the provider: %v", local)
	}
}

func mustURL(raw string) *url.URL {
	u, _ := url.Parse(raw)
	return u
}
