package api

import (
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/alexedwards/scs/v2"

	"lighthouse/internal/app"
	"lighthouse/internal/auth"
	"lighthouse/internal/keys"
	"lighthouse/internal/store"
)

const sessionCookie = "lh_session"

// Names of the values kept in a session.
const (
	sessUser    = "uid"
	sessGrants  = "grants"
	sessStepUp  = "stepup"
	sessRef     = "ref"
	sessSID     = "sid"
	sessIDToken = "idt"
)

// session is what a request knows about its browser session.
type session struct {
	// Ref names the session without being its token.
	Ref       string
	StepUpAt  int64
	ExpiresAt int64
	// SID is the session id of the identity provider, used when the provider signs out.
	SID string
	// IDToken is the ID token of the sign-in, passed as hint when signing out at the provider.
	IDToken string
}

// newSessions sets up the session library: random token in a cookie, its hash and the
// content in the database, an absolute lifetime and an idle time.
func newSessions(a *app.App) *scs.SessionManager {
	sm := scs.New()
	sm.Store = a.Store.Sessions()
	sm.HashTokenInStore = true
	sm.Lifetime = app.SessionLifetime
	sm.IdleTimeout = app.SessionIdle
	sm.Cookie.Name = sessionCookie
	sm.Cookie.Path = "/"
	sm.Cookie.HttpOnly = true
	sm.Cookie.Secure = !a.Cfg.AllowInsecure
	sm.Cookie.SameSite = http.SameSiteLaxMode
	sm.Cookie.Persist = true
	sm.ErrorFunc = func(w http.ResponseWriter, r *http.Request, err error) {
		a.Log.Error("session failed", "path", r.URL.Path, "error", err.Error())
		writeError(w, app.Fail(http.StatusInternalServerError, "INTERNAL", "errors.unexpected"))
	}
	return sm
}

// withSessions loads the session of every request and stores it when the response starts.
func (s *Server) withSessions(next http.Handler) http.Handler {
	inner := s.sessions.LoadAndSave(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r.WithContext(store.WithSessionWrite(r.Context())))
	})
}

func (s *Server) loadSession(c *reqCtx) error {
	unauth := app.Fail(http.StatusUnauthorized, "UNAUTHENTICATED", "errors.unauthenticated")
	ctx := c.r.Context()
	uid := s.sessions.GetInt64(ctx, sessUser)
	if uid == 0 {
		return unauth
	}
	user, err := s.app.Store.User(uid)
	if err != nil || user.Disabled {
		return unauth
	}
	c.sess = &session{
		Ref:       s.sessions.GetString(ctx, sessRef),
		StepUpAt:  s.sessions.GetInt64(ctx, sessStepUp),
		ExpiresAt: s.sessions.Deadline(ctx).Unix(),
		SID:       s.sessions.GetString(ctx, sessSID),
		IDToken:   s.sessions.GetString(ctx, sessIDToken),
	}
	c.user = &user
	json.Unmarshal([]byte(s.sessions.GetString(ctx, sessGrants)), &c.grants)
	c.grants.Hidden.Groups, c.grants.Hidden.Sites = s.app.Store.HiddenOf(user.ID)
	c.needsFactor = s.app.NeedsSecondFactor(user)
	return nil
}

// startSession signs the account in: the browser gets a new token, whatever session it had
// before ends. providerSID carries the session id of the identity provider and the ID token.
func (s *Server) startSession(c *reqCtx, user store.User, grants auth.Grants, providerSID ...string) error {
	ctx := c.r.Context()
	if err := s.sessions.RenewToken(ctx); err != nil {
		return err
	}
	if err := s.sessions.Clear(ctx); err != nil {
		return err
	}
	raw, _ := json.Marshal(grants)
	now := time.Now()
	ref := keys.RandomToken(12)
	s.sessions.Put(ctx, sessUser, user.ID)
	s.sessions.Put(ctx, sessGrants, string(raw))
	s.sessions.Put(ctx, sessStepUp, now.Unix())
	s.sessions.Put(ctx, sessRef, ref)
	note := store.SessionWriteOf(ctx)
	note.Create, note.Ref, note.UserID = true, ref, user.ID
	note.IP, note.UserAgent = c.ip, truncate(c.r.UserAgent(), 300)
	if len(providerSID) > 0 {
		s.sessions.Put(ctx, sessSID, providerSID[0])
		note.ProviderSID = providerSID[0]
	}
	if len(providerSID) > 1 {
		s.sessions.Put(ctx, sessIDToken, providerSID[1])
	}
	s.sessions.SetDeadline(ctx, now.Add(s.app.SessionMaxAge()))
	s.app.Store.TouchLogin(user.ID)
	return nil
}

// endSession signs the browser out.
func (s *Server) endSession(c *reqCtx) {
	s.sessions.Destroy(c.r.Context())
}

// markStepUp records a fresh authentication on the session of the request.
func (s *Server) markStepUp(c *reqCtx) {
	ctx := c.r.Context()
	now := time.Now().Unix()
	s.sessions.Put(ctx, sessStepUp, now)
	store.SessionWriteOf(ctx).Modify = true
	if c.sess != nil {
		c.sess.StepUpAt = now
	}
}

// requireStepUp enforces a fresh authentication for sensitive actions.
func (s *Server) requireStepUp(c *reqCtx) error {
	if !s.app.StepUpRequired() {
		return nil
	}
	if time.Now().Unix()-c.sess.StepUpAt > int64(app.StepUpWindow.Seconds()) {
		return app.Fail(http.StatusForbidden, "STEPUP_REQUIRED", "errors.stepup_required")
	}
	return nil
}

// requireFreshAuth is requireStepUp for changes to the ways an account signs in (passkeys,
// backup codes, password and second factor set by an administrator). It holds even where
// the confirmation of sensitive actions is switched off: a session somebody else got hold of
// must not be enough to leave a way in behind.
func (s *Server) requireFreshAuth(c *reqCtx) error {
	if time.Now().Unix()-c.sess.StepUpAt > int64(app.StepUpWindow.Seconds()) {
		return app.Fail(http.StatusForbidden, "STEPUP_REQUIRED", "errors.stepup_required")
	}
	return nil
}

// crossOrigin rejects requests that change something and come from another site in a
// browser. Requests of programs carry no such headers and pass; they are authenticated by
// signatures or accesses of their own.
type crossOrigin struct {
	mu      sync.Mutex
	baseURL string
	check   *http.CrossOriginProtection
}

func (co *crossOrigin) forBase(baseURL string) *http.CrossOriginProtection {
	co.mu.Lock()
	defer co.mu.Unlock()
	if co.check != nil && co.baseURL == baseURL {
		return co.check
	}
	p := http.NewCrossOriginProtection()
	// The public address counts as the own origin even when a proxy passes another host name on.
	if u, err := url.Parse(baseURL); err == nil && u.Scheme != "" && u.Host != "" {
		p.AddTrustedOrigin(u.Scheme + "://" + u.Host)
	}
	co.baseURL, co.check = baseURL, p
	return p
}

func (s *Server) withCrossOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := s.origin.forBase(s.app.BaseURL()).Check(r); err != nil {
			writeError(w, app.Fail(http.StatusForbidden, "CSRF", "errors.csrf"))
			return
		}
		next.ServeHTTP(w, r)
	})
}
