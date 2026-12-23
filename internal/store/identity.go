package store

import (
	"database/sql"
	"strconv"
	"strings"
)

// DefaultProvider is the one identity provider the interface manages. Links and mappings
// carry the reference, so further providers need no change of the stored data.
const DefaultProvider = 1

// ProviderProfile returns the profile of the identity provider.
func (s *Store) ProviderProfile() string {
	var p string
	s.db.QueryRow(`SELECT profile FROM identity_providers WHERE id=?`, DefaultProvider).Scan(&p)
	return p
}

// SetProviderProfile stores the profile of the identity provider.
func (s *Store) SetProviderProfile(profile string) error {
	_, err := s.db.Exec(`UPDATE identity_providers SET profile=? WHERE id=?`, profile, DefaultProvider)
	return err
}

// Reasons why an account of the identity provider has no access any more.
const (
	OrphanDirectory = "directory"  // no longer in the directory
	OrphanNoMapping = "no_mapping" // no mapping applied at the last evaluation
)

// AccountLink ties a local account to an account at the identity provider.
type AccountLink struct {
	UserID       int64  `json:"user_id"`
	Subject      string `json:"-"`
	LinkedAt     int64  `json:"linked_at"`
	OrphanedAt   int64  `json:"orphaned_at"`
	OrphanReason string `json:"orphan_reason"`
}

// LinkedAccount is an account of the identity provider with its link.
type LinkedAccount struct {
	User
	AccountLink
}

const linkCols = `l.user_id, l.subject, l.linked_at, l.orphaned_at, l.orphan_reason`

func scanLinked(r *sql.Rows) (LinkedAccount, error) {
	var a LinkedAccount
	u, l := &a.User, &a.AccountLink
	err := r.Scan(&u.ID, &u.Kind, &u.Subject, &u.Username, &u.DisplayName, &u.Email, &u.PasswordHash, &u.Disabled, &u.CreatedAt, &u.LastLoginAt,
		&u.TOTPSecret, &u.TOTPEnabled, &u.TOTPLastStep, &u.Rights, &u.Language, &u.FactorExempt, &l.UserID, &l.Subject, &l.LinkedAt, &l.OrphanedAt, &l.OrphanReason)
	return a, err
}

func prefixed(cols, prefix string) string {
	parts := strings.Split(cols, ", ")
	for i := range parts {
		parts[i] = prefix + parts[i]
	}
	return strings.Join(parts, ", ")
}

// LinkedAccountBySubject finds the account linked to a subject of the identity provider.
func (s *Store) LinkedAccountBySubject(subject string) (LinkedAccount, error) {
	return one(queryAll(s.db, scanLinked, `SELECT `+prefixed(userCols, "u.")+`, `+linkCols+` FROM account_links l JOIN users u ON u.id=l.user_id
		WHERE l.provider_id=? AND l.subject=?`, DefaultProvider, subject))
}

// LinkedAccounts lists the accounts of the identity provider.
func (s *Store) LinkedAccounts() ([]LinkedAccount, error) {
	return queryAll(s.db, scanLinked, `SELECT `+prefixed(userCols, "u.")+`, `+linkCols+` FROM account_links l JOIN users u ON u.id=l.user_id
		WHERE l.provider_id=? ORDER BY u.username COLLATE NOCASE`, DefaultProvider)
}

// Links returns the links by account, for showing the state next to every account.
func (s *Store) Links() (map[int64]AccountLink, error) {
	list, err := queryAll(s.db, func(r *sql.Rows) (AccountLink, error) {
		var l AccountLink
		return l, r.Scan(&l.UserID, &l.Subject, &l.LinkedAt, &l.OrphanedAt, &l.OrphanReason)
	}, `SELECT `+linkCols+` FROM account_links l WHERE l.provider_id=?`, DefaultProvider)
	out := map[int64]AccountLink{}
	for _, l := range list {
		out[l.UserID] = l
	}
	return out, err
}

// UniqueUsername returns the name itself or, when another account carries it, the name with
// the first free number appended.
func (s *Store) UniqueUsername(name string, exceptID int64) string {
	taken := func(candidate string) bool {
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE username=? COLLATE NOCASE AND id<>?`, candidate, exceptID).Scan(&n)
		return n > 0
	}
	if !taken(name) {
		return name
	}
	for i := 2; ; i++ {
		if candidate := name + strconv.Itoa(i); !taken(candidate) {
			return candidate
		}
	}
}

// CreateLinkedUser adds an account of the identity provider together with its link.
func (s *Store) CreateLinkedUser(subject, username, displayName, email string) (User, error) {
	var id int64
	err := s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO users(kind, subject, username, display_name, email, created_at) VALUES('oidc',?,?,?,?,?)`,
			subject, s.UniqueUsername(username, 0), displayName, email, now())
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		_, err = tx.Exec(`INSERT INTO account_links(user_id, provider_id, subject, linked_at) VALUES(?,?,?,?)`, id, DefaultProvider, subject, now())
		return err
	})
	if err != nil {
		return User{}, err
	}
	return s.User(id)
}

// LinkLocalUser turns a local account into one of the identity provider. Its password, its
// second factor, its passkeys, its own rights and its sessions go: from now on the provider
// signs it in and the mappings give its rights.
func (s *Store) LinkLocalUser(userID int64, subject string) error {
	return s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE users SET kind='oidc', subject=?, password_hash='', rights='', totp_secret='', totp_enabled=0, totp_last_step=0
			WHERE id=? AND kind='local'`, subject, userID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrNotFound
		}
		for _, q := range []string{`DELETE FROM backup_codes WHERE user_id=?`, `DELETE FROM passkeys WHERE user_id=?`, `DELETE FROM sessions WHERE user_id=?`} {
			if _, err := tx.Exec(q, userID); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO account_links(user_id, provider_id, subject, linked_at) VALUES(?,?,?,?)`, userID, DefaultProvider, subject, now())
		return err
	})
}

// RelinkSubject replaces the key of a link that was made under an older scheme. The link
// stays with the same account.
func (s *Store) RelinkSubject(userID int64, subject string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE account_links SET subject=? WHERE user_id=?`, subject, userID); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE users SET subject=? WHERE id=?`, subject, userID)
		return err
	})
}

// UpdateLinkedUser takes over name and address from the identity provider.
func (s *Store) UpdateLinkedUser(id int64, username, displayName, email string) error {
	_, err := s.db.Exec(`UPDATE users SET username=?, display_name=?, email=? WHERE id=?`, s.UniqueUsername(username, id), displayName, email, id)
	return err
}

// SetOrphan marks an account of the identity provider as without access and ends its
// sessions. The time of the first mark stays, so a deletion period counts from there.
func (s *Store) SetOrphan(userID int64, reason string) error {
	return s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE account_links SET orphan_reason=?, orphaned_at=CASE WHEN orphaned_at=0 THEN ? ELSE orphaned_at END WHERE user_id=?`,
			reason, now(), userID); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM sessions WHERE user_id=?`, userID)
		return err
	})
}

// SetLinkGrants keeps the rights an account got at its last evaluation, as JSON, and reports
// whether they differ from the ones before.
func (s *Store) SetLinkGrants(userID int64, grants string) bool {
	var before string
	s.db.QueryRow(`SELECT grants FROM account_links WHERE user_id=?`, userID).Scan(&before)
	if before == grants {
		return false
	}
	s.db.Exec(`UPDATE account_links SET grants=? WHERE user_id=?`, grants, userID)
	return before != ""
}

// ClearOrphan takes the mark off an account that has access again.
func (s *Store) ClearOrphan(userID int64) error {
	_, err := s.db.Exec(`UPDATE account_links SET orphaned_at=0, orphan_reason='' WHERE user_id=? AND orphaned_at<>0`, userID)
	return err
}

// UnlinkedLocalByEmail lists the local accounts with this address that are not linked and
// do not hold full rights. The comparison ignores case.
func (s *Store) UnlinkedLocalByEmail(email string) ([]User, error) {
	return queryAll(s.db, scanUser, `SELECT `+userCols+` FROM users WHERE kind='local' AND rights<>'' AND email<>'' AND email=? COLLATE NOCASE
		AND id NOT IN (SELECT user_id FROM account_links)`, email)
}

// UpsertOIDCUser returns the account linked to the subject, updated with the given name and
// address, and creates it when there is none.
func (s *Store) UpsertOIDCUser(subject, username, displayName, email string) (User, error) {
	if a, err := s.LinkedAccountBySubject(subject); err == nil {
		if err := s.UpdateLinkedUser(a.User.ID, username, displayName, email); err != nil {
			return User{}, err
		}
		return s.User(a.User.ID)
	}
	return s.CreateLinkedUser(subject, username, displayName, email)
}

// SessionUsers lists the accounts of the identity provider that have a running session.
func (s *Store) SessionUsers() ([]LinkedAccount, error) {
	return queryAll(s.db, scanLinked, `SELECT `+prefixed(userCols, "u.")+`, `+linkCols+` FROM account_links l JOIN users u ON u.id=l.user_id
		WHERE l.provider_id=? AND u.id IN (SELECT user_id FROM sessions WHERE expiry>?)`, DefaultProvider, now())
}

// RoleMapping gives a right to everyone who holds a group or role of the identity provider.
type RoleMapping struct {
	ID         int64  `json:"id"`
	ClaimValue string `json:"claim_value"`
	Right      string `json:"right"`
	GroupID    *int64 `json:"group_id"`
	// A mapping bound to the directory follows its group or role by id; ClaimValue then holds
	// the current name or path. A missing target never grants anything.
	KCType    string `json:"kc_type"`
	KCID      string `json:"kc_id"`
	KCMissing bool   `json:"kc_missing"`
	// IncludeChildren lets a group path cover its subgroups.
	IncludeChildren bool `json:"include_children"`
	// Source tells whether the entry was picked from the directory or typed in.
	Source string `json:"source"`
}

// RoleMappings lists all mappings.
func (s *Store) RoleMappings() ([]RoleMapping, error) {
	return queryAll(s.db, func(r *sql.Rows) (RoleMapping, error) {
		var m RoleMapping
		err := r.Scan(&m.ID, &m.ClaimValue, &m.Right, &m.GroupID, &m.KCType, &m.KCID, &m.KCMissing, &m.IncludeChildren, &m.Source)
		return m, err
	}, `SELECT id, claim_value, right_name, group_id, kc_type, kc_id, kc_missing, include_children, source FROM role_mappings
		WHERE provider_id=? ORDER BY claim_value COLLATE NOCASE, right_name`, DefaultProvider)
}

// LinkRoleMapping records the directory entry of a mapping and its current name.
func (s *Store) LinkRoleMapping(id int64, kcType, kcID, claimValue string, missing bool) error {
	_, err := s.db.Exec(`UPDATE role_mappings SET kc_type=?, kc_id=?, claim_value=?, kc_missing=?, source=CASE WHEN ? THEN source ELSE 'directory' END WHERE id=?`,
		kcType, kcID, claimValue, missing, missing, id)
	return err
}

// AddRoleMapping inserts a mapping unless an identical one exists.
func (s *Store) AddRoleMapping(m RoleMapping) error {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM role_mappings WHERE claim_value=? AND kc_type=? AND kc_id=? AND right_name=? AND group_id IS ?`,
		m.ClaimValue, m.KCType, m.KCID, m.Right, m.GroupID).Scan(&n)
	if n > 0 {
		return nil
	}
	_, err := s.db.Exec(`INSERT INTO role_mappings(claim_value, right_name, group_id, kc_type, kc_id, include_children, source, provider_id) VALUES(?,?,?,?,?,?,?,?)`,
		m.ClaimValue, m.Right, m.GroupID, m.KCType, m.KCID, m.IncludeChildren, m.Source, DefaultProvider)
	return err
}

// DeleteRoleMapping removes a mapping.
func (s *Store) DeleteRoleMapping(id int64) error {
	_, err := s.db.Exec(`DELETE FROM role_mappings WHERE id=?`, id)
	return err
}
