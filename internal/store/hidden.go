package store

import (
	"database/sql"
	"strconv"
)

// Kinds of hidden items.
const (
	HiddenGroup = "group"
	HiddenSite  = "site"
)

// HiddenItem is a group or site an account has hidden, with its current name.
type HiddenItem struct {
	Kind      string `json:"kind"`
	Ref       string `json:"ref"`
	Name      string `json:"name"`
	GroupName string `json:"group_name,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// HiddenOf returns the groups and sites an account has hidden.
func (s *Store) HiddenOf(userID int64) (groups map[int64]bool, sites map[string]bool) {
	groups, sites = map[int64]bool{}, map[string]bool{}
	rows, err := s.db.Query(`SELECT kind, ref FROM hidden_items WHERE user_id=?`, userID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var kind, ref string
		if rows.Scan(&kind, &ref) != nil {
			continue
		}
		switch kind {
		case HiddenGroup:
			if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
				groups[id] = true
			}
		case HiddenSite:
			sites[ref] = true
		}
	}
	return
}

// HiddenByUser returns the hidden groups and sites of every account that has hidden something.
func (s *Store) HiddenByUser() (map[int64]map[int64]bool, map[int64]map[string]bool) {
	groups, sites := map[int64]map[int64]bool{}, map[int64]map[string]bool{}
	rows, err := s.db.Query(`SELECT user_id, kind, ref FROM hidden_items`)
	if err != nil {
		return groups, sites
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		var kind, ref string
		if rows.Scan(&uid, &kind, &ref) != nil {
			continue
		}
		switch kind {
		case HiddenGroup:
			if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
				if groups[uid] == nil {
					groups[uid] = map[int64]bool{}
				}
				groups[uid][id] = true
			}
		case HiddenSite:
			if sites[uid] == nil {
				sites[uid] = map[string]bool{}
			}
			sites[uid][ref] = true
		}
	}
	return groups, sites
}

// HiddenList lists what an account has hidden, with the current names. Entries whose group or
// site no longer exists are left out.
func (s *Store) HiddenList(userID int64) ([]HiddenItem, error) {
	return queryAll(s.db, func(r *sql.Rows) (HiddenItem, error) {
		var it HiddenItem
		err := r.Scan(&it.Kind, &it.Ref, &it.Name, &it.GroupName, &it.CreatedAt)
		return it, err
	}, `SELECT h.kind, h.ref, g.name, '', h.created_at FROM hidden_items h JOIN site_groups g ON h.kind='group' AND CAST(g.id AS TEXT)=h.ref WHERE h.user_id=?
		UNION ALL
		SELECT h.kind, h.ref, s.name, COALESCE(g.name, ''), h.created_at FROM hidden_items h JOIN sites s ON h.kind='site' AND s.id=h.ref LEFT JOIN site_groups g ON g.id=s.group_id WHERE h.user_id=?
		ORDER BY 3 COLLATE NOCASE`, userID, userID)
}

// SetHidden hides an item for an account or shows it again, and reports whether that changed anything.
func (s *Store) SetHidden(userID int64, kind, ref string, hidden bool) bool {
	changed := s.setHidden(userID, kind, ref, hidden)
	if changed {
		// Open windows read their lists again.
		s.changed("sites")
		s.changed("jobs")
		s.changed("notifications")
	}
	return changed
}

func (s *Store) setHidden(userID int64, kind, ref string, hidden bool) bool {
	if hidden {
		res, err := s.db.Exec(`INSERT OR IGNORE INTO hidden_items(user_id, kind, ref, created_at) VALUES(?,?,?,?)`, userID, kind, ref, now())
		if err != nil {
			return false
		}
		n, _ := res.RowsAffected()
		return n > 0
	}
	res, err := s.db.Exec(`DELETE FROM hidden_items WHERE user_id=? AND kind=? AND ref=?`, userID, kind, ref)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// LinkGrants returns the rights every linked account got at its last evaluation, as JSON.
func (s *Store) LinkGrants() map[int64]string {
	out := map[int64]string{}
	rows, err := s.db.Query(`SELECT user_id, grants FROM account_links`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		var g string
		if rows.Scan(&uid, &g) == nil {
			out[uid] = g
		}
	}
	return out
}
