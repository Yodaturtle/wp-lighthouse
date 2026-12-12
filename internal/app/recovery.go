package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"lighthouse/internal/lang"
	"net/http"
	"time"

	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
)

// RekeyResult is the outcome of moving one site to the current instance key.
type RekeyResult struct {
	SiteID   string `json:"site_id"`
	SiteName string `json:"site_name"`
	OK       bool   `json:"ok"`
	Message  string `json:"message"`
}

// Rekey moves all paired sites to the current instance key. It is the emergency
// path after the key was lost or had to be replaced: the statements are signed
// with the recovery key, which is passed in for this one call and never stored.
// With rotate set, a fresh instance key is created first.
func (a *App) Rekey(ctx context.Context, recoverySeed string, rotate bool, actor string) ([]RekeyResult, error) {
	public, err := keys.PublicFromSeed(recoverySeed)
	if err != nil || public != a.Store.Setting("recovery_public", "") {
		return nil, Invalid("errors.recovery_key_wrong_instance")
	}
	if rotate {
		if err := a.Keys.Rotate(); err != nil {
			return nil, err
		}
		a.Store.Audit(actor, "", "keys.rotate", "", "@auditlog.keys_rotated")
	}

	// Packages carry a signature of the instance key, so they are signed again.
	versions, err := a.Store.AllVersions()
	if err != nil {
		return nil, err
	}
	for _, v := range versions {
		sig := a.Keys.Sign(protocol.Manifest(v.Kind, v.Slug, v.Version, v.SHA256, v.Size))
		if err := a.Store.SetVersionSignature(v.ID, sig); err != nil {
			return nil, err
		}
	}

	sites, err := a.Store.Sites()
	if err != nil {
		return nil, err
	}
	results := []RekeyResult{}
	type queued struct {
		index int
		cmd   *pullCmd
	}
	var waiting []queued
	for _, site := range sites {
		if site.SiteKey == "" || site.Endpoint == "" || site.RemoteID != 0 {
			continue
		}
		res := RekeyResult{SiteID: site.ID, SiteName: site.Name}
		// The counter only has to grow; the clock does that even after a database restore.
		now := time.Now()
		lifetime := protocol.CommandLifetime
		if site.Mode == "pull" {
			// The statement has to wait for the next poll; the connector accepts up to ten minutes.
			lifetime = rekeyPullLifetime
		}
		command := protocol.Command{
			V: protocol.Version, Instance: a.InstanceID(), Site: site.ID, Cmd: "rekey", Actor: actor,
			Args: map[string]any{"instance": a.InstanceID(), "instance_key": a.Keys.PublicKey(), "url": a.BaseURL(), "counter": now.Unix()},
			Iat:  now.Unix(), Exp: now.Add(lifetime).Unix(), Nonce: keys.RandomToken(16),
		}
		body, _ := json.Marshal(command)
		sig, err := keys.SignWith(recoverySeed, body)
		if err != nil {
			return nil, Invalid("errors.recovery_key_invalid")
		}
		if site.Mode == "pull" {
			pc := &pullCmd{cmd: "rekey", body: body, sig: sig, nonce: command.Nonce, expires: now.Add(lifetime), done: make(chan pullResult, 1)}
			a.pull.add(site.ID, pc)
			waiting = append(waiting, queued{len(results), pc})
			results = append(results, res)
			continue
		}
		res.OK, res.Message = a.sendRekey(ctx, site.Endpoint, site.SiteKey, site.ID, command.Nonce, body, sig)
		if res.OK {
			a.Store.SetSiteError(site.ID, "")
		}
		a.Store.Audit(actor, "", "keys.rekey", site.Name, res.Message)
		results = append(results, res)
	}
	// Sites in pull mode get a short grace period; afterwards the statement stays queued until it expires.
	deadline := time.After(a.PullWait)
	expired := false
	for _, q := range waiting {
		res := &results[q.index]
		var r pullResult
		got := false
		select {
		case r = <-q.cmd.done:
			got = true
		default:
			if !expired {
				select {
				case r = <-q.cmd.done:
					got = true
				case <-deadline:
					expired = true
				case <-ctx.Done():
					expired = true
				}
			}
		}
		switch {
		case !got:
			res.Message = "@command.rekey_queued"
		case r.err == nil:
			res.OK, res.Message = true, "@command.rekey_done"
			a.Store.SetSiteError(res.SiteID, "")
		default:
			res.Message = lang.Ref("command.rekey_refused_because", lang.Params{"error": r.err.Error()})
		}
		a.Store.Audit(actor, "", "keys.rekey", res.SiteName, res.Message)
	}
	return results, nil
}

// rekeyPullLifetime keeps a statement of the recovery key valid while it waits for a poll.
const rekeyPullLifetime = 9 * time.Minute

func (a *App) sendRekey(ctx context.Context, endpoint, siteKey, siteID, nonce string, body []byte, sig string) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, commandURL(endpoint), bytes.NewReader(body))
	if err != nil {
		return false, "@command.bad_address"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(protocol.SignatureHeader, sig)
	resp, err := a.siteHTTP.Do(req)
	if err != nil {
		return false, "@command.unreachable"
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var answer protocol.Response
	if !keys.Verify(siteKey, raw, resp.Header.Get(protocol.SignatureHeader)) || json.Unmarshal(raw, &answer) != nil || answer.Site != siteID || answer.Nonce != nonce {
		return false, "@command.rekey_not_accepted"
	}
	if !answer.OK {
		return false, "@command.rekey_refused"
	}
	return true, "@command.rekey_done"
}
