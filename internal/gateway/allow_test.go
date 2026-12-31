package gateway

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The gateway serves the list Lighthouse hands over, within the limit of its container.
func TestListOfLighthouse(t *testing.T) {
	h, c, site := setup(t, nil)
	get := func(c *Client) error {
		req, _ := http.NewRequest(http.MethodGet, site.URL+"/", nil)
		resp, err := c.RoundTrip(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	c.Allow = []string{"www.example.org"}
	if err := get(c); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("a host outside the list: %v", err)
	}
	c.Allow = []string{"127.0.0.1"}
	if err := get(c); err != nil {
		t.Fatalf("after the list changed: %v", err)
	}
	h.managed, h.managedRev = nil, "" // as after a restart
	if err := get(c); err != nil {
		t.Fatalf("after a restart: %v", err)
	}
	if out, err := c.CheckAllow(context.Background()); err != nil || !out.Managed || out.NoAllow || out.AllowRev != AllowRev(c.Allow) {
		t.Fatalf("check: %+v %v", out, err)
	}
	c.Allow = []string{}
	if err := get(c); err == nil {
		t.Fatal("a host taken off the list is still reached")
	}

	// The limit of the container stays, whatever Lighthouse asks for.
	_, c, site = setup(t, []string{".example.org"})
	c.Allow = []string{"127.0.0.1"}
	if err := get(c); err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("past the limit: %v", err)
	}

	// A list with something else in it is refused, and the held one stays.
	for _, bad := range []string{"*", ".org", "http://x.example.org", "x y", "a/b", "..example.org", strings.Repeat("a", 254)} {
		if ValidAllow(bad) || h.takeAllow(allowList{Allow: []string{"ok.example.org", bad}}).Error == "" {
			t.Errorf("%q accepted", bad)
		}
	}
	if h.managedRev != AllowRev([]string{}) {
		t.Fatal("a refused list replaced the held one")
	}
}

// Without a limit in the container, addresses of internal networks stay out of reach.
func TestInternalAddressesNeedTheContainer(t *testing.T) {
	for address, internal := range map[string]bool{"10.1.2.3": true, "192.168.1.1": true, "172.16.0.1": true, "100.64.0.9": true, "127.0.0.1": true, "169.254.169.254": true,
		"::1": true, "fd00::1": true, "::ffff:10.0.0.1": true, "64:ff9b::a00:1": true, "64:ff9b::808:808": false, "0.0.0.0": true, "8.8.8.8": false, "2606:4700::1111": false, "172.32.0.1": false} {
		if internalAddress(net.ParseIP(address)) != internal {
			t.Errorf("%s: internal should be %v", address, internal)
		}
	}
	gw := httptest.NewServer(NewHandler("geheimes-token-mit-genug-laenge", nil, "test", quiet()))
	t.Cleanup(gw.Close)
	c := &Client{Name: "GW", URL: gw.URL, Token: "geheimes-token-mit-genug-laenge", Allow: []string{"10.255.255.1"}}
	req, _ := http.NewRequest(http.MethodGet, "http://10.255.255.1/", nil)
	if _, err := c.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "internal address") {
		t.Fatalf("internal address: %v", err)
	}
}
