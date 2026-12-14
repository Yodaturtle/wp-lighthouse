package store

import (
	"database/sql"
	"encoding/json"
	"strings"
)

// Activity is an entry of the activity log of a site: who did what in WordPress.
type Activity struct {
	ID       int64  `json:"id"`
	SiteID   string `json:"site_id"`
	SiteName string `json:"site_name"`
	// Seq is the number of the entry on the site; 0 for changes reported by older connectors.
	Seq        int64           `json:"seq"`
	Ref        string          `json:"-"`
	TS         int64           `json:"ts"`
	Kind       string          `json:"kind"`
	Cat        string          `json:"cat"`
	Actor      string          `json:"actor"`
	Via        string          `json:"via"`
	ObjectType string          `json:"object_type"`
	ObjectID   int64           `json:"object_id"`
	Object     string          `json:"object"`
	Data       json.RawMessage `json:"data"`
	// Diff: the site keeps a comparison of the changed text, fetched on request.
	Diff      bool  `json:"diff"`
	FetchedAt int64 `json:"fetched_at"`
	// GroupID is the group of the site as it is now; 0 when the site is gone.
	GroupID int64 `json:"-"`
}

// ActivityFilter narrows the activity log. Sites nil means all sites; an empty list none.
type ActivityFilter struct {
	Sites  []string
	Before int64 // entries with a smaller id
	After  int64 // entries with a larger id
	Since  int64
	Until  int64
	Cats   []string
	Actors []string
	Query  string
	Limit  int
	Offset int
	// Oldest lists the oldest entries first.
	Oldest bool
}

// AddActivity stores entries; an entry a site already delivered is not stored again. It returns
// the entries that were new, with their ids.
func (s *Store) AddActivity(entries []Activity) ([]Activity, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO site_activity(site_id,site_name,seq,ref,ts,kind,cat,actor,via,object_type,object_id,object,data,diff,fetched_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	fresh := []Activity{}
	at := now()
	for _, e := range entries {
		if len(e.Data) == 0 {
			e.Data = json.RawMessage("{}")
		}
		e.FetchedAt = at
		res, err := stmt.Exec(e.SiteID, e.SiteName, e.Seq, e.Ref, e.TS, e.Kind, e.Cat, e.Actor, e.Via, e.ObjectType, e.ObjectID, e.Object, string(e.Data), e.Diff, at)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}
		e.ID, _ = res.LastInsertId()
		fresh = append(fresh, e)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if len(fresh) > 0 {
		s.changed("activity")
	}
	return fresh, nil
}

// activityWhere builds the conditions of a filter. none says that no entry can match.
func activityWhere(f ActivityFilter) (where []string, args []any, none bool) {
	in := func(col string, values []string) {
		where = append(where, col+" IN (?"+strings.Repeat(",?", len(values)-1)+")")
		for _, v := range values {
			args = append(args, v)
		}
	}
	if f.Sites != nil {
		if len(f.Sites) == 0 {
			return nil, nil, true
		}
		in("a.site_id", f.Sites)
	}
	if len(f.Cats) > 0 {
		in("a.cat", f.Cats)
	}
	if len(f.Actors) > 0 {
		in("a.actor", f.Actors)
	}
	add := func(cond string, v any) {
		where = append(where, cond)
		args = append(args, v)
	}
	if f.Before > 0 {
		add("a.id < ?", f.Before)
	}
	if f.After > 0 {
		add("a.id > ?", f.After)
	}
	if f.Since > 0 {
		add("a.ts >= ?", f.Since)
	}
	if f.Until > 0 {
		add("a.ts < ?", f.Until)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.ToLower(q)) + "%"
		where = append(where, `(LOWER(a.object) LIKE ? ESCAPE '\' OR LOWER(a.actor) LIKE ? ESCAPE '\' OR LOWER(a.data) LIKE ? ESCAPE '\' OR LOWER(a.site_name) LIKE ? ESCAPE '\' OR a.kind LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like)
	}
	return where, args, false
}

// ActivityCount counts the entries a filter selects.
func (s *Store) ActivityCount(f ActivityFilter) (int, error) {
	where, args, none := activityWhere(f)
	if none {
		return 0, nil
	}
	query := `SELECT COUNT(*) FROM site_activity a`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	var n int
	err := s.db.QueryRow(query, args...).Scan(&n)
	return n, err
}

// ActivityTimes returns the times of the entries of the given sites since a point in time.
func (s *Store) ActivityTimes(sites []string, since int64) ([]int64, error) {
	if len(sites) == 0 {
		return nil, nil
	}
	marks := strings.TrimSuffix(strings.Repeat("?,", len(sites)), ",")
	args := []any{since}
	for _, id := range sites {
		args = append(args, id)
	}
	rows, err := s.db.Query(`SELECT ts FROM site_activity WHERE ts >= ? AND site_id IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var ts int64
		if err := rows.Scan(&ts); err != nil {
			return nil, err
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}

// ActivityList returns entries of the activity log, newest first unless the filter says otherwise.
func (s *Store) ActivityList(f ActivityFilter) ([]Activity, error) {
	where, args, none := activityWhere(f)
	if none {
		return []Activity{}, nil
	}
	query := `SELECT a.id,a.site_id,COALESCE(si.name,a.site_name),a.seq,a.ref,a.ts,a.kind,a.cat,a.actor,a.via,a.object_type,a.object_id,a.object,a.data,a.diff,a.fetched_at,COALESCE(si.group_id,0)
		FROM site_activity a LEFT JOIN sites si ON si.id = a.site_id`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	if f.Oldest {
		query += " ORDER BY a.id ASC"
	} else {
		query += " ORDER BY a.id DESC"
	}
	if f.Limit <= 0 {
		f.Limit = 500
	}
	query += " LIMIT ? OFFSET ?"
	args = append(args, f.Limit, max(f.Offset, 0))
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var e Activity
		var data string
		if err := rows.Scan(&e.ID, &e.SiteID, &e.SiteName, &e.Seq, &e.Ref, &e.TS, &e.Kind, &e.Cat, &e.Actor, &e.Via, &e.ObjectType, &e.ObjectID, &e.Object, &data, &e.Diff, &e.FetchedAt, &e.GroupID); err != nil {
			return nil, err
		}
		e.Data = json.RawMessage(data)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ActivityEntry returns one entry.
func (s *Store) ActivityEntry(id int64) (Activity, error) {
	list, err := s.ActivityList(ActivityFilter{After: id - 1, Before: id + 1, Limit: 1})
	if err != nil {
		return Activity{}, err
	}
	if len(list) == 0 {
		return Activity{}, sql.ErrNoRows
	}
	return list[0], nil
}

// ActivityActors returns the accounts named in the activity of the given sites (nil: all), sorted.
func (s *Store) ActivityActors(sites []string) ([]string, error) {
	query, args := `SELECT DISTINCT actor FROM site_activity WHERE actor <> ''`, []any{}
	if sites != nil {
		if len(sites) == 0 {
			return []string{}, nil
		}
		query += " AND site_id IN (?" + strings.Repeat(",?", len(sites)-1) + ")"
		for _, id := range sites {
			args = append(args, id)
		}
	}
	query += " ORDER BY actor COLLATE NOCASE LIMIT 1000"
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// LastActivityID is the id of the newest entry of all sites.
func (s *Store) LastActivityID() int64 {
	var id int64
	s.db.QueryRow(`SELECT COALESCE(MAX(id),0) FROM site_activity`).Scan(&id)
	return id
}

// PruneActivity deletes the entries from before the given time.
func (s *Store) PruneActivity(before int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM site_activity WHERE ts < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ActivityState is how far the activity of a site was fetched.
type ActivityState struct {
	Seq       int64  `json:"seq"`
	Head      int64  `json:"head"`
	FetchedAt int64  `json:"fetched_at"`
	Error     string `json:"error"`
}

// ActivityStateOf returns how far the activity of a site was fetched.
func (s *Store) ActivityStateOf(siteID string) ActivityState {
	var st ActivityState
	s.db.QueryRow(`SELECT seq,head,fetched_at,error FROM site_activity_state WHERE site_id=?`, siteID).Scan(&st.Seq, &st.Head, &st.FetchedAt, &st.Error)
	return st
}

// SetActivityHead notes the newest entry a site said it has.
func (s *Store) SetActivityHead(siteID string, head int64) error {
	_, err := s.db.Exec(`INSERT INTO site_activity_state(site_id,head) VALUES(?,?)
		ON CONFLICT(site_id) DO UPDATE SET head=excluded.head`, siteID, head)
	return err
}

// SetActivityFetched notes up to which entry the activity of a site was fetched, and the error
// of the last attempt.
func (s *Store) SetActivityFetched(siteID string, seq, head int64, fetchErr string) error {
	_, err := s.db.Exec(`INSERT INTO site_activity_state(site_id,seq,head,fetched_at,error) VALUES(?,?,?,?,?)
		ON CONFLICT(site_id) DO UPDATE SET seq=excluded.seq, head=MAX(head, excluded.head), fetched_at=excluded.fetched_at, error=excluded.error`,
		siteID, seq, head, now(), fetchErr)
	return err
}

// SetActivityError notes that fetching the activity of a site failed.
func (s *Store) SetActivityError(siteID, fetchErr string) error {
	_, err := s.db.Exec(`INSERT INTO site_activity_state(site_id,error) VALUES(?,?)
		ON CONFLICT(site_id) DO UPDATE SET error=excluded.error`, siteID, fetchErr)
	return err
}

// ActivityRule turns activity into notifications.
type ActivityRule struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	// Scope: all sites, the sites of some groups, or some sites.
	Scope  string   `json:"scope"`
	Groups []int64  `json:"groups"`
	Sites  []string `json:"sites"`
	// Cats are the areas; empty means all.
	Cats []string `json:"cats"`
	// UsersMode: "" every account, "only" the listed ones, "except" all but them.
	UsersMode string   `json:"users_mode"`
	Users     []string `json:"users"`
	// SkipLighthouse leaves out what was done in sessions opened from Lighthouse.
	SkipLighthouse bool `json:"skip_lighthouse"`
	// Delivery: "now" (notification and mail), "bell" (notification only), "daily" (summary by mail).
	Delivery string `json:"delivery"`
	Hour     int    `json:"hour"`
	// Recipients are addresses; empty: the recipients of the notifications.
	Recipients string `json:"recipients"`
	DigestFrom int64  `json:"-"`
	DigestAt   int64  `json:"digest_at"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  int64  `json:"created_at"`
	// GroupID is the group the rule belongs to; 0 for a central rule.
	GroupID int64 `json:"group_id"`
}

const ruleColumns = `id,name,enabled,scope,groups,sites,cats,users_mode,users,skip_lighthouse,delivery,hour,recipients,digest_from,digest_at,created_by,created_at,group_id`

func scanRule(sc interface{ Scan(...any) error }) (ActivityRule, error) {
	var r ActivityRule
	var groups, sites, cats, users string
	if err := sc.Scan(&r.ID, &r.Name, &r.Enabled, &r.Scope, &groups, &sites, &cats, &r.UsersMode, &users, &r.SkipLighthouse, &r.Delivery, &r.Hour, &r.Recipients, &r.DigestFrom, &r.DigestAt, &r.CreatedBy, &r.CreatedAt, &r.GroupID); err != nil {
		return r, err
	}
	json.Unmarshal([]byte(groups), &r.Groups)
	json.Unmarshal([]byte(sites), &r.Sites)
	json.Unmarshal([]byte(cats), &r.Cats)
	json.Unmarshal([]byte(users), &r.Users)
	if r.Groups == nil {
		r.Groups = []int64{}
	}
	if r.Sites == nil {
		r.Sites = []string{}
	}
	if r.Cats == nil {
		r.Cats = []string{}
	}
	if r.Users == nil {
		r.Users = []string{}
	}
	return r, nil
}

// ActivityRules returns all rules, in the order they were created.
func (s *Store) ActivityRules() ([]ActivityRule, error) {
	rows, err := s.db.Query(`SELECT ` + ruleColumns + ` FROM activity_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ActivityRule{}
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActivityRuleByID returns one rule.
func (s *Store) ActivityRuleByID(id int64) (ActivityRule, error) {
	return scanRule(s.db.QueryRow(`SELECT `+ruleColumns+` FROM activity_rules WHERE id=?`, id))
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// SaveActivityRule creates a rule (id 0) or changes one; it returns the id.
func (s *Store) SaveActivityRule(r ActivityRule) (int64, error) {
	if r.ID == 0 {
		res, err := s.db.Exec(`INSERT INTO activity_rules(name,enabled,scope,groups,sites,cats,users_mode,users,skip_lighthouse,delivery,hour,recipients,digest_from,digest_at,created_by,created_at,group_id)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.Name, r.Enabled, r.Scope, jsonText(r.Groups), jsonText(r.Sites), jsonText(r.Cats), r.UsersMode, jsonText(r.Users), r.SkipLighthouse,
			r.Delivery, r.Hour, r.Recipients, r.DigestFrom, r.DigestAt, r.CreatedBy, now(), r.GroupID)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.db.Exec(`UPDATE activity_rules SET name=?,enabled=?,scope=?,groups=?,sites=?,cats=?,users_mode=?,users=?,skip_lighthouse=?,delivery=?,hour=?,recipients=?,group_id=? WHERE id=?`,
		r.Name, r.Enabled, r.Scope, jsonText(r.Groups), jsonText(r.Sites), jsonText(r.Cats), r.UsersMode, jsonText(r.Users), r.SkipLighthouse, r.Delivery, r.Hour, r.Recipients, r.GroupID, r.ID)
	return r.ID, err
}

// SetRuleDigest notes up to which entry a daily summary went out, and when.
func (s *Store) SetRuleDigest(id, from, at int64) error {
	_, err := s.db.Exec(`UPDATE activity_rules SET digest_from=?, digest_at=? WHERE id=?`, from, at, id)
	return err
}

// DeleteActivityRule removes a rule.
func (s *Store) DeleteActivityRule(id int64) error {
	_, err := s.db.Exec(`DELETE FROM activity_rules WHERE id=?`, id)
	if err == nil {
		s.db.Exec(`DELETE FROM activity_rule_remote WHERE rule_id=?`, id)
	}
	return err
}

// RuleRemoteSeq tells up to which entry the daily summary of a rule covered a site of a coupled
// instance; ok is false while it never did.
func (s *Store) RuleRemoteSeq(ruleID int64, siteID string) (seq int64, ok bool) {
	err := s.db.QueryRow(`SELECT seq FROM activity_rule_remote WHERE rule_id=? AND site_id=?`, ruleID, siteID).Scan(&seq)
	return seq, err == nil
}

// SetRuleRemoteSeq notes up to which entry the daily summary of a rule covered a site of a
// coupled instance.
func (s *Store) SetRuleRemoteSeq(ruleID int64, siteID string, seq int64) error {
	_, err := s.db.Exec(`INSERT INTO activity_rule_remote(rule_id,site_id,seq) VALUES(?,?,?)
		ON CONFLICT(rule_id,site_id) DO UPDATE SET seq=excluded.seq`, ruleID, siteID, seq)
	return err
}

// ResetActivityState forgets how far the activity of a site was fetched.
func (s *Store) ResetActivityState(siteID string) error {
	_, err := s.db.Exec(`DELETE FROM site_activity_state WHERE site_id=?`, siteID)
	return err
}
