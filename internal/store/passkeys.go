package store

import (
	"database/sql"
)

// Passkey is a WebAuthn credential of a local account. Credential holds what is needed to
// verify a signature; the private key never leaves the device or password manager.
type Passkey struct {
	ID           int64  `json:"id"`
	UserID       int64  `json:"-"`
	CredentialID string `json:"-"`
	Name         string `json:"name"`
	Credential   string `json:"-"`
	CreatedAt    int64  `json:"created_at"`
	LastUsedAt   int64  `json:"last_used_at"`
}

const passkeyCols = `id, user_id, credential_id, name, credential, created_at, last_used_at`

func scanPasskey(r *sql.Rows) (Passkey, error) {
	var p Passkey
	err := r.Scan(&p.ID, &p.UserID, &p.CredentialID, &p.Name, &p.Credential, &p.CreatedAt, &p.LastUsedAt)
	return p, err
}

// Passkeys lists the passkeys of an account, oldest first.
func (s *Store) Passkeys(userID int64) ([]Passkey, error) {
	return queryAll(s.db, scanPasskey, `SELECT `+passkeyCols+` FROM passkeys WHERE user_id=? ORDER BY created_at, id`, userID)
}

// AddPasskey stores a new passkey.
func (s *Store) AddPasskey(p Passkey) error {
	_, err := s.db.Exec(`INSERT INTO passkeys(user_id, credential_id, name, credential, created_at) VALUES(?,?,?,?,?)`,
		p.UserID, p.CredentialID, p.Name, p.Credential, now())
	return err
}

// UpdatePasskeyUse stores the state a passkey reported with a signature and when it was used.
func (s *Store) UpdatePasskeyUse(userID int64, credentialID, credential string) {
	s.db.Exec(`UPDATE passkeys SET credential=?, last_used_at=? WHERE user_id=? AND credential_id=?`, credential, now(), userID, credentialID)
}

// RenamePasskey changes the name of a passkey of the given account.
func (s *Store) RenamePasskey(userID, id int64, name string) (bool, error) {
	res, err := s.db.Exec(`UPDATE passkeys SET name=? WHERE id=? AND user_id=?`, name, id, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DeletePasskey removes one passkey of the given account.
func (s *Store) DeletePasskey(userID, id int64) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM passkeys WHERE id=? AND user_id=?`, id, userID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// DeletePasskeys removes every passkey of an account and returns how many there were.
func (s *Store) DeletePasskeys(userID int64) int64 {
	res, err := s.db.Exec(`DELETE FROM passkeys WHERE user_id=?`, userID)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// DeleteAllPasskeys removes the passkeys of every local account.
func (s *Store) DeleteAllPasskeys() int64 {
	res, err := s.db.Exec(`DELETE FROM passkeys`)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// WebAuthnHandle returns the random handle an account is known by to authenticators.
func (s *Store) WebAuthnHandle(userID int64) string {
	var h string
	s.db.QueryRow(`SELECT webauthn_handle FROM users WHERE id=?`, userID).Scan(&h)
	return h
}

// SetWebAuthnHandle stores the handle of an account once.
func (s *Store) SetWebAuthnHandle(userID int64, handle string) error {
	_, err := s.db.Exec(`UPDATE users SET webauthn_handle=? WHERE id=? AND webauthn_handle=''`, handle, userID)
	return err
}

// LocalUserByHandle finds the local account an authenticator names.
func (s *Store) LocalUserByHandle(handle string) (User, error) {
	if handle == "" {
		return User{}, ErrNotFound
	}
	return one(queryAll(s.db, scanUser, `SELECT `+userCols+` FROM users WHERE kind='local' AND webauthn_handle=?`, handle))
}

// SecurityCounts says how an account is protected beyond its password.
type SecurityCounts struct {
	Passkeys    int `json:"passkeys"`
	BackupTotal int `json:"backup_total"`
	BackupLeft  int `json:"backup_left"`
}

// SecurityCountsByUser returns the counts for every account that has a passkey or backup codes.
func (s *Store) SecurityCountsByUser() (map[int64]SecurityCounts, error) {
	out := map[int64]SecurityCounts{}
	rows, err := s.db.Query(`SELECT user_id, COUNT(*) FROM passkeys GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		c := out[id]
		c.Passkeys = n
		out[id] = c
	}
	rows.Close()
	rows, err = s.db.Query(`SELECT user_id, COUNT(*), SUM(CASE WHEN used_at=0 THEN 1 ELSE 0 END) FROM backup_codes GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var total, left int
		if err := rows.Scan(&id, &total, &left); err != nil {
			return nil, err
		}
		c := out[id]
		c.BackupTotal, c.BackupLeft = total, left
		out[id] = c
	}
	return out, rows.Err()
}

// ReplaceBackupCodes stores a new set of backup codes; the old ones stop working.
func (s *Store) ReplaceBackupCodes(userID int64, hashes []string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM backup_codes WHERE user_id=?`, userID); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := tx.Exec(`INSERT INTO backup_codes(user_id, code_hash) VALUES(?,?)`, userID, h); err != nil {
				return err
			}
		}
		return nil
	})
}

// UseBackupCode marks a backup code as used and reports whether it was a valid, unused one.
func (s *Store) UseBackupCode(userID int64, hash string) bool {
	res, err := s.db.Exec(`UPDATE backup_codes SET used_at=? WHERE user_id=? AND code_hash=? AND used_at=0`, now(), userID, hash)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// SaveCeremony keeps the server side of a running WebAuthn exchange. The table stays small
// even if somebody opens the sign-in page in a loop.
func (s *Store) SaveCeremony(id, kind string, userID int64, data string, expiresAt int64) error {
	s.db.Exec(`DELETE FROM webauthn_ceremonies WHERE expires_at<?`, now())
	s.db.Exec(`DELETE FROM webauthn_ceremonies WHERE id IN (SELECT id FROM webauthn_ceremonies ORDER BY expires_at DESC LIMIT -1 OFFSET 2000)`)
	_, err := s.db.Exec(`INSERT INTO webauthn_ceremonies(id, kind, user_id, data, expires_at) VALUES(?,?,?,?,?)`, id, kind, userID, data, expiresAt)
	return err
}

// TakeCeremony returns a running exchange and removes it: every challenge is answered once.
func (s *Store) TakeCeremony(id, kind string) (userID int64, data string, err error) {
	err = s.tx(func(tx *sql.Tx) error {
		var expires int64
		if err := tx.QueryRow(`SELECT user_id, data, expires_at FROM webauthn_ceremonies WHERE id=? AND kind=?`, id, kind).Scan(&userID, &data, &expires); err != nil {
			return ErrNotFound
		}
		if _, err := tx.Exec(`DELETE FROM webauthn_ceremonies WHERE id=?`, id); err != nil {
			return err
		}
		if expires < now() {
			return ErrNotFound
		}
		return nil
	})
	return userID, data, err
}
