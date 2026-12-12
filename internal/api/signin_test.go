package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"lighthouse/internal/config"
)

// signIn posts credentials as a visitor behind the trusted proxy with the given address and
// returns status, error code and the announced wait in seconds.
func signIn(t *testing.T, h *harness, ip, user, password string) (int, string, int) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"username": user, "password": password})
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/login", bytes.NewReader(raw))
	req.Header.Set("X-Forwarded-For", ip)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var e apiError
	json.Unmarshal(body, &e)
	wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return resp.StatusCode, e.Error.Code, wait
}

func TestSignInWaitGrowsPerAccountAndAddress(t *testing.T) {
	dir := t.TempDir()
	_, loopback, _ := net.ParseCIDR("127.0.0.1/32")
	h := harnessWith(t, &config.Config{DataDir: dir, KeyDir: filepath.Join(dir, "keys"), AllowInsecure: true, TrustedProxies: []*net.IPNet{loopback}})
	h.setupAndLogin()
	h.must("POST", "/api/users", map[string]any{"username": "second", "password": "another-long-password"}, nil)
	now := time.Now()
	h.app.SetClock(func() time.Time { return now })
	const good, bad = "a-long-test-password", "wrong-password-123"

	// Five failures are free, each answered as a wrong password.
	for i := 1; i <= 5; i++ {
		if status, code, _ := signIn(t, h, "203.0.113.5", "admin", bad); status != 401 || code != "LOGIN_FAILED" {
			t.Fatalf("failure %d: %d %s", i, status, code)
		}
	}
	// The sixth one starts the wait; from then on even the right password has to wait.
	if status, _, _ := signIn(t, h, "203.0.113.5", "admin", bad); status != 401 {
		t.Fatalf("sixth failure: %d", status)
	}
	status, code, wait := signIn(t, h, "203.0.113.5", "admin", good)
	if status != 429 || code != "RATE_LIMITED" || wait < 29 || wait > 31 {
		t.Fatalf("right password while waiting: %d %s, wait %d", status, code, wait)
	}
	// The account waits for every address. The address has more room: other people behind
	// the same connection still sign in.
	if status, _, _ := signIn(t, h, "198.51.100.7", "admin", good); status != 429 {
		t.Fatalf("the account from another address: %d", status)
	}
	if status, code, _ := signIn(t, h, "203.0.113.5", "second", "another-long-password"); status != 200 {
		t.Fatalf("another account from the same address: %d %s", status, code)
	}
	// Refused attempts do not prolong the wait. After it, a further failure doubles it.
	now = now.Add(31 * time.Second)
	if status, _, _ := signIn(t, h, "203.0.113.5", "admin", bad); status != 401 {
		t.Fatalf("failure after the first wait: %d", status)
	}
	if _, _, wait := signIn(t, h, "203.0.113.5", "admin", good); wait < 59 || wait > 61 {
		t.Fatalf("second wait: %d seconds", wait)
	}
	// The ceiling is a quarter of an hour.
	for i := 0; i < 10; i++ {
		now = now.Add(16 * time.Minute)
		signIn(t, h, "203.0.113.5", "admin", bad)
	}
	if _, _, wait := signIn(t, h, "203.0.113.5", "admin", good); wait < 899 || wait > 901 {
		t.Fatalf("wait at the ceiling: %d seconds", wait)
	}
	// A successful sign-in clears the account, not the address.
	now = now.Add(16 * time.Minute)
	if status, code, _ := signIn(t, h, "203.0.113.5", "admin", good); status != 200 {
		t.Fatalf("right password after the wait: %d %s", status, code)
	}
	if status, _, _ := signIn(t, h, "192.0.2.44", "admin", bad); status != 401 {
		t.Fatalf("first failure after a success: %d", status)
	}
	if status, _, _ := signIn(t, h, "192.0.2.44", "admin", good); status != 200 {
		t.Fatal("the account still waits after a success")
	}
	// The address has seen 17 failures by now; the sign-in above did not clear them. From
	// the 21st on it waits, whatever the account, while the account is free elsewhere.
	for i := 18; i <= 21; i++ {
		if status, _, _ := signIn(t, h, "203.0.113.5", "second", bad); status != 401 {
			t.Fatalf("failure %d from the address: %d", i, status)
		}
	}
	status, _, wait = signIn(t, h, "203.0.113.5", "second", "another-long-password")
	if status != 429 || wait < 29 || wait > 31 {
		t.Fatalf("the address after 21 failures: %d, wait %d", status, wait)
	}
	if status, _, _ := signIn(t, h, "203.0.113.5", "admin", good); status != 429 {
		t.Fatalf("another account from the waiting address: %d", status)
	}
	if status, code, _ := signIn(t, h, "198.51.100.7", "second", "another-long-password"); status != 200 {
		t.Fatalf("the account from another address: %d %s", status, code)
	}
	// Names that do not exist wait like real ones, so the answer does not tell them apart.
	for i := 0; i < 6; i++ {
		signIn(t, h, "192.0.2.80", "nobody", bad)
	}
	if status, _, _ := signIn(t, h, "192.0.2.81", "nobody", bad); status != 429 {
		t.Fatalf("unknown name after six failures: %d", status)
	}
}

func TestNoticeForProxyThatIsNotTrusted(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()
	notices := func() []string {
		var sess struct {
			Notices []struct {
				Key    string         `json:"key"`
				Params map[string]any `json:"params"`
			} `json:"notices"`
		}
		h.must("GET", "/api/session", nil, &sess)
		var out []string
		for _, n := range sess.Notices {
			if n.Key == "notices.proxy_untrusted" {
				out = append(out, n.Params["address"].(string))
			}
		}
		return out
	}
	if got := notices(); len(got) != 0 {
		t.Fatalf("notice without a proxy: %v", got)
	}
	// A forwarded address from a peer that is not trusted is not believed, but noted.
	if status, _, _ := signIn(t, h, "203.0.113.5", "admin", "wrong-password-123"); status != 401 {
		t.Fatalf("sign-in: %d", status)
	}
	if got := notices(); len(got) != 1 || got[0] != "127.0.0.1" {
		t.Fatalf("notice after a forwarded request: %v", got)
	}
	entries, _, _ := h.app.Store.AuditEntries("", 10, 0)
	if len(entries) == 0 || entries[0].IP != "127.0.0.1" {
		t.Fatalf("the forwarded address was believed: %+v", entries)
	}
}
