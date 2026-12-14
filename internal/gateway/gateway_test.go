package gateway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func setup(t *testing.T, allow []string) (*Handler, *Client, *httptest.Server) {
	t.Helper()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Seen-Method", r.Method)
		w.Header().Set("X-Seen-Agent", r.Header.Get("User-Agent"))
		if r.URL.Path == "/moved" {
			http.Redirect(w, r, "/elsewhere", http.StatusFound)
			return
		}
		w.WriteHeader(201)
		w.Write(append([]byte("echo:"), body...))
	}))
	t.Cleanup(site.Close)
	h := NewHandlerLocal("geheimes-token-mit-genug-laenge", allow, "test", quiet(), true)
	gw := httptest.NewServer(h)
	t.Cleanup(gw.Close)
	return h, &Client{Name: "GW", URL: gw.URL, Token: "geheimes-token-mit-genug-laenge"}, site
}

func TestRelay(t *testing.T) {
	_, c, site := setup(t, []string{"127.0.0.1"})
	if v, err := c.Check(context.Background()); err != nil || v != "test" {
		t.Fatalf("check: %q %v", v, err)
	}
	req, _ := http.NewRequest(http.MethodPost, site.URL+"/wp-json/lighthouse/v1/command", strings.NewReader("signed body"))
	req.Header.Set("User-Agent", "Lighthouse/test")
	resp, err := c.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 201 || string(body) != "echo:signed body" || resp.Header.Get("X-Seen-Method") != "POST" || resp.Header.Get("X-Seen-Agent") != "Lighthouse/test" {
		t.Fatalf("relayed: %d %q %v", resp.StatusCode, body, resp.Header)
	}
	// Redirects come back to Lighthouse, which decides about them.
	req, _ = http.NewRequest(http.MethodGet, site.URL+"/moved", nil)
	resp, err = c.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/elsewhere" {
		t.Fatalf("redirect: %v %v", resp, err)
	}
}

func TestRelayReportsUnreachableSitesLikeADirectRequest(t *testing.T) {
	_, c, _ := setup(t, []string{"127.0.0.1", ".invalid"})
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/", nil)
	_, err := c.RoundTrip(req)
	var op *net.OpError
	if !errors.Is(err, syscall.ECONNREFUSED) || !errors.As(err, &op) || op.Op != "dial" {
		t.Fatalf("refused site: %v", err)
	}
	req, _ = http.NewRequest(http.MethodGet, "http://unknown-host.invalid/", nil)
	_, err = c.RoundTrip(req)
	var dns *net.DNSError
	if !errors.As(err, &dns) {
		t.Fatalf("unknown host: %v", err)
	}
}

func TestGatewayRefusesWhatItMustNotRelay(t *testing.T) {
	h, c, site := setup(t, []string{".example.org"})
	req, _ := http.NewRequest(http.MethodGet, site.URL+"/", nil)
	_, err := c.RoundTrip(req)
	var ge *Error
	if !errors.As(err, &ge) || !strings.Contains(ge.Error(), "not allowed") {
		t.Fatalf("host outside the list relayed: %v", err)
	}
	if !h.allowed("www.example.org") || !h.allowed("example.org") || h.allowed("badexample.org") {
		t.Fatal("allow list wrong")
	}

	// Wrong token, old time and a repeated nonce are refused.
	wrong := *c
	wrong.Token = "falsch"
	if _, err := wrong.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "token refused") {
		t.Fatalf("wrong token: %v", err)
	}
	post := func(ts, nonce string) int {
		body := []byte("{}")
		r := httptest.NewRequest(http.MethodPost, "/check", bytes.NewReader(body))
		r.Header.Set(HeaderTime, ts)
		r.Header.Set(HeaderNonce, nonce)
		r.Header.Set(HeaderSignature, SignRequest(c.Token, ts, nonce, body))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	now := strconv.FormatInt(time.Now().Unix(), 10)
	if post(now, "0123456789abcdef0123") != 200 || post(now, "0123456789abcdef0123") != 403 {
		t.Fatal("replay accepted")
	}
	if post(strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10), "fedcba98765432100000") != 403 {
		t.Fatal("old envelope accepted")
	}
}

func TestClientRefusesForgedAnswers(t *testing.T) {
	forger := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(HeaderSignature, "00")
		w.Write([]byte(`{"status":200,"body":"Zm9y"}`))
	}))
	defer forger.Close()
	c := &Client{Name: "X", URL: forger.URL, Token: "t"}
	req, _ := http.NewRequest(http.MethodGet, "http://site.example/", nil)
	if _, err := c.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Fatalf("forged answer accepted: %v", err)
	}
}

// TestGatewayTellsVisitorsNothing: other paths answer 404 without a body, crawlers are turned away,
// and no answer may be cached or sniffed.
func TestGatewayTellsVisitorsNothing(t *testing.T) {
	_, client, _ := setup(t, []string{"127.0.0.1"})
	get := func(path string) (*http.Response, string) {
		resp, err := http.Get(client.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, string(body)
	}
	for _, path := range []string{"/", "/index.html", "/relay/../x", "/wp-login.php"} {
		resp, body := get(path)
		if resp.StatusCode != http.StatusNotFound || body != "" || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Robots-Tag") == "" {
			t.Fatalf("%s: %d %q %v", path, resp.StatusCode, body, resp.Header)
		}
	}
	if resp, body := get("/robots.txt"); resp.StatusCode != 200 || body != "User-agent: *\nDisallow: /\n" {
		t.Fatalf("robots.txt: %d %q", resp.StatusCode, body)
	}
	if resp, body := get("/healthz"); resp.StatusCode != 200 || body != "ok" || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("healthz: %d %q", resp.StatusCode, body)
	}
}

func TestGatewayNeverReachesItsOwnMachine(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	t.Cleanup(site.Close)
	gw := httptest.NewServer(NewHandler("geheimes-token-mit-genug-laenge", []string{"127.0.0.1", "localhost", "169.254.169.254", "::1"}, "test", quiet()))
	t.Cleanup(gw.Close)
	c := &Client{Name: "GW", URL: gw.URL, Token: "geheimes-token-mit-genug-laenge"}
	for _, target := range []string{site.URL + "/", "http://localhost:" + strings.TrimPrefix(site.URL, "http://127.0.0.1:") + "/", "http://169.254.169.254/latest/meta-data/", "http://[::1]:1/"} {
		req, _ := http.NewRequest(http.MethodGet, target, nil)
		if resp, err := c.RoundTrip(req); err == nil {
			resp.Body.Close()
			t.Fatalf("%s relayed: %d", target, resp.StatusCode)
		}
	}
}

// Without a list of allowed targets the gateway relays nothing and says so in the check.
func TestGatewayWithoutAllowListRelaysNothing(t *testing.T) {
	_, c, site := setup(t, nil)
	out, err := c.CheckAllow(context.Background())
	if err != nil || !out.NoAllow || len(out.Allow) != 0 {
		t.Fatalf("check: %+v %v", out, err)
	}
	req, _ := http.NewRequest(http.MethodGet, site.URL+"/", nil)
	if resp, err := c.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "no allow list") {
		if resp != nil {
			resp.Body.Close()
		}
		t.Fatalf("relayed without a list: %v", err)
	}
	_, c, _ = setup(t, []string{".example.org", "127.0.0.1"})
	if out, err := c.CheckAllow(context.Background()); err != nil || out.NoAllow || len(out.Allow) != 2 {
		t.Fatalf("check with a list: %+v %v", out, err)
	}
	if !Allows([]string{".example.org"}, "www.example.org") || Allows([]string{".example.org"}, "example.org.evil") || Allows(nil, "x") {
		t.Fatal("Allows")
	}
}
