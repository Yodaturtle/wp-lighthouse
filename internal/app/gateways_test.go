package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lighthouse/internal/gateway"
	"lighthouse/internal/lang"
)

// A site that refuses the direct way is reached through the gateway on an automatic route.
func TestRouteTransport(t *testing.T) {
	var seen []string
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.Host+" "+string(b))
		w.Write([]byte("ok"))
	}))
	defer site.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := gateway.NewHandlerLocal("token-token-token-token-token-token", []string{".invalid"}, "t", log, true)
	// The gateway reaches every address, the test site stands in for all of them.
	h.Client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, site.Listener.Addr().String())
	}
	relays := 0
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/relay" {
			relays++
		}
		h.ServeHTTP(w, r)
	}))
	defer gw.Close()
	client := &gateway.Client{Name: "Partner", URL: gw.URL, Token: h.Token, HTTP: http.DefaultClient}
	a := &App{Log: log}
	a.routes.builtAt = time.Now().Add(time.Hour) // the table below stays as it is
	a.routes.hosts = map[string]hostRoute{"refused.invalid": {"auto", client}, "always.invalid": {"gw", client}}
	tr := newRouteTransport(a, http.DefaultTransport)
	hc := &http.Client{Transport: tr}

	// Automatic: the direct way fails before anything reaches the site, so the gateway takes it.
	resp, err := hc.Post("http://refused.invalid/wp-json/lighthouse/v1/command", "application/json", strings.NewReader(`{"cmd":"report"}`))
	if err != nil || resp.StatusCode != 200 || relays != 1 || len(seen) != 1 || seen[0] != `POST refused.invalid {"cmd":"report"}` {
		t.Fatalf("automatic route: %v %v relays=%d seen=%v", resp, err, relays, seen)
	}
	if !a.preferGateway("refused.invalid") {
		t.Fatal("the gateway is not preferred after a refusal")
	}
	hc.Get("http://refused.invalid/")
	if relays != 2 {
		t.Fatalf("second request did not take the gateway right away: %d", relays)
	}
	// Always through the gateway.
	if resp, err := hc.Get("http://always.invalid/"); err != nil || resp.StatusCode != 200 || relays != 3 {
		t.Fatalf("gateway route: %v %v %d", resp, err, relays)
	}
	// A gateway that refuses the token is named as the problem, not the site.
	client.Token = "falsch"
	_, err = hc.Get("http://always.invalid/")
	if err == nil || refusedOnTheWay(err) || !gatewayRefused(err) {
		t.Fatalf("refused token: %v", err)
	}
	if got := lang.Render(transportReason(err)); !strings.Contains(got, "Gateway „Partner“") || !strings.Contains(got, "Token") {
		t.Fatalf("message: %q", got)
	}
}
