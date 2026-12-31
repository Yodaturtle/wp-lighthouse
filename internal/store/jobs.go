package store

import (
	"database/sql"
	"strings"
)

// Job is one administrative action that fans out to one or more sites.
type Job struct {
	ID         int64  `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  int64  `json:"created_at"`
	FinishedAt int64  `json:"finished_at"`
	Total      int    `json:"total"`
	OK         int    `json:"ok"`
	Failed     int    `json:"failed"`
	Open       int    `json:"open"`
	// Dismissed: failed parts somebody set aside; they no longer count as failed.
	Dismissed int `json:"dismissed"`
	// Cancelled: parts somebody ended before they were through.
	Cancelled int       `json:"cancelled"`
	Items     []JobItem `json:"items,omitempty"`
}

// JobItem is the part of a job that targets a single site.
type JobItem struct {
	ID         int64  `json:"id"`
	JobID      int64  `json:"job_id"`
	SiteID     string `json:"site_id"`
	SiteName   string `json:"site_name"`
	Command    string `json:"command"`
	Args       string `json:"-"`
	Label      string `json:"label"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	// Chained marks a step of a sequence on one site: the steps after a failed one are not
	// carried out, and a failed step is not repeated on its own.
	Chained bool `json:"chained,omitempty"`
	// AnswerUntil: the site has the command and its result is waited for until then.
	AnswerUntil int64 `json:"answer_until,omitempty"`
}

// chainMark is how the arguments of an item name the sequence it belongs to.
const chainMark = `"_chain":"`

// FinalReport is the command of the inventory that closes the work of a job on a site. It
// belongs to the job, so the job is finished only when the inventory is in, but it does not
// count as a part of its own: totals and results speak about the actual changes.
const FinalReport = "final.report"

const jobCols = `j.id, j.kind, j.title, j.created_by, j.created_at, j.finished_at,
 (SELECT COUNT(*) FROM job_items i WHERE i.job_id=j.id AND i.command<>'final.report'),
 (SELECT COUNT(*) FROM job_items i WHERE i.job_id=j.id AND i.status='ok' AND i.command<>'final.report'),
 (SELECT COUNT(*) FROM job_items i WHERE i.job_id=j.id AND i.status='failed' AND i.command<>'final.report'),
 (SELECT COUNT(*) FROM job_items i WHERE i.job_id=j.id AND i.status IN ('queued','running')),
 (SELECT COUNT(*) FROM job_items i WHERE i.job_id=j.id AND i.status='dismissed' AND i.command<>'final.report'),
 (SELECT COUNT(*) FROM job_items i WHERE i.job_id=j.id AND i.status='cancelled' AND i.command<>'final.report')`

func scanJob(r *sql.Rows) (Job, error) {
	var j Job
	err := r.Scan(&j.ID, &j.Kind, &j.Title, &j.CreatedBy, &j.CreatedAt, &j.FinishedAt, &j.Total, &j.OK, &j.Failed, &j.Open, &j.Dismissed, &j.Cancelled)
	return j, err
}

func scanItem(r *sql.Rows) (JobItem, error) {
	var i JobItem
	err := r.Scan(&i.ID, &i.JobID, &i.SiteID, &i.SiteName, &i.Command, &i.Args, &i.Label, &i.Status, &i.Message, &i.StartedAt, &i.FinishedAt)
	i.Chained = strings.Contains(i.Args, chainMark)
	return i, err
}

// SkipChain marks the steps of a sequence that have not started yet as skipped. chain is the
// generated name of the sequence; it is looked for as it stands in the stored arguments.
func (s *Store) SkipChain(jobID int64, siteID, chain, message string) {
	if chain == "" || strings.ContainsAny(chain, `"\`) {
		return
	}
	if res, err := s.db.Exec(`UPDATE job_items SET status='skipped', message=?, finished_at=? WHERE job_id=? AND site_id=? AND status='queued' AND instr(args, ?)>0`,
		message, now(), jobID, siteID, chainMark+chain+`"`); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.changed("jobs")
		}
	}
}

// AddJobItem appends an item to a job that is still running. It is placed before the closing
// inventory of its site, so that the inventory shows the state after it.
func (s *Store) AddJobItem(jobID int64, item JobItem) error {
	return s.tx(func(tx *sql.Tx) error {
		// The closing inventory of the site, if it still waits, moves behind the new item.
		var closingID int64
		var closingArgs, closingLabel string
		err := tx.QueryRow(`SELECT id, args, label FROM job_items WHERE job_id=? AND site_id=? AND command=? AND status='queued'`, jobID, item.SiteID, FinalReport).Scan(&closingID, &closingArgs, &closingLabel)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO job_items(job_id, site_id, site_name, command, args, label) VALUES(?,?,?,?,?,?)`, jobID, item.SiteID, item.SiteName, item.Command, item.Args, item.Label); err != nil {
			return err
		}
		if closingID != 0 {
			if _, err := tx.Exec(`DELETE FROM job_items WHERE id=?`, closingID); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO job_items(job_id, site_id, site_name, command, args, label) VALUES(?,?,?,?,?,?)`, jobID, item.SiteID, item.SiteName, FinalReport, closingArgs, closingLabel); err != nil {
				return err
			}
		}
		return nil
	})
}

const itemCols = `id, job_id, site_id, site_name, command, args, label, status, message, started_at, finished_at`

// CreateJob inserts a job together with its items.
func (s *Store) CreateJob(kind, title, createdBy string, items []JobItem) (int64, error) {
	var id int64
	err := s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO jobs(kind,title,created_by,created_at) VALUES(?,?,?,?)`, kind, title, createdBy, now())
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		for _, it := range items {
			if _, err := tx.Exec(`INSERT INTO job_items(job_id,site_id,site_name,command,args,label) VALUES(?,?,?,?,?,?)`,
				id, it.SiteID, it.SiteName, it.Command, it.Args, it.Label); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.changed("jobs")
	}
	return id, err
}

// JobsFinishedSince lists the jobs finished at or after ts, newest first.
func (s *Store) JobsFinishedSince(ts int64, limit int) ([]Job, error) {
	return queryAll(s.db, scanJob, `SELECT `+jobCols+` FROM jobs j WHERE j.finished_at>=? ORDER BY j.finished_at DESC, j.id DESC LIMIT ?`, ts, limit)
}

// SetItemProgress notes how far a running item has come, for the live view.
func (s *Store) SetItemProgress(id int64, message string) {
	if res, err := s.db.Exec(`UPDATE job_items SET message=? WHERE id=? AND status='running' AND message<>?`, message, id, message); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.changed("jobs")
		}
	}
}

// Jobs lists the most recent jobs.
func (s *Store) Jobs(limit int) ([]Job, error) {
	return queryAll(s.db, scanJob, `SELECT `+jobCols+` FROM jobs j ORDER BY j.id DESC LIMIT ?`, limit)
}

// Job loads a job with its items.
func (s *Store) Job(id int64) (Job, error) {
	j, err := one(queryAll(s.db, scanJob, `SELECT `+jobCols+` FROM jobs j WHERE j.id=?`, id))
	if err != nil {
		return j, err
	}
	j.Items, err = queryAll(s.db, scanItem, `SELECT `+itemCols+` FROM job_items WHERE job_id=? ORDER BY id`, id)
	return j, err
}

// WithItems fills in the items of several jobs with one statement.
func (s *Store) WithItems(jobs []Job) error {
	if len(jobs) == 0 {
		return nil
	}
	at := make(map[int64]int, len(jobs))
	marks := make([]string, len(jobs))
	args := make([]any, len(jobs))
	for i := range jobs {
		at[jobs[i].ID], marks[i], args[i] = i, "?", jobs[i].ID
		jobs[i].Items = []JobItem{}
	}
	items, err := queryAll(s.db, scanItem, `SELECT `+itemCols+` FROM job_items WHERE job_id IN (`+strings.Join(marks, ",")+`) ORDER BY id`, args...)
	if err != nil {
		return err
	}
	for _, it := range items {
		i := at[it.JobID]
		jobs[i].Items = append(jobs[i].Items, it)
	}
	return nil
}

// OpenJobs lists the jobs that are not finished yet, with their items.
func (s *Store) OpenJobs() ([]Job, error) {
	jobs, err := queryAll(s.db, scanJob, `SELECT `+jobCols+` FROM jobs j WHERE j.finished_at=0 ORDER BY j.id`)
	if err != nil {
		return nil, err
	}
	return jobs, s.WithItems(jobs)
}

// ClaimNextItem atomically takes the oldest queued item whose site has no running item,
// so a site never executes two commands at the same time.
func (s *Store) ClaimNextItem() (JobItem, bool) {
	var item JobItem
	err := s.tx(func(tx *sql.Tx) error {
		// Items of sites in pull mode are handed out when the site polls, not by the workers.
		row := tx.QueryRow(`SELECT ` + itemCols + ` FROM job_items WHERE status='queued'
			AND site_id NOT IN (SELECT site_id FROM job_items WHERE status='running')
			AND site_id NOT IN (SELECT id FROM sites WHERE mode='pull' AND remote_id=0) ORDER BY id LIMIT 1`)
		if err := row.Scan(&item.ID, &item.JobID, &item.SiteID, &item.SiteName, &item.Command, &item.Args, &item.Label, &item.Status, &item.Message, &item.StartedAt, &item.FinishedAt); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE job_items SET status='running', started_at=? WHERE id=?`, now(), item.ID)
		return err
	})
	if err == nil {
		s.changed("jobs")
	}
	return item, err == nil
}

// FinishItem stores the result of an item and closes the job when it was the last one.
func (s *Store) FinishItem(id, jobID int64, status, message string) {
	s.db.Exec(`UPDATE job_items SET status=?, message=?, finished_at=? WHERE id=? AND status IN ('queued','running')`, status, message, now(), id)
	s.closeJob(jobID)
	s.changed("jobs")
}

// EndItem finishes an item that is still in the given state and reports whether it was.
func (s *Store) EndItem(id, jobID int64, from, status, message string) bool {
	res, err := s.db.Exec(`UPDATE job_items SET status=?, message=?, finished_at=? WHERE id=? AND status=?`, status, message, now(), id, from)
	if err != nil {
		return false
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false
	}
	s.closeJob(jobID)
	s.changed("jobs")
	return true
}

// CorrectItem replaces the note of a cancelled item by the result its site reported afterwards.
func (s *Store) CorrectItem(id int64, status, message string) {
	s.db.Exec(`UPDATE job_items SET status=?, message=?, finished_at=? WHERE id=? AND status='cancelled'`, status, message, now(), id)
	s.changed("jobs")
}

// ItemRunning reports whether an item is in work.
func (s *Store) ItemRunning(id int64) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM job_items WHERE id=? AND status='running'`, id).Scan(&n)
	return n == 1
}

// closeJob marks a job as finished once none of its items waits or runs.
func (s *Store) closeJob(jobID int64) {
	s.db.Exec(`UPDATE jobs SET finished_at=? WHERE id=? AND NOT EXISTS (SELECT 1 FROM job_items WHERE job_id=? AND status IN ('queued','running'))`, now(), jobID, jobID)
}

// SiteHistoryEntry is one part of a job that concerned a given site.
type SiteHistoryEntry struct {
	JobID      int64  `json:"job_id"`
	JobTitle   string `json:"job_title"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  int64  `json:"created_at"`
	Label      string `json:"label"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	FinishedAt int64  `json:"finished_at"`
}

// SiteHistory lists the newest job parts of a site.
func (s *Store) SiteHistory(siteID string, limit int) ([]SiteHistoryEntry, error) {
	return queryAll(s.db, func(r *sql.Rows) (SiteHistoryEntry, error) {
		var e SiteHistoryEntry
		err := r.Scan(&e.JobID, &e.JobTitle, &e.CreatedBy, &e.CreatedAt, &e.Label, &e.Status, &e.Message, &e.FinishedAt)
		return e, err
	}, `SELECT j.id, j.title, j.created_by, j.created_at, i.label, i.status, i.message, i.finished_at
		FROM job_items i JOIN jobs j ON j.id=i.job_id WHERE i.site_id=? AND i.command<>'final.report' ORDER BY i.id DESC LIMIT ?`, siteID, limit)
}

// ClaimJobNotification reports whether the finished job still needs its notification and marks it as handled.
func (s *Store) ClaimJobNotification(jobID int64) bool {
	res, err := s.db.Exec(`UPDATE jobs SET notified=1 WHERE id=? AND finished_at>0 AND notified=0`, jobID)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n == 1
}

// DismissFailed sets the failed parts of a finished job aside.
func (s *Store) DismissFailed(jobID int64) (int64, error) {
	res, err := s.db.Exec(`UPDATE job_items SET status='dismissed' WHERE job_id=? AND status='failed'`, jobID)
	if err != nil {
		return 0, err
	}
	s.changed("jobs")
	return res.RowsAffected()
}

// RequeueFailed puts the failed and cancelled items of a job back into the queue.
func (s *Store) RequeueFailed(jobID int64) (int64, error) {
	// The closing inventory of a site runs again after the repeated parts; one that failed itself is repeated too.
	s.db.Exec(`UPDATE job_items SET status='queued', message='', started_at=0, finished_at=0 WHERE job_id=? AND command='final.report'
		AND (status IN ('failed','cancelled') OR site_id IN (SELECT site_id FROM job_items WHERE job_id=? AND status IN ('failed','cancelled') AND command<>'final.report' AND instr(args, ?)=0))`, jobID, jobID, chainMark)
	// A failed step of a sequence is not repeated on its own; the sequence is planned anew instead.
	res, err := s.db.Exec(`UPDATE job_items SET status='queued', message='', started_at=0, finished_at=0 WHERE job_id=? AND status IN ('failed','cancelled') AND instr(args, ?)=0`, jobID, chainMark)
	if err != nil {
		return 0, err
	}
	// A job in which nothing waits again stays finished.
	s.db.Exec(`UPDATE jobs SET finished_at=0, notified=0 WHERE id=? AND EXISTS (SELECT 1 FROM job_items WHERE job_id=? AND status='queued')`, jobID, jobID)
	s.changed("jobs")
	return res.RowsAffected()
}

// ResetRunningItems ends the items that were running during a restart. Where the site already has
// the command, the item counts as cancelled: its result, should it come, still replaces the note.
func (s *Store) ResetRunningItems(message, sent string) {
	s.db.Exec(`UPDATE job_items SET status='cancelled', message=?, finished_at=? WHERE status='running' AND nonce<>''`, sent, now())
	s.db.Exec(`UPDATE job_items SET status='failed', message=?, finished_at=? WHERE status='running' AND nonce=''`, message, now())
	s.db.Exec(`UPDATE jobs SET finished_at=? WHERE finished_at=0 AND NOT EXISTS (SELECT 1 FROM job_items WHERE job_id=jobs.id AND status IN ('queued','running'))`, now())
	s.changed("jobs")
}

// SkipBrokenChains marks the steps of a sequence as skipped that still wait although a step
// before them failed, as after a restart in the middle of a sequence.
func (s *Store) SkipBrokenChains(message string) {
	s.db.Exec(`UPDATE job_items SET status='skipped', message=?, finished_at=? WHERE status='queued' AND instr(args, ?)>0
		AND EXISTS (SELECT 1 FROM job_items f WHERE f.job_id=job_items.job_id AND f.site_id=job_items.site_id AND f.status IN ('failed','cancelled') AND f.id<job_items.id AND instr(f.args, ?)>0)`,
		message, now(), chainMark, chainMark)
	s.db.Exec(`UPDATE jobs SET finished_at=? WHERE finished_at=0 AND NOT EXISTS (SELECT 1 FROM job_items WHERE job_id=jobs.id AND status IN ('queued','running'))`, now())
	s.changed("jobs")
}

// SkipQueuedItems marks all queued items of a site as skipped.
func (s *Store) SkipQueuedItems(siteID, message string) {
	if res, err := s.db.Exec(`UPDATE job_items SET status='skipped', message=?, finished_at=? WHERE site_id=? AND status='queued'`, message, now(), siteID); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.changed("jobs")
		}
	}
}

// AuditEntry is one line of the action log.
type AuditEntry struct {
	ID     int64  `json:"id"`
	TS     int64  `json:"ts"`
	Actor  string `json:"actor"`
	IP     string `json:"ip"`
	Action string `json:"action"`
	Target string `json:"target"`
	Detail string `json:"detail"`
}

// Audit appends an entry to the action log.
func (s *Store) Audit(actor, ip, action, target, detail string) {
	s.db.Exec(`INSERT INTO audit_log(ts,actor,ip,action,target,detail) VALUES(?,?,?,?,?,?)`, now(), actor, ip, action, target, detail)
}

// AuditEntries returns a page of the action log, newest first, optionally filtered.
func (s *Store) AuditEntries(search string, limit, offset int) ([]AuditEntry, int, error) {
	return s.AuditQuery(AuditFilter{Search: search}, limit, offset)
}

// AuditFilter narrows the log: free text, actors, areas (the part of the action before the
// dot) and a start time. Several actors or areas match any of them.
type AuditFilter struct {
	Search string
	Actors []string
	Areas  []string
	Since  int64
}

// AuditQuery returns a page of the log, newest first, and the number of matching entries.
func (s *Store) AuditQuery(f AuditFilter, limit, offset int) ([]AuditEntry, int, error) {
	var cond []string
	args := []any{}
	if search := strings.TrimSpace(f.Search); search != "" {
		like := "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(search, `\`, `\\`), "%", `\%`), "_", `\_`) + "%"
		cond = append(cond, `(actor LIKE ? ESCAPE '\' OR action LIKE ? ESCAPE '\' OR target LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}
	if len(f.Actors) > 0 {
		cond = append(cond, `actor IN (`+strings.TrimSuffix(strings.Repeat("?,", len(f.Actors)), ",")+`)`)
		for _, a := range f.Actors {
			args = append(args, a)
		}
	}
	if len(f.Areas) > 0 {
		var any []string
		for _, area := range f.Areas {
			any = append(any, `(action=? OR substr(action,1,?)=?)`)
			args = append(args, area, len(area)+1, area+".")
		}
		cond = append(cond, "("+strings.Join(any, " OR ")+")")
	}
	if f.Since > 0 {
		cond = append(cond, `ts>=?`)
		args = append(args, f.Since)
	}
	where := ""
	if len(cond) > 0 {
		where = " WHERE " + strings.Join(cond, " AND ")
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_log`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	list, err := queryAll(s.db, func(r *sql.Rows) (AuditEntry, error) {
		var e AuditEntry
		err := r.Scan(&e.ID, &e.TS, &e.Actor, &e.IP, &e.Action, &e.Target, &e.Detail)
		return e, err
	}, `SELECT id,ts,actor,ip,action,target,detail FROM audit_log`+where+` ORDER BY id DESC LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	return list, total, err
}

// AuditFacets lists who appears in the log and its areas, for the filters of the list.
func (s *Store) AuditFacets() (actors, areas []string, err error) {
	actors, err = queryAll(s.db, func(r *sql.Rows) (string, error) {
		var v string
		return v, r.Scan(&v)
	}, `SELECT actor FROM audit_log WHERE actor<>'' GROUP BY actor ORDER BY MAX(id) DESC LIMIT 200`)
	if err != nil {
		return nil, nil, err
	}
	areas, err = queryAll(s.db, func(r *sql.Rows) (string, error) {
		var v string
		return v, r.Scan(&v)
	}, `SELECT DISTINCT CASE WHEN instr(action,'.')>0 THEN substr(action,1,instr(action,'.')-1) ELSE action END AS area FROM audit_log WHERE action<>'' ORDER BY area LIMIT 100`)
	return actors, areas, err
}

// SiteAudit returns the latest log entries whose target is the given site name.
func (s *Store) SiteAudit(target string, limit int) ([]AuditEntry, error) {
	return queryAll(s.db, func(r *sql.Rows) (AuditEntry, error) {
		var e AuditEntry
		err := r.Scan(&e.ID, &e.TS, &e.Actor, &e.IP, &e.Action, &e.Target, &e.Detail)
		return e, err
	}, `SELECT id,ts,actor,ip,action,target,detail FROM audit_log WHERE target=? ORDER BY id DESC LIMIT ?`, target, limit)
}

// HasQueuedWork reports whether a site has further queued changes in any job, apart from closing inventories.
func (s *Store) HasQueuedWork(siteID string) bool {
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM job_items WHERE site_id=? AND status='queued' AND command<>'final.report'`, siteID).Scan(&n)
	return n > 0
}

// PruneAudit deletes the entries of the action log older than before and returns how many.
func (s *Store) PruneAudit(before int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM audit_log WHERE ts < ?`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PruneJobs deletes the jobs that finished before the given time, with their items, and
// returns how many jobs. Jobs that are still running stay whatever their age.
func (s *Store) PruneJobs(before int64) (int64, error) {
	var n int64
	err := s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM job_items WHERE job_id IN (SELECT id FROM jobs WHERE finished_at > 0 AND finished_at < ?)`, before); err != nil {
			return err
		}
		res, err := tx.Exec(`DELETE FROM jobs WHERE finished_at > 0 AND finished_at < ?`, before)
		if err != nil {
			return err
		}
		n, err = res.RowsAffected()
		return err
	})
	return n, err
}

// ItemOutcome is a finished part of a job, for counting: the site, when it ended and how.
type ItemOutcome struct {
	SiteID     string
	FinishedAt int64
	OK         bool
}

// ItemOutcomesSince lists the parts of jobs that ended well or badly since the given time.
func (s *Store) ItemOutcomesSince(since int64) ([]ItemOutcome, error) {
	rows, err := s.db.Query(`SELECT site_id, finished_at, status FROM job_items WHERE finished_at >= ? AND status IN ('ok','failed') AND command <> ?`, since, FinalReport)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ItemOutcome{}
	for rows.Next() {
		var o ItemOutcome
		var status string
		if err := rows.Scan(&o.SiteID, &o.FinishedAt, &status); err != nil {
			return nil, err
		}
		o.OK = status == "ok"
		out = append(out, o)
	}
	return out, rows.Err()
}
