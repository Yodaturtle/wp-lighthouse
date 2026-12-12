package api_test

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"testing"
	"time"
)

type recoveryView struct {
	Recovery struct {
		Supported bool   `json:"supported"`
		Present   bool   `json:"present"`
		ID        string `json:"id"`
		OnSite    bool   `json:"on_site"`
		UsedAt    int64  `json:"used_at"`
		UsedBy    string `json:"used_by"`
		CreatedBy string `json:"created_by"`
	} `json:"recovery"`
}

func (h *harness) recovery(id string) recoveryView {
	var v recoveryView
	h.must("GET", "/api/sites/"+id, nil, &v)
	return v
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

func TestRecoveryKey(t *testing.T) {
	h := newHarness(t)
	h.setupAndLogin()

	// A connector before 0.33 has no recovery key; nothing is created or sent.
	old := newFakeSite(t)
	oldID := h.addSite(old, "Alt", 1, "stable")
	if v := h.recovery(oldID); v.Recovery.Supported || v.Recovery.Present || old.recoverySets != 0 {
		t.Fatalf("old connector: %+v", v)
	}
	if status, code := h.call("POST", "/api/sites/"+oldID+"/recovery-key", map[string]any{}, nil); status != 400 || code != "INVALID" {
		t.Fatalf("rotating on an old connector: %d %s", status, code)
	}

	// With the first report Lighthouse creates the key and sends its hash to the site.
	f := newFakeSite(t)
	f.connector = "0.33.0"
	id := h.addSite(f, "Neu", 1, "stable")
	waitFor(t, "key on the site", func() bool { return h.recovery(id).Recovery.OnSite })
	v := h.recovery(id)
	if !v.Recovery.Present || v.Recovery.CreatedBy != "Lighthouse" || !regexp.MustCompile(`^[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}$`).MatchString(v.Recovery.ID) {
		t.Fatalf("after the first report: %+v", v)
	}
	// The key is shown to administrators, the site only knows its hash; showing is logged.
	var shown struct {
		Key string `json:"key"`
	}
	h.must("POST", "/api/sites/"+id+"/recovery-key/show", map[string]any{}, &shown)
	normalized := regexp.MustCompile(`[^A-Z2-7]`).ReplaceAllString(shown.Key, "")
	sum := sha256.Sum256([]byte("lhc-recovery|" + normalized))
	if len(normalized) != 52 || f.recovery["hash"] != hex.EncodeToString(sum[:]) || strings.Contains(h.app.Store.Setting("x", ""), shown.Key) {
		t.Fatalf("key %q does not match the hash on the site %v", shown.Key, f.recovery["hash"])
	}
	if raw, ok := h.app.Store.RecoveryKey(id); !ok || strings.Contains(raw.Secret, normalized) || !strings.HasPrefix(raw.Secret, "v1:") {
		t.Fatalf("key not stored encrypted: %+v", raw)
	}
	// A report with the same key sends nothing again.
	sets := f.recoverySets
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	time.Sleep(200 * time.Millisecond)
	if f.recoverySets != sets {
		t.Fatalf("same key sent again: %d", f.recoverySets)
	}

	// Used on the site: Lighthouse notes it with the next report and logs it once.
	f.mu.Lock()
	f.recovery["used_at"], f.recovery["used_by"] = time.Now().Unix(), "chef"
	f.mu.Unlock()
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if v := h.recovery(id); v.Recovery.UsedAt == 0 || v.Recovery.UsedBy != "chef" {
		t.Fatalf("use not noted: %+v", v)
	}
	_, audit := h.get("/api/audit")
	if strings.Count(audit, "site.recovery_used") != 1 || !strings.Contains(audit, "site.recovery_show") {
		t.Fatalf("audit: %s", audit)
	}

	// A new key replaces the old one on the site and forgets its use.
	before := f.recovery["hash"]
	h.must("POST", "/api/sites/"+id+"/recovery-key", map[string]any{}, nil)
	waitFor(t, "new key on the site", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.recovery["hash"] != before
	})
	waitFor(t, "new key reported", func() bool { return h.recovery(id).Recovery.OnSite })
	if v := h.recovery(id); v.Recovery.UsedAt != 0 || v.Recovery.ID == "" {
		t.Fatalf("after rotating: %+v", v)
	}
	if _, audit := h.get("/api/audit"); !strings.Contains(audit, "site.recovery_rotate") {
		t.Fatalf("rotation not logged")
	}

	// Only administrators see or change the key; a secondary instance has none.
	f.role = "secondary"
	h.must("POST", "/api/sites/"+id+"/refresh", map[string]any{}, nil)
	if status, _ := h.call("POST", "/api/sites/"+id+"/recovery-key", map[string]any{}, nil); status != 400 {
		t.Fatalf("secondary instance rotated: %d", status)
	}
}
