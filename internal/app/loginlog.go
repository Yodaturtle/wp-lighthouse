package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Reasons and scopes of failed sign-ins in the login log.
const (
	AuthInvalidCredentials  = "invalid_credentials"
	AuthInvalidSecondFactor = "invalid_second_factor"
	AuthInvalidPasskey      = "invalid_passkey"
	AuthRateLimited         = "rate_limited"
	AuthAccountDisabled     = "account_disabled"
	AuthNoAccess            = "no_access"
	AuthProviderFailed      = "provider_failed"
	AuthInvalidRecoveryKey  = "invalid_recovery_key"
	AuthInvalidToken        = "invalid_token"

	ScopeLogin    = "login"
	ScopeStepUp   = "stepup"
	ScopeSetup    = "setup"
	ScopeCoupling = "coupling"
)

// loginLog appends sign-in events to a file, one line each, for tools such as fail2ban:
//
//	2026-01-01T12:00:00+01:00 auth_failed ip=203.0.113.5 user="admin" reason=invalid_credentials scope=login
//	2026-01-01T12:00:05+01:00 auth_success ip=203.0.113.5 user="admin" method=password
//
// The file is opened for every line, so it may be rotated or truncated from outside at any time.
type loginLog struct {
	path string
	mu   sync.Mutex
	now  func() time.Time
	fail func(error)
}

func (l *loginLog) write(event, ip, user, tail string) {
	if ip == "" {
		ip = "-"
	}
	// %q escapes quotes and line breaks, so a user name cannot forge a line of its own.
	line := fmt.Sprintf("%s %s ip=%s user=%q %s\n", l.now().Format(time.RFC3339), event, ip, user, tail)
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		l.fail(err)
		return
	}
	if _, err := f.WriteString(line); err != nil {
		l.fail(err)
	}
	f.Close()
}

// AuthSuccess records a successful sign-in; method is password, passkey or oidc.
func (a *App) AuthSuccess(ip, user, method string) {
	if a.loginLog != nil {
		a.loginLog.write("auth_success", ip, user, "method="+method)
	}
}

// AuthFailed records a refused sign-in or confirmation with one of the Auth* reasons.
func (a *App) AuthFailed(ip, user, reason, scope string) {
	if a.loginLog != nil {
		a.loginLog.write("auth_failed", ip, user, "reason="+reason+" scope="+scope)
	}
}

// startLoginLog opens the login log when a file is configured.
func (a *App) startLoginLog() error {
	if a.Cfg.LoginLog == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(a.Cfg.LoginLog), 0o750); err != nil {
		return fmt.Errorf("login log directory: %w", err)
	}
	f, err := os.OpenFile(a.Cfg.LoginLog, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o640)
	if err != nil {
		return fmt.Errorf("login log %s is not writable: %w", a.Cfg.LoginLog, err)
	}
	f.Close()
	a.loginLog = &loginLog{path: a.Cfg.LoginLog, now: a.Clock, fail: func(err error) { a.Log.Error("login log not written", "err", err) }}
	a.Log.Info("login log enabled", "file", a.Cfg.LoginLog)
	return nil
}
