package store

// Notification is something Lighthouse tells its users under the bell.
type Notification struct {
	ID       int64  `json:"id"`
	TS       int64  `json:"ts"`
	Event    string `json:"event"`
	Level    string `json:"level"`
	SiteID   string `json:"site_id"`
	SiteName string `json:"site_name"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	Actor    string `json:"actor"`
	Ref      string `json:"-"`
	// GroupID is the group of the site as it is now; 0 when there is no site or it is gone.
	// Without a site it is the group the notification is about, if exactly one.
	GroupID int64 `json:"-"`
}

// AddNotification stores a notification. One with a ref the site already has is not stored
// again; the result tells whether it was new.
func (s *Store) AddNotification(n Notification) (int64, bool, error) {
	if n.TS == 0 {
		n.TS = now()
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO notifications(ts,event,level,site_id,site_name,subject,body,actor,ref,group_ref) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		n.TS, n.Event, n.Level, n.SiteID, n.SiteName, n.Subject, n.Body, n.Actor, n.Ref, n.GroupID)
	if err != nil {
		return 0, false, err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return 0, false, nil
	}
	id, _ := res.LastInsertId()
	s.changed("notifications")
	return id, true, nil
}

// Notifications returns the newest notifications, newest first, optionally of one site.
func (s *Store) Notifications(siteID string, limit int) ([]Notification, error) {
	query := `SELECT n.id,n.ts,n.event,n.level,n.site_id,n.site_name,n.subject,n.body,n.actor,CASE WHEN n.site_id <> '' THEN COALESCE(si.group_id,0) ELSE n.group_ref END
		FROM notifications n LEFT JOIN sites si ON si.id = n.site_id`
	args := []any{}
	if siteID != "" {
		query += ` WHERE n.site_id = ?`
		args = append(args, siteID)
	}
	query += ` ORDER BY n.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.TS, &n.Event, &n.Level, &n.SiteID, &n.SiteName, &n.Subject, &n.Body, &n.Actor, &n.GroupID); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// NotificationsSeen is the notification up to which an account has seen them.
func (s *Store) NotificationsSeen(userID int64) int64 {
	var id int64
	s.db.QueryRow(`SELECT seen_id FROM notification_seen WHERE user_id=?`, userID).Scan(&id)
	return id
}

// SetNotificationsSeen notes up to which notification an account has seen them. It never goes back.
func (s *Store) SetNotificationsSeen(userID, id int64) error {
	_, err := s.db.Exec(`INSERT INTO notification_seen(user_id,seen_id) VALUES(?,?)
		ON CONFLICT(user_id) DO UPDATE SET seen_id = MAX(seen_id, excluded.seen_id)`, userID, id)
	return err
}

// PruneNotifications deletes the notifications from before the given time.
func (s *Store) PruneNotifications(before int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM notifications WHERE ts < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
