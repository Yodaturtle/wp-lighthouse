package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"lighthouse/internal/lang"
	"regexp"
	"strings"
	"time"

	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// RecoveryMinConnector is the first connector version that keeps a recovery key.
const RecoveryMinConnector = "0.33.0"

// RecoveryCommand delivers the hash of a new recovery key to a site.
const RecoveryCommand = "recovery.set"

var notBase32 = regexp.MustCompile(`[^A-Z2-7]`)

// normalizeRecoveryKey keeps the characters that count: upper case Base32 without grouping.
func normalizeRecoveryKey(key string) string {
	return notBase32.ReplaceAllString(strings.ToUpper(key), "")
}

// recoveryHash is what the site stores and compares, computed the same way there.
func recoveryHash(normalized string) string {
	sum := sha256.Sum256([]byte("lhc-recovery|" + normalized))
	return hex.EncodeToString(sum[:])
}

// recoveryFingerprint names a key without revealing it, so that site and Lighthouse can tell
// whether they hold the same one.
func recoveryFingerprint(normalized string) string {
	sum := sha256.Sum256([]byte("lhc-recovery-id|" + normalized))
	return hex.EncodeToString(sum[:])[:12]
}

// newRecoveryKey returns 256 random bits as Base32 in groups of four.
func newRecoveryKey() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system random source is unavailable; nothing sensible can continue
	}
	raw := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
	var groups []string
	for i := 0; i < len(raw); i += 4 {
		groups = append(groups, raw[i:min(i+4, len(raw))])
	}
	return strings.Join(groups, "-")
}

// RecoveryInfo is what the views show about the recovery key of a site; never the key itself.
type RecoveryInfo struct {
	Supported bool   `json:"supported"`
	Present   bool   `json:"present"`
	ID        string `json:"id,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
	CreatedBy string `json:"created_by,omitempty"`
	// OnSite: the site reported the same key; false while the new key is on its way.
	OnSite bool   `json:"on_site"`
	UsedAt int64  `json:"used_at,omitempty"`
	UsedBy string `json:"used_by,omitempty"`
}

// recoveryApplies reports whether this instance keeps a recovery key for the site: its own site,
// where it is the primary instance, with a connector that knows the key.
func recoveryApplies(site store.Site) bool {
	return site.RemoteID == 0 && site.Status == "paired" && SiteRole(site) != "secondary" &&
		repo.CompareVersions(site.ConnectorVersion, RecoveryMinConnector) >= 0
}

// RecoveryInfoOf describes the recovery key of a site for the views.
func (a *App) RecoveryInfoOf(site store.Site, reported *RecoveryReport) RecoveryInfo {
	info := RecoveryInfo{Supported: recoveryApplies(site)}
	k, ok := a.Store.RecoveryKey(site.ID)
	if !ok {
		return info
	}
	info.Present, info.ID, info.CreatedAt, info.CreatedBy = true, formatRecoveryID(k.Fingerprint), k.CreatedAt, k.CreatedBy
	info.UsedAt, info.UsedBy = k.UsedAt, k.UsedBy
	info.OnSite = reported != nil && reported.Fingerprint == k.Fingerprint
	return info
}

func formatRecoveryID(fp string) string {
	fp = strings.ToUpper(fp)
	if len(fp) != 12 {
		return fp
	}
	return fp[0:4] + "-" + fp[4:8] + "-" + fp[8:12]
}

// RecoveryReport is what a site reports about its recovery key (connector 0.33).
type RecoveryReport struct {
	Fingerprint string `json:"fp"`
	SetAt       int64  `json:"set_at"`
	UsedAt      int64  `json:"used_at"`
	UsedBy      string `json:"used_by"`
}

// RotateRecoveryKey creates a new recovery key for a site and sends its hash there. A site that
// is not reached right away gets it with the next contact.
func (a *App) RotateRecoveryKey(site store.Site, actor, ip string) (RecoveryInfo, error) {
	if !recoveryApplies(site) {
		return RecoveryInfo{}, InvalidP("errors.recovery_unsupported", lang.Params{"min": RecoveryMinConnector})
	}
	if err := a.createRecoveryKey(site, actor); err != nil {
		return RecoveryInfo{}, err
	}
	a.Store.Audit(actor, ip, "site.recovery_rotate", site.Name, "@auditlog.recovery_rotate")
	a.deliverRecoveryKey(site, actor, true)
	return a.RecoveryInfoOf(site, nil), nil
}

func (a *App) createRecoveryKey(site store.Site, actor string) error {
	key := newRecoveryKey()
	enc, err := a.Keys.Encrypt(key)
	if err != nil {
		return err
	}
	return a.Store.SaveRecoveryKey(site.ID, enc, recoveryFingerprint(normalizeRecoveryKey(key)), actor)
}

// RevealRecoveryKey returns the recovery key of a site and notes that it was shown.
func (a *App) RevealRecoveryKey(site store.Site, actor, ip string) (string, RecoveryInfo, error) {
	k, ok := a.Store.RecoveryKey(site.ID)
	if !ok {
		return "", RecoveryInfo{}, Invalid("errors.recovery_missing")
	}
	key, err := a.Keys.Decrypt(k.Secret)
	if err != nil {
		return "", RecoveryInfo{}, err
	}
	a.Store.Audit(actor, ip, "site.recovery_show", site.Name, "@auditlog.recovery_show")
	return key, a.RecoveryInfoOf(site, nil), nil
}

// recoveryRetry is how long a failed delivery waits before the next report tries again.
const recoveryRetry = 5 * time.Minute

// recoveryPayload is the hash and fingerprint of the current key as the site stores them.
func (a *App) recoveryPayload(siteID string) (map[string]any, bool) {
	k, ok := a.Store.RecoveryKey(siteID)
	if !ok {
		return nil, false
	}
	key, err := a.Keys.Decrypt(k.Secret)
	if err != nil {
		a.Log.Warn("recovery key unreadable", "site", siteID, "err", err)
		return nil, false
	}
	return map[string]any{"hash": recoveryHash(normalizeRecoveryKey(key)), "fp": k.Fingerprint}, true
}

// deliverRecoveryKey sends the hash of the current key to the site in the background. A site
// that is not reached gets it with the answer to its next report or with the next attempt.
func (a *App) deliverRecoveryKey(site store.Site, actor string, force bool) {
	payload, ok := a.recoveryPayload(site.ID)
	if !ok {
		return
	}
	now := time.Now()
	if last, busy := a.recoverySent.Load(site.ID); busy && !force && now.Sub(last.(time.Time)) < recoveryRetry {
		return
	}
	a.recoverySent.Store(site.ID, now)
	a.workers.Add(1)
	go func() {
		defer a.workers.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
		defer cancel()
		if _, err := a.SendCommand(ctx, site, RecoveryCommand, payload, actor, 60*time.Second); err != nil {
			a.Log.Info("recovery key not delivered yet", "site", site.Name, "err", err)
			return
		}
		a.recoverySent.Delete(site.ID)
		if fresh, err := a.Store.Site(site.ID); err == nil && fresh.Mode != "pull" {
			ctx2, cancel2 := context.WithTimeout(context.Background(), 70*time.Second)
			defer cancel2()
			a.RefreshSite(ctx2, fresh, actor)
		}
	}()
}

// RecoveryForAnswer returns the key to put into the answer to a report of the site when the
// site holds another one; the answer is signed like every message of Lighthouse.
func (a *App) RecoveryForAnswer(site store.Site, rep *RecoveryReport) map[string]any {
	if !recoveryApplies(site) {
		return nil
	}
	k, ok := a.Store.RecoveryKey(site.ID)
	if !ok || (rep != nil && rep.Fingerprint == k.Fingerprint) {
		return nil
	}
	payload, _ := a.recoveryPayload(site.ID)
	return payload
}

// syncRecovery runs with every report: it creates the first key of a site, sends the current
// key when the site holds another one and notes when the key was used on the site.
func (a *App) syncRecovery(site store.Site, rep *RecoveryReport) {
	if !recoveryApplies(site) {
		return
	}
	k, ok := a.Store.RecoveryKey(site.ID)
	if !ok {
		if err := a.createRecoveryKey(site, "Lighthouse"); err != nil {
			a.Log.Warn("recovery key not created", "site", site.Name, "err", err)
			return
		}
		k, _ = a.Store.RecoveryKey(site.ID)
	}
	if rep == nil || rep.Fingerprint != k.Fingerprint {
		a.deliverRecoveryKey(site, "Lighthouse", false)
		return
	}
	if rep.UsedAt > k.UsedAt && rep.UsedAt <= time.Now().Add(time.Hour).Unix() {
		by := reportText(rep.UsedBy, 60)
		a.Store.MarkRecoveryUsed(site.ID, rep.UsedAt, by)
		a.Store.Audit("Lighthouse", "", "site.recovery_used", site.Name, lang.Ref("auditlog.recovery_used", lang.Params{"user": by}))
	}
}
