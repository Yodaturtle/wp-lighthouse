package api

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"os"
	"time"

	"lighthouse/internal/app"
	"lighthouse/internal/keys"
	"lighthouse/internal/protocol"
	"lighthouse/internal/store"
)

func (s *Server) connectorPair(c *reqCtx) (any, error) {
	if !s.loginLimiter.Allow("pair:" + c.ip) {
		return nil, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_tries")
	}
	var req protocol.PairRequest
	if err := c.bind(&req); err != nil {
		return nil, err
	}
	res, err := s.app.HandlePair(req)
	if err != nil {
		return nil, err
	}
	// The answer is signed so the connector knows it reached the instance named in its pairing package.
	raw, _ := json.Marshal(res)
	c.w.Header().Set(protocol.SignatureHeader, s.app.Keys.Sign(raw))
	c.w.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.w.Write(raw)
	return nil, errHandled
}

// errHandled signals that the handler has already written the response.
var errHandled = app.Fail(0, "", "")

// siteMessage reads and verifies a signed message a site initiated. Sites waiting for the
// confirmation of their pairing are accepted only where allowUnconfirmed is set.
func (s *Server) siteMessage(w http.ResponseWriter, r *http.Request, limitKey string, allowUnconfirmed bool) (store.Site, protocol.SiteMessage, bool) {
	var msg protocol.SiteMessage
	// Only what is not verifiably from a site counts towards the limit of its address: many
	// sites share the outgoing address of their hoster, and somebody else there must not be
	// able to use up what they need.
	refuse := func() {
		if !s.connLimiter.Allow("site:" + s.clientIP(r)) {
			writeError(w, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_requests"))
			return
		}
		writeError(w, app.Fail(http.StatusForbidden, "REJECTED", "errors.refused"))
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil || json.Unmarshal(raw, &msg) != nil {
		refuse()
		return store.Site{}, msg, false
	}
	site, err := s.app.Store.Site(msg.Site)
	if err != nil || site.RemoteID != 0 || (site.Status != "paired" && !(allowUnconfirmed && site.Status == "unconfirmed")) ||
		!keys.Verify(site.SiteKey, raw, r.Header.Get(protocol.SignatureHeader)) {
		refuse()
		return store.Site{}, msg, false
	}
	// A site that proved who it is has its own limit, so one site cannot crowd out the others.
	if !s.pullLimiter.Allow(limitKey + ":" + site.ID) {
		writeError(w, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_requests"))
		return store.Site{}, msg, false
	}
	now := time.Now().Unix()
	skew := int64(protocol.MaxClockSkew.Seconds())
	if msg.Iat < now-skew || msg.Iat > now+skew || !s.app.Store.UseNonce(site.ID, msg.Nonce, now+2*skew) {
		writeError(w, app.Fail(http.StatusForbidden, "CLOCK", "errors.time_window_invalid"))
		return store.Site{}, msg, false
	}
	return site, msg, true
}

// writeSigned sends a JSON answer signed with the instance key.
func (s *Server) writeSigned(w http.ResponseWriter, v any) {
	raw, _ := json.Marshal(v)
	w.Header().Set(protocol.SignatureHeader, s.app.Keys.Sign(raw))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(raw)
}

func (s *Server) connectorHeartbeat(w http.ResponseWriter, r *http.Request) {
	site, msg, ok := s.siteMessage(w, r, "hb", false)
	if !ok {
		return
	}
	now := time.Now().Unix()
	if msg.Type == "goodbye" {
		// The site ends the connection on its side (connector 0.13.1): said once, shown from then on.
		var data struct {
			Reason string `json:"reason"`
		}
		json.Unmarshal(msg.Data, &data)
		s.app.SiteSaidGoodbye(site, data.Reason)
		s.writeSigned(w, map[string]any{"ok": true, "site": site.ID, "nonce": msg.Nonce, "time": now})
		return
	}
	if msg.Type == "activity" {
		// New activity on the site (connector 1.5.0): the entries are fetched with a signed command.
		var data struct {
			Head int64 `json:"head"`
		}
		json.Unmarshal(msg.Data, &data)
		s.app.ActivityPing(site, data.Head)
		s.writeSigned(w, map[string]any{"ok": true, "site": site.ID, "nonce": msg.Nonce, "time": now})
		return
	}
	if msg.Type == "report" && len(msg.Data) > 0 {
		if err := s.app.ProcessReport(site, msg.Data); err != nil {
			writeError(w, app.Invalid("errors.report_incomplete"))
			return
		}
	} else {
		s.app.Store.SetSiteError(site.ID, "")
	}
	// The mode reaches a site in push mode this way even when it was switched while unreachable.
	answer := map[string]any{"ok": true, "site": site.ID, "nonce": msg.Nonce, "time": now, "mode": site.Mode, "catalog": s.app.CatalogStamp(site)}
	if msg.Type == "report" {
		// A site that holds another recovery key gets the current one with the answer.
		var rep struct {
			Recovery *app.RecoveryReport `json:"recovery"`
		}
		json.Unmarshal(msg.Data, &rep)
		if fresh, err := s.app.Store.Site(site.ID); err == nil {
			if payload := s.app.RecoveryForAnswer(fresh, rep.Recovery); payload != nil {
				answer["recovery"] = payload
			}
		}
	}
	s.writeSigned(w, answer)
}

// connectorCatalog tells a site which of its plugins come from the repository and which version it may get.
func (s *Server) connectorCatalog(w http.ResponseWriter, r *http.Request) {
	site, msg, ok := s.siteMessage(w, r, "catalog", false)
	if !ok {
		return
	}
	var data struct {
		Plugins []app.InstalledPlugin `json:"plugins"`
		Themes  []app.InstalledTheme  `json:"themes"`
	}
	json.Unmarshal(msg.Data, &data)
	s.writeSigned(w, map[string]any{"ok": true, "site": site.ID, "nonce": msg.Nonce, "stamp": s.app.CatalogStamp(site),
		"plugins": s.app.Catalog(site, data.Plugins), "themes": s.app.CatalogThemes(site, data.Themes)})
}

// connectorPackage hands out a repository package for an update a site starts itself.
func (s *Server) connectorPackage(w http.ResponseWriter, r *http.Request) {
	site, msg, ok := s.siteMessage(w, r, "package", false)
	if !ok {
		return
	}
	var data struct {
		Slug    string `json:"slug"`
		Version string `json:"version"`
		Kind    string `json:"kind"`
	}
	json.Unmarshal(msg.Data, &data)
	if s.app.Paused() {
		writeError(w, app.Fail(http.StatusConflict, "PAUSED", "errors.packages_paused"))
		return
	}
	pkg, err := s.app.PackageForSite(site, data.Slug, data.Version, data.Kind)
	if err != nil {
		writeError(w, err)
		return
	}
	pkg["ok"], pkg["site"], pkg["nonce"] = true, site.ID, msg.Nonce
	s.writeSigned(w, pkg)
}

// connectorPoll is the request of a site in pull mode for work. It may carry the inventory.
func (s *Server) connectorPoll(w http.ResponseWriter, r *http.Request) {
	site, msg, ok := s.siteMessage(w, r, "poll", true)
	if !ok {
		return
	}
	var data struct {
		Mode   string          `json:"mode"`
		Report json.RawMessage `json:"report"`
		// Wait: seconds the connector waits for an answer while somebody works on the site.
		Wait int `json:"wait"`
	}
	json.Unmarshal(msg.Data, &data)
	wait := time.Duration(max(0, min(data.Wait, 60))) * time.Second
	s.writeSigned(w, s.app.HandlePoll(r.Context(), site, data.Report, data.Mode, wait))
}

// connectorResult takes the signed answer of a site in pull mode and hands out the next command.
func (s *Server) connectorResult(w http.ResponseWriter, r *http.Request) {
	// As in siteMessage: only refused requests count towards the limit of the address.
	refuse := func() {
		if !s.connLimiter.Allow("site:" + s.clientIP(r)) {
			writeError(w, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_requests"))
			return
		}
		writeError(w, app.Fail(http.StatusForbidden, "REJECTED", "errors.refused"))
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	var head struct {
		Site string `json:"site"`
	}
	if err != nil || json.Unmarshal(raw, &head) != nil {
		refuse()
		return
	}
	site, err := s.app.Store.Site(head.Site)
	if err != nil || site.RemoteID != 0 || site.Status != "paired" || site.SiteKey == "" {
		refuse()
		return
	}
	answer, err := s.app.HandlePullResult(site, raw, r.Header.Get(protocol.SignatureHeader))
	if err != nil {
		refuse()
		return
	}
	s.writeSigned(w, answer)
}

func (s *Server) connectorDownload(w http.ResponseWriter, r *http.Request) {
	versionID, _, ok := s.app.Store.UseDownloadToken(keys.HashToken(r.PathValue("token")))
	if !ok {
		// Only requests without a valid token count towards the limit of the address.
		if !s.connLimiter.Allow("dl:" + s.clientIP(r)) {
			http.Error(w, "rate limited", http.StatusTooManyRequests)
			return
		}
		http.NotFound(w, r)
		return
	}
	v, err := s.app.Store.Version(versionID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.servePackage(w, r, v)
}

func (s *Server) servePackage(w http.ResponseWriter, r *http.Request, v store.PluginVersion) {
	// A package from the repository of a coupled instance is fetched from there on first use.
	path, err := s.app.PackageFile(r.Context(), v)
	if err != nil {
		writeError(w, err)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": v.Filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, v.Filename, time.Unix(v.UploadedAt, 0), f)
}
