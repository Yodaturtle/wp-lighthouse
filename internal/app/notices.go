package app

import (
	"net"
	"sync"
	"time"
)

// Notice is a standing hint for administrators; Key names a text of the language pack.
type Notice struct {
	Key    string         `json:"key"`
	Kind   string         `json:"kind"` // warn or error
	Params map[string]any `json:"params,omitempty"`
}

// SecretExpiryWarning is how long before an entered expiry date the administrators are warned.
const SecretExpiryWarning = 30 * 24 * time.Hour

// Secrets with an optional expiry date: setting key of the date and name in the notices.
var expiringSecrets = []struct{ setting, name string }{
	{"oidc_secret_expires", "oidc"},
	{"mail_secret_expires", "mail"},
}

// ValidExpiry checks an expiry date in the form YYYY-MM-DD; empty means none.
func ValidExpiry(s string) bool {
	if s == "" {
		return true
	}
	_, err := time.Parse(time.DateOnly, s)
	return err == nil
}

// AdminNotices lists what administrators should take care of.
func (a *App) AdminNotices() []Notice {
	out := []Notice{}
	now := a.Clock()
	for _, s := range expiringSecrets {
		raw := a.Store.Setting(s.setting, "")
		day, err := time.ParseInLocation(time.DateOnly, raw, time.Local)
		if raw == "" || err != nil {
			continue
		}
		left := day.Sub(now)
		switch {
		case left <= 0:
			out = append(out, Notice{Key: "notices.secret_expired", Kind: "error", Params: map[string]any{"secret": s.name, "date": raw}})
		case left <= SecretExpiryWarning:
			out = append(out, Notice{Key: "notices.secret_expires", Kind: "warn", Params: map[string]any{"secret": s.name, "date": raw, "days": int(left.Hours()/24) + 1}})
		}
	}
	out = append(out, a.mailNotices()...)
	if address := a.proxy.recent(now); address != "" {
		out = append(out, Notice{Key: "notices.proxy_untrusted", Kind: "warn", Params: map[string]any{"address": address}})
	}
	return out
}

// proxySeen remembers the last reverse proxy that passed requests on without being trusted.
type proxySeen struct {
	mu      sync.Mutex
	address string
	at      time.Time
}

// recent returns the address when it was seen within the last day.
func (p *proxySeen) recent(now time.Time) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.address == "" || now.Sub(p.at) > 24*time.Hour {
		return ""
	}
	return p.address
}

// SawUntrustedProxy notes a request that carried a forwarded address but came from a peer that
// is not a trusted proxy. Only peers inside private networks count: there a reverse proxy sits
// in front, and every visitor shares its address until it is entered as trusted.
func (a *App) SawUntrustedProxy(peer net.IP) {
	if peer == nil || !(peer.IsPrivate() || peer.IsLoopback()) {
		return
	}
	a.proxy.mu.Lock()
	a.proxy.address, a.proxy.at = peer.String(), a.Clock()
	a.proxy.mu.Unlock()
}
