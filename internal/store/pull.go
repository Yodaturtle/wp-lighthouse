package store

import "database/sql"

// TouchPoll records that a site in pull mode asked for work.
func (s *Store) TouchPoll(id string) {
	t := now()
	s.db.Exec(`UPDATE sites SET last_poll_at=?, last_seen_at=? WHERE id=?`, t, t, id)
}

// SetSiteMode stores the delivery mode the connector reported.
func (s *Store) SetSiteMode(id, mode string) {
	s.db.Exec(`UPDATE sites SET site_mode=? WHERE id=?`, mode, id)
}

// ClaimPullItem hands out the next queued item of a site in pull mode. The nonce of the signed
// command is stored with it, so the answer can be matched later. Only one item per site runs at a time.
func (s *Store) ClaimPullItem(siteID, nonce string) (JobItem, bool) {
	var item JobItem
	err := s.tx(func(tx *sql.Tx) error {
		row := tx.QueryRow(`SELECT `+itemCols+` FROM job_items WHERE status='queued' AND site_id=?
			AND NOT EXISTS (SELECT 1 FROM job_items r WHERE r.site_id=? AND r.status='running') ORDER BY id LIMIT 1`, siteID, siteID)
		if err := row.Scan(&item.ID, &item.JobID, &item.SiteID, &item.SiteName, &item.Command, &item.Args, &item.Label, &item.Status, &item.Message, &item.StartedAt, &item.FinishedAt); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE job_items SET status='running', started_at=?, nonce=? WHERE id=?`, now(), nonce, item.ID)
		return err
	})
	if err == nil {
		s.changed("jobs")
	}
	return item, err == nil
}

// SetItemNonce stores the nonce of the command sent for an item.
func (s *Store) SetItemNonce(id int64, nonce string) {
	s.db.Exec(`UPDATE job_items SET nonce=? WHERE id=?`, nonce, id)
}

// PullItemByNonce finds the item a site answers: a running one, or one that was cancelled after
// the site had the command.
func (s *Store) PullItemByNonce(siteID, nonce string) (JobItem, error) {
	return one(queryAll(s.db, scanItem, `SELECT `+itemCols+` FROM job_items WHERE site_id=? AND nonce=? AND status IN ('running','cancelled')`, siteID, nonce))
}

// StalePullItems lists items of pull sites that waited too long to be fetched or answered.
func (s *Store) StalePullItems(queuedBefore, runningBefore int64) ([]JobItem, error) {
	return queryAll(s.db, scanItem, `SELECT `+itemCols+` FROM job_items WHERE
		(status='queued' AND site_id IN (SELECT id FROM sites WHERE mode='pull' AND remote_id=0)
		 AND job_id IN (SELECT id FROM jobs WHERE created_at<?))
		OR (status='running' AND nonce<>'' AND started_at<?)`, queuedBefore, runningBefore)
}
