package store

import (
	"context"
	"database/sql"
	"sync"
	"time"
)

// SessionWrite tells the session store what the running request does with its session. The
// session library hands over the whole session on every request; without this note a request
// that only reads its session could bring back one that was ended in the meantime, or
// overwrite a change another request made.
type SessionWrite struct {
	// Create marks a sign-in: the session is new and is stored with its account.
	Create bool
	// Modify marks a change to the content of an existing session.
	Modify bool
	// Ref is a random name of the session that is not its token.
	Ref         string
	UserID      int64
	ProviderSID string
	IP          string
	UserAgent   string
}

type sessionWriteKey struct{}

// WithSessionWrite attaches an empty note to the context of a request.
func WithSessionWrite(ctx context.Context) context.Context {
	return context.WithValue(ctx, sessionWriteKey{}, &SessionWrite{})
}

// SessionWriteOf returns the note of a request, or nil outside of one.
func SessionWriteOf(ctx context.Context) *SessionWrite {
	w, _ := ctx.Value(sessionWriteKey{}).(*SessionWrite)
	return w
}

// SessionStore keeps the browser sessions for the session library. The token it receives is
// already a hash of the cookie value.
type SessionStore struct {
	db      *database
	touched *sessionTouches
}

// Sessions returns the store for the session library.
func (s *Store) Sessions() *SessionStore { return &SessionStore{db: s.db, touched: &s.touched} }

// touchEvery is how far the expiry of a session in use may lag behind: a request that changes
// nothing about its session moves the expiry at most this often instead of with every request.
const touchEvery = 60

// sessionTouches remembers the expiry last written for the sessions in use.
type sessionTouches struct {
	mu     sync.Mutex
	expiry map[string]int64
}

// due reports whether the expiry of a session has to be written, and notes it as written.
func (t *sessionTouches) due(token string, expiry int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if last, ok := t.expiry[token]; ok && expiry-last < touchEvery && expiry >= last {
		return false
	}
	if t.expiry == nil || len(t.expiry) > 4096 {
		t.expiry = map[string]int64{}
	}
	t.expiry[token] = expiry
	return true
}

func (t *sessionTouches) forget(token string) {
	t.mu.Lock()
	delete(t.expiry, token)
	t.mu.Unlock()
}

// FindCtx returns the content of a session that has not expired.
func (ss *SessionStore) FindCtx(_ context.Context, token string) ([]byte, bool, error) {
	var b []byte
	err := ss.db.QueryRow(`SELECT data FROM sessions WHERE token=? AND expiry>?`, token, now()).Scan(&b)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	return b, err == nil, err
}

// CommitCtx stores a session according to the note of the request: a sign-in inserts it, a
// change replaces its content, anything else only moves its expiry. A session that was ended
// is never written again.
func (ss *SessionStore) CommitCtx(ctx context.Context, token string, b []byte, expiry time.Time) error {
	w := SessionWriteOf(ctx)
	switch {
	case w != nil && w.Create:
		ss.touched.due(token, expiry.Unix())
		_, err := ss.db.Exec(`INSERT INTO sessions(token,data,expiry,ref,user_id,provider_sid,created_at,ip,user_agent) VALUES(?,?,?,?,?,?,?,?,?)
			ON CONFLICT(token) DO UPDATE SET data=excluded.data, expiry=excluded.expiry`,
			token, b, expiry.Unix(), w.Ref, w.UserID, w.ProviderSID, now(), w.IP, w.UserAgent)
		return err
	case w != nil && w.Modify:
		ss.touched.due(token, expiry.Unix())
		_, err := ss.db.Exec(`UPDATE sessions SET data=?, expiry=? WHERE token=?`, b, expiry.Unix(), token)
		return err
	}
	if !ss.touched.due(token, expiry.Unix()) {
		return nil
	}
	_, err := ss.db.Exec(`UPDATE sessions SET expiry=? WHERE token=?`, expiry.Unix(), token)
	return err
}

// DeleteCtx ends a session.
func (ss *SessionStore) DeleteCtx(_ context.Context, token string) error {
	ss.touched.forget(token)
	_, err := ss.db.Exec(`DELETE FROM sessions WHERE token=?`, token)
	return err
}

// Find, Commit and Delete complete the interface of the session library for callers without
// a request.
func (ss *SessionStore) Find(token string) ([]byte, bool, error) {
	return ss.FindCtx(context.Background(), token)
}

func (ss *SessionStore) Commit(token string, b []byte, expiry time.Time) error {
	return ss.CommitCtx(context.Background(), token, b, expiry)
}

func (ss *SessionStore) Delete(token string) error {
	return ss.DeleteCtx(context.Background(), token)
}

// SessionAlive reports whether the session with this name still exists and has not expired.
func (s *Store) SessionAlive(ref string) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM sessions WHERE ref=? AND ref<>'' AND expiry>?`, ref, now()).Scan(&n)
	return n > 0
}

// EndUserSessions ends the sessions of an account, except the one named by keepRef.
func (s *Store) EndUserSessions(userID int64, keepRef string) int64 {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=? AND ref<>?`, userID, keepRef)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// EndProviderSessions ends every session of the account the identity provider logged out.
// The account is named by its subject or, failing that, found through one of its provider
// sessions. All its sessions end, not only the named one: Keycloak reports a "log out
// everywhere" with a single logout token.
func (s *Store) EndProviderSessions(subject, sid string) int64 {
	var res sql.Result
	var err error
	if subject != "" {
		res, err = s.db.Exec(`DELETE FROM sessions WHERE user_id IN (SELECT user_id FROM account_links WHERE subject=?)`, subject)
	} else {
		res, err = s.db.Exec(`DELETE FROM sessions WHERE user_id IN (SELECT user_id FROM sessions WHERE provider_sid=? AND provider_sid<>'')
			AND user_id IN (SELECT user_id FROM account_links)`, sid)
	}
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// EndProviderSession ends the one session the identity provider names by its session id.
func (s *Store) EndProviderSession(sid string) int64 {
	if sid == "" {
		return 0
	}
	res, err := s.db.Exec(`DELETE FROM sessions WHERE provider_sid=?`, sid)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// EndLinkedSessions ends every session of accounts that signed in through the identity provider.
func (s *Store) EndLinkedSessions() {
	s.db.Exec(`DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE kind='oidc')`)
}

// EndLinkedSessionsExcept ends the sessions of accounts that signed in through the identity
// provider, apart from the session with the given reference. Their rights are worked out at
// sign-in, so a right that was taken away only ends with the session.
func (s *Store) EndLinkedSessionsExcept(keepRef string) int64 {
	res, err := s.db.Exec(`DELETE FROM sessions WHERE ref<>? AND user_id IN (SELECT id FROM users WHERE kind='oidc')`, keepRef)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}
