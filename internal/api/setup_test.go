package api_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"lighthouse/internal/api"
	"lighthouse/internal/app"
	"lighthouse/internal/config"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

// harnessAt starts an instance with the given data and key directories.
func harnessAt(t *testing.T, dataDir, keyDir string) *harness {
	t.Helper()
	return harnessWith(t, &config.Config{DataDir: dataDir, KeyDir: keyDir, AllowInsecure: true})
}

func harnessWith(t *testing.T, cfg *config.Config) *harness {
	t.Helper()
	dataDir, keyDir := cfg.DataDir, cfg.KeyDir
	st, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ring, err := keys.LoadOrCreate(keyDir)
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.New(cfg, st, ring, slog.New(slog.NewTextHandler(io.Discard, nil)), "test")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(a))
	jar, _ := cookiejar.New(nil)
	h := &harness{t: t, app: a, srv: srv, client: &http.Client{Jar: jar}}
	t.Cleanup(func() {
		srv.Close()
		st.Close()
	})
	return h
}

type setupState struct {
	Initialized   bool `json:"initialized"`
	SetupRecovery bool `json:"setup_recovery"`
}

func TestSetupRunsOnlyOnceUnderConcurrency(t *testing.T) {
	dir := t.TempDir()
	h := harnessAt(t, dir, filepath.Join(dir, "keys"))
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			status, _ := h.call("POST", "/api/setup", map[string]string{"base_url": h.srv.URL, "username": "admin" + string(rune('a'+i)), "password": "a-long-test-password"}, nil)
			if status == 200 {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("exactly one setup must succeed, got %d", ok)
	}
	users, _ := h.app.Store.CountUsers("local")
	if users != 1 {
		t.Fatalf("exactly one local account expected, got %d", users)
	}
}

func TestSetupWithKnownKeyDirectoryNeedsRecoveryKey(t *testing.T) {
	keyDir := filepath.Join(t.TempDir(), "keys")
	first := harnessAt(t, t.TempDir(), keyDir)
	var res struct {
		RecoveryKey string `json:"recovery_key"`
	}
	first.must("POST", "/api/setup", map[string]string{"base_url": first.srv.URL, "username": "admin", "password": "a-long-test-password"}, &res)
	if res.RecoveryKey == "" {
		t.Fatal("first setup must return a recovery key")
	}
	if _, err := os.Stat(filepath.Join(keyDir, "installed")); err != nil {
		t.Fatalf("setup must mark the key directory: %v", err)
	}

	// Same key directory, empty database: the setup is locked behind the recovery key.
	second := harnessAt(t, t.TempDir(), keyDir)
	var st setupState
	second.must("GET", "/api/state", nil, &st)
	if st.Initialized || !st.SetupRecovery {
		t.Fatalf("empty database with known keys must ask for the recovery key: %+v", st)
	}
	body := map[string]string{"base_url": second.srv.URL, "username": "evil", "password": "a-long-test-password"}
	if status, code := second.call("POST", "/api/setup", body, nil); status != 403 || code != "RECOVERY_REQUIRED" {
		t.Fatalf("setup without recovery key must be refused, got %d %s", status, code)
	}
	other, _, _ := keys.NewRecoveryKey()
	body["recovery_key"] = other
	if status, code := second.call("POST", "/api/setup", body, nil); status != 403 || code != "RECOVERY_REQUIRED" {
		t.Fatalf("setup with a foreign recovery key must be refused, got %d %s", status, code)
	}
	if n, _ := second.app.Store.CountUsers("local"); n != 0 {
		t.Fatal("a refused setup must not create an account")
	}
	body["username"] = "admin"
	body["recovery_key"] = "  " + res.RecoveryKey + "\n"
	var again struct {
		RecoveryKey string `json:"recovery_key"`
	}
	second.must("POST", "/api/setup", body, &again)
	if again.RecoveryKey != "" {
		t.Fatal("a setup with the old recovery key keeps it and returns no new one")
	}
	if got, want := second.app.Store.Setting("recovery_public", ""), first.app.Store.Setting("recovery_public", ""); got != want {
		t.Fatal("the recovery key of the installation must stay the same")
	}
}

func TestInstallationMarkerIsWrittenForExistingInstances(t *testing.T) {
	dir := t.TempDir()
	keyDir := filepath.Join(dir, "keys")
	h := harnessAt(t, dir, keyDir)
	h.must("POST", "/api/setup", map[string]string{"base_url": h.srv.URL, "username": "admin", "password": "a-long-test-password"}, nil)
	// An installation from before the marker: the file is missing.
	if err := os.Remove(filepath.Join(keyDir, "installed")); err != nil {
		t.Fatal(err)
	}
	h.app.Store.Close()
	again := harnessAt(t, dir, keyDir)
	if _, err := os.Stat(filepath.Join(keyDir, "installed")); err != nil {
		t.Fatalf("the start must write the marker for a set up instance: %v", err)
	}
	var st setupState
	again.must("GET", "/api/state", nil, &st)
	if !st.Initialized || st.SetupRecovery {
		t.Fatalf("a set up instance reports no setup: %+v", st)
	}
}

func TestLoginLogRecordsSignInEvents(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "log", "login.log")
	h := harnessWith(t, &config.Config{DataDir: dir, KeyDir: filepath.Join(dir, "keys"), AllowInsecure: true, LoginLog: logFile})
	h.setupAndLogin()
	h.call("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong-password-123"}, nil)
	h.call("POST", "/api/login", map[string]string{"username": "nobody\nfake line", "password": "wrong-password-123"}, nil)
	h.must("POST", "/api/login", map[string]string{"username": "admin", "password": "a-long-test-password"}, nil)
	raw, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("three sign-in events expected, got %q", raw)
	}
	for i, want := range []string{" auth_failed ip=127.0.0.1 user=\"admin\" reason=invalid_credentials scope=login", " auth_failed ip=127.0.0.1 user=\"nobody\\nfake line\" reason=invalid_credentials scope=login", " auth_success ip=127.0.0.1 user=\"admin\" method=password"} {
		if !strings.HasSuffix(lines[i], want) {
			t.Fatalf("line %d: %q does not end with %q", i, lines[i], want)
		}
	}
}

func TestLoginLogRecordsRateLimit(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "login.log")
	h := harnessWith(t, &config.Config{DataDir: dir, KeyDir: filepath.Join(dir, "keys"), AllowInsecure: true, LoginLog: logFile})
	h.setupAndLogin()
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		status, _ := h.call("POST", "/api/login", map[string]string{"username": "admin", "password": "wrong-password-123"}, nil)
		limited = status == 429
	}
	raw, _ := os.ReadFile(logFile)
	if !limited || !strings.Contains(string(raw), `user="admin" reason=rate_limited scope=login`) {
		t.Fatalf("a refused attempt of the limiter must be logged (limited=%v): %s", limited, raw)
	}
}
