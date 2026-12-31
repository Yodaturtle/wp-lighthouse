package api_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"lighthouse/internal/gateway"
)

func TestGateways(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	f := newFakeSite(t)
	id := h.addSite(f, "Alpha", 1, "stable")

	// The gateway container gets its token after the gateway was created in Lighthouse.
	var mu sync.Mutex
	var handler *gateway.Handler
	relays := 0
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hd := handler
		if r.URL.Path == "/relay" {
			relays++
		}
		mu.Unlock()
		if hd == nil {
			http.Error(w, "not ready", http.StatusServiceUnavailable)
			return
		}
		hd.ServeHTTP(w, r)
	}))
	defer gw.Close()
	var created struct {
		Gateway struct {
			ID string `json:"id"`
		} `json:"gateway"`
		Token string `json:"token"`
	}
	if status, _ := h.call("POST", "/api/gateways", map[string]any{"name": "Partner", "url": "http://gateway.example.org"}, nil); status != 400 {
		t.Fatalf("http outside the own network accepted: %d", status)
	}
	h.must("POST", "/api/gateways", map[string]any{"name": "Partner", "url": gw.URL}, &created)
	if len(created.Token) < 40 || created.Gateway.ID == "" {
		t.Fatalf("created: %+v", created)
	}
	mu.Lock()
	handler = gateway.NewHandlerLocal(created.Token, nil, "test-gw", slog.New(slog.NewTextHandler(io.Discard, nil)), true)
	mu.Unlock()
	var checked struct {
		Gateway struct {
			Version    string `json:"version"`
			CheckError string `json:"check_error"`
		} `json:"gateway"`
	}
	h.must("POST", "/api/gateways/"+created.Gateway.ID+"/check", map[string]any{}, &checked)
	if checked.Gateway.Version != "test-gw" || checked.Gateway.CheckError != "" {
		t.Fatalf("check: %+v", checked)
	}

	// A site set to the gateway is reached through it, commands and checks alike.
	if status, _ := h.call("PUT", "/api/sites/"+id+"/route", map[string]any{"route": "über:alles"}, nil); status != 400 {
		t.Fatalf("unknown route accepted: %d", status)
	}
	h.must("PUT", "/api/sites/"+id+"/route", map[string]any{"route": "gw:" + created.Gateway.ID}, nil)

	// The gateway takes the list of Lighthouse: the hosts of its sites, without anything in its container.
	type allowView struct {
		AllowState string   `json:"allow_state"`
		Missing    []string `json:"missing"`
		Suggest    string   `json:"suggest"`
		Hosts      []string `json:"hosts"`
		Extra      []string `json:"extra"`
	}
	var gws struct {
		Gateways []allowView `json:"gateways"`
	}
	h.must("POST", "/api/gateways/"+created.Gateway.ID+"/check", map[string]any{}, nil)
	h.must("GET", "/api/gateways", nil, &gws)
	if len(gws.Gateways) != 1 || gws.Gateways[0].AllowState != "managed" || len(gws.Gateways[0].Missing) != 0 || !slices.Equal(gws.Gateways[0].Hosts, []string{"127.0.0.1"}) {
		t.Fatalf("list of Lighthouse: %+v", gws)
	}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	// After a restart the gateway knows nothing; the next request hands the list over again.
	replaceGateway := func(token string, allow []string) {
		mu.Lock()
		handler = gateway.NewHandlerLocal(token, allow, "test-gw", slog.New(slog.NewTextHandler(io.Discard, nil)), true)
		mu.Unlock()
	}
	replaceGateway(created.Token, nil)
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	// Further targets are checked and kept.
	if status, body := h.refusal("PUT", "/api/gateways/"+created.Gateway.ID, map[string]any{"name": "Partner", "url": gw.URL, "extra": []string{"https://x.example.org/"}}, nil); status != 400 || !strings.Contains(body, "x.example.org") {
		t.Fatalf("address with a path accepted: %d %s", status, body)
	}
	if status, _ := h.call("PUT", "/api/gateways/"+created.Gateway.ID, map[string]any{"name": "Partner", "url": gw.URL, "extra": []string{".org"}}, nil); status != 400 {
		t.Fatalf("a whole top-level domain accepted: %d", status)
	}
	h.must("PUT", "/api/gateways/"+created.Gateway.ID, map[string]any{"name": "Partner", "url": gw.URL, "extra": []string{"WWW.Example.org ", ".example.net", "www.example.org"}}, nil)
	h.must("GET", "/api/gateways", nil, &gws)
	if !slices.Equal(gws.Gateways[0].Extra, []string{".example.net", "www.example.org"}) {
		t.Fatalf("further targets: %+v", gws)
	}

	// The container may set a limit; what it leaves out is not reached, and Lighthouse says so.
	replaceGateway(created.Token, []string{".example.net", "www.example.org"})
	h.must("POST", "/api/gateways/"+created.Gateway.ID+"/check", map[string]any{}, nil)
	h.must("GET", "/api/gateways", nil, &gws)
	if gws.Gateways[0].AllowState != "limited" || !slices.Equal(gws.Gateways[0].Missing, []string{"127.0.0.1"}) || gws.Gateways[0].Suggest != ".example.net,www.example.org,127.0.0.1" {
		t.Fatalf("limit of the container: %+v", gws)
	}
	if status, _ := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil); status == 200 {
		t.Fatal("refreshed past the limit of the container")
	}
	if _, body := h.get("/api/sites/" + id); !strings.Contains(body, "LIGHTHOUSE_GATEWAY_ALLOW") {
		t.Fatalf("site error at the limit: %s", body)
	}
	var notes struct {
		Items []struct {
			Subject string `json:"subject"`
			Body    string `json:"body"`
		} `json:"items"`
	}
	h.must("GET", "/api/notifications", nil, &notes)
	if len(notes.Items) == 0 || notes.Items[0].Subject != "Gateway „Partner“: Seiten nicht freigegeben" || !strings.Contains(notes.Items[0].Body, "LIGHTHOUSE_GATEWAY_ALLOW=.example.net,www.example.org,127.0.0.1") {
		t.Fatalf("notification: %+v", notes.Items)
	}
	mu.Lock()
	handler = gateway.NewHandlerLocal(created.Token, []string{"127.0.0.1", ".example.net", "www.example.org"}, "test-gw", slog.New(slog.NewTextHandler(io.Discard, nil)), true)
	mu.Unlock()
	h.must("POST", "/api/gateways/"+created.Gateway.ID+"/check", map[string]any{}, nil)
	h.must("GET", "/api/gateways", nil, &gws)
	if gws.Gateways[0].AllowState != "limited" || len(gws.Gateways[0].Missing) != 0 {
		t.Fatalf("gateway with a list: %+v", gws)
	}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	mu.Lock()
	n := relays
	mu.Unlock()
	if n == 0 {
		t.Fatal("refresh did not go through the gateway")
	}
	var view struct {
		Route struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"route"`
	}
	h.must("GET", "/api/sites/"+id, nil, &view)
	if view.Route.Kind != "gw" || view.Route.Name != "Partner" {
		t.Fatalf("route in the view: %+v", view.Route)
	}

	// A new token stops the old one; the message names the gateway, not the site.
	h.must("POST", "/api/gateways/"+created.Gateway.ID+"/token", map[string]any{}, nil)
	status, _ := h.call("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	_, body := h.get("/api/sites/" + id)
	if status == 200 || !strings.Contains(body, "Gateway „Partner“") {
		t.Fatalf("refresh with a stale token: %d %s", status, body)
	}
	var shown struct {
		Token string `json:"token"`
	}
	h.must("POST", "/api/gateways/"+created.Gateway.ID+"/token/show", map[string]any{}, &shown)
	mu.Lock()
	handler = gateway.NewHandlerLocal(shown.Token, []string{"127.0.0.1"}, "test-gw", slog.New(slog.NewTextHandler(io.Discard, nil)), true)
	mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)

	// Removing the gateway sends the site the direct way again.
	h.must("DELETE", "/api/gateways/"+created.Gateway.ID, nil, nil)
	var after struct {
		Site struct {
			Route string `json:"route"`
		} `json:"site"`
	}
	h.must("GET", "/api/sites/"+id, nil, &after)
	if after.Site.Route != "" {
		t.Fatalf("route after removal: %q", after.Site.Route)
	}
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	_, audit := h.get("/api/audit")
	for _, want := range []string{"gateway.create", "site.route", "gateway.token_rotate", "gateway.token_show", "gateway.delete"} {
		if !strings.Contains(audit, want) {
			t.Fatalf("audit lacks %s", want)
		}
	}
}
