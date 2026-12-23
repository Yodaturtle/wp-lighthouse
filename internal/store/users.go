package store

import (
	"database/sql"
)

// User is an account that can sign in to Lighthouse.
type User struct {
	ID           int64  `json:"id"`
	Kind         string `json:"kind"`
	Subject      string `json:"-"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Email        string `json:"email"`
	PasswordHash string `json:"-"`
	Disabled     bool   `json:"disabled"`
	CreatedAt    int64  `json:"created_at"`
	LastLoginAt  int64  `json:"last_login_at"`
	// Second factor of a local account. The secret is stored encrypted.
	TOTPSecret   string `json:"-"`
	TOTPEnabled  bool   `json:"totp_enabled"`
	TOTPLastStep int64  `json:"-"`
	// Rights of a local account as JSON; empty means system administrator.
	Rights string `json:"-"`
	// Language the person chose for the interface; empty follows the instance.
	Language string `json:"language"`
	// FactorExempt: a local account that may do without a second factor where one is required.
	FactorExempt bool `json:"factor_exempt"`
}

const userCols = `id, kind, subject, username, display_name, email, password_hash, disabled, created_at, last_login_at, totp_secret, totp_enabled, totp_last_step, rights, language, factor_exempt`

func scanUser(r *sql.Rows) (User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Kind, &u.Subject, &u.Username, &u.DisplayName, &u.Email, &u.PasswordHash, &u.Disabled, &u.CreatedAt, &u.LastLoginAt,
		&u.TOTPSecret, &u.TOTPEnabled, &u.TOTPLastStep, &u.Rights, &u.Language, &u.FactorExempt)
	return u, err
}

// SetUserFactorExempt notes whether a local account may do without a second factor.
func (s *Store) SetUserFactorExempt(id int64, exempt bool) error {
	_, err := s.db.Exec(`UPDATE users SET factor_exempt=? WHERE id=? AND kind='local'`, exempt, id)
	return err
}

// SetUserLanguage stores the language a person chose for the interface; "" follows the instance.
func (s *Store) SetUserLanguage(id int64, code string) error {
	_, err := s.db.Exec(`UPDATE users SET language=? WHERE id=?`, code, id)
	return err
}

// SetTOTPSecret stores a new, not yet confirmed secret for the second factor.
func (s *Store) SetTOTPSecret(id int64, encrypted string) error {
	_, err := s.db.Exec(`UPDATE users SET totp_secret=?, totp_enabled=0, totp_last_step=0 WHERE id=?`, encrypted, id)
	return err
}

// EnableTOTP switches the second factor on after the first valid code.
func (s *Store) EnableTOTP(id, step int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_enabled=1, totp_last_step=? WHERE id=? AND totp_secret<>''`, step, id)
	return err
}

// UseTOTPStep records the time step of an accepted code and reports whether it was new.
// A code is therefore valid exactly once.
func (s *Store) UseTOTPStep(id, step int64) bool {
	res, err := s.db.Exec(`UPDATE users SET totp_last_step=? WHERE id=? AND totp_last_step<?`, step, id, step)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// ClearTOTP removes the second factor of an account, and with it the backup codes that stand in for it.
func (s *Store) ClearTOTP(id int64) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM backup_codes WHERE user_id=?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE users SET totp_secret='', totp_enabled=0, totp_last_step=0 WHERE id=?`, id)
		return err
	})
}

// ClearAllTOTP removes the second factor of every account and returns how many had one.
func (s *Store) ClearAllTOTP() int64 {
	res, err := s.db.Exec(`UPDATE users SET totp_secret='', totp_enabled=0, totp_last_step=0 WHERE totp_enabled=1 OR totp_secret<>''`)
	if err != nil {
		return 0
	}
	s.db.Exec(`DELETE FROM backup_codes`)
	n, _ := res.RowsAffected()
	return n
}

// CountUsers returns the number of accounts of the given kind.
func (s *Store) CountUsers(kind string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE kind=?`, kind).Scan(&n)
	return n, err
}

// SetUserRights stores the rights of a local account and ends its sessions, so the next
// sign-in carries the new rights. keepSession names a session that stays (the caller's own).
func (s *Store) SetUserRights(id int64, rights, keepSession string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE users SET rights=? WHERE id=?`, rights, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM sessions WHERE user_id=? AND ref<>?`, id, keepSession)
		return err
	})
}

// LocalAdmins counts the local accounts with full rights that can sign in, leaving one out.
func (s *Store) LocalAdmins(except int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE kind='local' AND rights='' AND disabled=0 AND id<>?`, except).Scan(&n)
	return n, err
}

// CreateLocalUser inserts a local account.
func (s *Store) CreateLocalUser(username, displayName, passwordHash string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO users(kind, username, display_name, password_hash, created_at) VALUES('local',?,?,?,?)`,
		username, displayName, passwordHash, now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// CreateLocalUserWithRights adds a local account with its rights in one step: "" for a system
// administrator, otherwise the rights as JSON.
func (s *Store) CreateLocalUserWithRights(username, displayName, passwordHash, rights string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO users(kind, username, display_name, password_hash, created_at, rights) VALUES('local',?,?,?,?,?)`,
		username, displayName, passwordHash, now(), rights)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// User loads an account by id.
func (s *Store) User(id int64) (User, error) {
	return one(queryAll(s.db, scanUser, `SELECT `+userCols+` FROM users WHERE id=?`, id))
}

// LocalUserByName loads a local account by its user name (case insensitive).
func (s *Store) LocalUserByName(username string) (User, error) {
	return one(queryAll(s.db, scanUser, `SELECT `+userCols+` FROM users WHERE kind='local' AND username=? COLLATE NOCASE`, username))
}

// Users lists all accounts.
func (s *Store) Users() ([]User, error) {
	return queryAll(s.db, scanUser, `SELECT `+userCols+` FROM users ORDER BY username COLLATE NOCASE`)
}

// SetUserDisabled blocks or unblocks an account and ends its sessions when blocking.
func (s *Store) SetUserDisabled(id int64, disabled bool) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE users SET disabled=? WHERE id=?`, disabled, id); err != nil {
			return err
		}
		if disabled {
			_, err := tx.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
			return err
		}
		return nil
	})
}

// SetPasswordHash replaces the password of a local account and ends its other sessions.
func (s *Store) SetPasswordHash(id int64, hash, keepSession string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE users SET password_hash=? WHERE id=?`, hash, id); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM sessions WHERE user_id=? AND ref<>?`, id, keepSession)
		return err
	})
}

// DeleteUser removes an account.
func (s *Store) DeleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id=?`, id)
	return err
}

// TouchLogin records a successful sign-in.
func (s *Store) TouchLogin(id int64) {
	s.db.Exec(`UPDATE users SET last_login_at=? WHERE id=?`, now(), id)
}

// PurgeExpired removes expired sessions, sign-in states, nonces and download tokens.
func (s *Store) PurgeExpired() {
	t := now()
	s.db.Exec(`DELETE FROM sessions WHERE expiry<?`, t)
	s.db.Exec(`DELETE FROM oidc_states WHERE expires_at<?`, t)
	s.db.Exec(`DELETE FROM seen_nonces WHERE expires_at<?`, t)
	s.db.Exec(`DELETE FROM download_tokens WHERE expires_at<?`, t)
	s.db.Exec(`DELETE FROM webauthn_ceremonies WHERE expires_at<?`, t)
}

// OIDCState is the short lived state of a running sign-in.
type OIDCState struct {
	State, Nonce, Verifier, Purpose, SessionRef string
	ExpiresAt                                   int64
}

// SaveOIDCState stores the state of a started sign-in.
func (s *Store) SaveOIDCState(st OIDCState) error {
	_, err := s.db.Exec(`INSERT INTO oidc_states(state,nonce,verifier,purpose,session_hash,expires_at) VALUES(?,?,?,?,?,?)`,
		st.State, st.Nonce, st.Verifier, st.Purpose, st.SessionRef, st.ExpiresAt)
	return err
}

// TakeOIDCState returns and deletes a sign-in state so it can be used only once.
func (s *Store) TakeOIDCState(state string) (OIDCState, error) {
	var st OIDCState
	err := s.tx(func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT state,nonce,verifier,purpose,session_hash,expires_at FROM oidc_states WHERE state=?`, state).
			Scan(&st.State, &st.Nonce, &st.Verifier, &st.Purpose, &st.SessionRef, &st.ExpiresAt)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM oidc_states WHERE state=?`, state)
		return err
	})
	if err == nil && st.ExpiresAt < now() {
		return st, ErrNotFound
	}
	return st, err
}

// UserPrefs returns what an account set up for itself in the interface, as JSON.
func (s *Store) UserPrefs(userID int64) string {
	var data string
	if err := s.db.QueryRow(`SELECT data FROM user_prefs WHERE user_id=?`, userID).Scan(&data); err != nil || data == "" {
		return "{}"
	}
	return data
}

// SetUserPrefs stores them.
func (s *Store) SetUserPrefs(userID int64, data string) error {
	_, err := s.db.Exec(`INSERT INTO user_prefs(user_id, data) VALUES(?,?) ON CONFLICT(user_id) DO UPDATE SET data=excluded.data`, userID, data)
	return err
}

// SetUserEmail stores the address of an account.
func (s *Store) SetUserEmail(id int64, email string) error {
	_, err := s.db.Exec(`UPDATE users SET email=? WHERE id=?`, email, id)
	return err
}
