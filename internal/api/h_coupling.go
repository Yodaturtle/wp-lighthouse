package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"lighthouse/internal/app"
	"lighthouse/internal/keys"
	"lighthouse/internal/lang"
	"lighthouse/internal/repo"
	"lighthouse/internal/store"
)

// ---- access for coupled instances -------------------------------------------

// remote authenticates a request of a coupled instance by its token. Such a request
// never uses a session, so cookies and CSRF tokens play no role here.
func (s *Server) remote(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := s.clientIP(r)
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var token store.AccessToken
		var err error
		if ok && strings.HasPrefix(raw, app.TokenPrefix) {
			token, err = s.app.Store.AccessTokenByHash(keys.HashToken(raw))
		}
		if !ok || err != nil || token.ID == 0 || (token.ExpiresAt != 0 && token.ExpiresAt < time.Now().Unix()) {
			if !s.loginLimiter.Allow("remote:" + ip) {
				s.app.AuthFailed(ip, "", app.AuthRateLimited, app.ScopeCoupling)
				writeError(w, app.Fail(http.StatusTooManyRequests, "RATE_LIMITED", "errors.too_many_tries"))
				return
			}
			s.app.AuthFailed(ip, "", app.AuthInvalidToken, app.ScopeCoupling)
			writeError(w, app.Fail(http.StatusUnauthorized, "UNAUTHENTICATED", "errors.access_token_invalid"))
			return
		}
		s.app.Store.TouchAccessToken(token.ID, ip)
		actor := lang.T("remote_texts.actor_token", lang.Params{"token": token.Name})
		if name := cleanActor(r.Header.Get("X-Lighthouse-Actor")); name != "" {
			actor = lang.T("remote_texts.actor_via", lang.Params{"name": name, "token": token.Name})
		}
		c := &reqCtx{w: w, r: r, ip: ip, remote: true, grants: app.TokenGrants(token), token: &token,
			// The token is the credential; a fresh sign-in is the business of the instance that uses it.
			sess: &session{StepUpAt: time.Now().Unix()}, user: &store.User{Username: actor}}
		s.finish(c, func(c *reqCtx) (any, error) {
			res, err := h(c)
			if err != nil || res == nil {
				return res, err
			}
			return renderTexts(res), nil
		})
	}
}

// renderTexts turns references to the language pack into texts before an answer leaves the
// instance, so a coupled instance of any version shows them without knowing the keys.
func renderTexts(res any) any {
	raw, err := json.Marshal(res)
	if err != nil {
		return res
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return res
	}
	return lang.RenderAll(v)
}

// cleanActor keeps the user name sent by a coupled instance printable and short.
func cleanActor(v string) string {
	var b strings.Builder
	for _, r := range v {
		if (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ._-@", r)) && b.Len() < 60 {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func (s *Server) remoteInfo(c *reqCtx) (any, error) {
	return map[string]any{"instance_id": s.app.InstanceID(), "name": s.app.AppName(), "version": s.app.Version, "packages": c.token.Packages,
		"sites": c.token.Sites, "repo": c.token.Repo}, nil
}

// remoteRepository lists the plugins uploaded to this instance for a coupled one that may read
// the repository. What this instance itself takes from others is not part of it.
func (s *Server) remoteRepository(c *reqCtx) (any, error) {
	if !c.token.Repo {
		return nil, app.Fail(http.StatusForbidden, "FORBIDDEN", "errors.access_no_repo")
	}
	return s.app.OwnRepository(c.r.URL.Query().Get("themes") == "1")
}

// remoteRepositoryDownload hands a package of the own repository to a coupled instance.
func (s *Server) remoteRepositoryDownload(c *reqCtx) (any, error) {
	if !c.token.Repo {
		return nil, app.Fail(http.StatusForbidden, "FORBIDDEN", "errors.access_no_repo")
	}
	id, _ := strconv.ParseInt(c.r.PathValue("id"), 10, 64)
	v, err := s.app.Store.Version(id)
	if err != nil || v.RemoteID != 0 || s.app.PluginArchived(v.PluginID) {
		return nil, app.Fail(http.StatusNotFound, "NOT_FOUND", "errors.version_not_in_repo")
	}
	s.app.Store.Audit(c.actor(), c.ip, "repo.download", v.Slug, lang.Ref("auditlog.served_to_instance", lang.Params{"version": v.Version}))
	s.servePackage(c.w, c.r, v)
	return nil, errHandled
}

// remotePackage takes a plugin package of a coupled instance into the repository. The package is
// checked like an upload and signed with the own key; the sites here only trust this instance.
func (s *Server) remotePackage(c *reqCtx) (any, error) {
	if c.token.Packages == 0 {
		return nil, app.Fail(http.StatusForbidden, "FORBIDDEN", "errors.access_no_packages")
	}
	data, err := io.ReadAll(io.LimitReader(c.r.Body, repo.MaxPackageSize+1))
	if err != nil || len(data) == 0 {
		return nil, app.Invalid("errors.no_package")
	}
	if len(data) > repo.MaxPackageSize {
		return nil, app.Invalid("errors.package_too_large")
	}
	released := c.r.URL.Query().Get("released") == "1" && c.token.Packages >= 2
	return s.app.ReceivePackage(c.r.URL.Query().Get("file"), data, released, c.token.Name, c.actor(), c.ip)
}

// ---- administration: coupling accesses --------------------------------------

func (s *Server) couplingGet(c *reqCtx) (any, error) {
	tokens, err := s.app.Store.AccessTokens()
	if err != nil {
		return nil, err
	}
	remotes, err := s.app.Store.RemoteInstances()
	if err != nil {
		return nil, err
	}
	for i := range remotes {
		if ids, err := s.app.Store.RemotePushPlugins(remotes[i].ID); err == nil {
			remotes[i].PushPluginIDs = ids
		}
	}
	return map[string]any{"tokens": tokens, "remotes": remotes}, nil
}

func (s *Server) tokenCreate(c *reqCtx) (any, error) {
	var in struct {
		Name      string  `json:"name"`
		Level     int     `json:"level"`
		Login     bool    `json:"login"`
		GroupIDs  []int64 `json:"group_ids"`
		ExpiresAt int64   `json:"expires_at"`
		Packages  int     `json:"packages"`
		// Sites and Repo: what the access shows. Sites is on unless switched off, as before this choice existed.
		Sites *bool `json:"sites"`
		Repo  bool  `json:"repo"`
	}
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	if in.GroupIDs == nil {
		in.GroupIDs = []int64{}
	}
	if in.Packages < 0 || in.Packages > 2 {
		return nil, app.Invalid("errors.packages_invalid")
	}
	token, ids, err := s.app.CreateAccess(store.AccessToken{Name: in.Name, Level: in.Level, Login: in.Login, GroupIDs: in.GroupIDs, ExpiresAt: in.ExpiresAt, Packages: in.Packages,
		Sites: in.Sites == nil || *in.Sites, Repo: in.Repo}, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	// "token" carries one key per access, joined into the string that is handed to the other instance.
	return map[string]any{"id": ids[0], "ids": ids, "token": token}, nil
}

func (s *Server) tokenDelete(c *reqCtx) (any, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return nil, err
	}
	if err := s.app.RevokeAccess(id, c.r.URL.Query().Get("part"), c.actor(), c.ip); err != nil {
		return nil, notFound()
	}
	return nil, nil
}

// ---- administration: coupled instances --------------------------------------

func (s *Server) remoteCreate(c *reqCtx) (any, error) {
	in := app.RemoteInput{UseSites: true} // the sites are shown unless switched off, as before this choice existed
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	// A coupled instance can hand packages to the sites here.
	if err := s.requireStepUp(c); err != nil {
		return nil, err
	}
	ids, err := s.app.AddRemote(c.r.Context(), in, c.actor(), c.ip)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": ids[0], "ids": ids}, nil
}

func (s *Server) loadRemote(c *reqCtx) (store.RemoteInstance, error) {
	id, err := c.pathInt("id")
	if err != nil {
		return store.RemoteInstance{}, err
	}
	ri, err := s.app.Store.RemoteInstance(id)
	if err != nil {
		return ri, notFound()
	}
	return ri, nil
}

func (s *Server) remoteUpdate(c *reqCtx) (any, error) {
	ri, err := s.loadRemote(c)
	if err != nil {
		return nil, err
	}
	// What a client does not send stays as it is.
	in := app.RemoteInput{Name: ri.Name, GroupID: ri.GroupID, UseSites: ri.UseSites, UseRepo: ri.UseRepo, PushMode: ri.PushMode}
	in.PushPluginIDs, _ = s.app.Store.RemotePushPlugins(ri.ID)
	if err := c.bind(&in); err != nil {
		return nil, err
	}
	return nil, s.app.UpdateRemote(c.r.Context(), ri, in, c.actor(), c.ip)
}

func (s *Server) remoteDelete(c *reqCtx) (any, error) {
	ri, err := s.loadRemote(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.RemoveRemotePart(c.r.Context(), ri, c.r.URL.Query().Get("part"), c.actor(), c.ip)
}

func (s *Server) remoteSync(c *reqCtx) (any, error) {
	ri, err := s.loadRemote(c)
	if err != nil {
		return nil, err
	}
	return nil, s.app.SyncRemote(c.r.Context(), ri)
}

// foreign rejects changes to a site that belongs to a coupled instance.
func foreign(site store.Site) error {
	if site.RemoteID != 0 {
		return app.FailP(http.StatusConflict, "REMOTE_SITE", "errors.remote_site", lang.Params{"instance": site.RemoteName})
	}
	return nil
}
