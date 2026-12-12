package store

import (
	"database/sql"
	"errors"
)

// Statuses of a mail log entry.
const (
	MailSent      = "sent"
	MailSimulated = "simulated"
	MailNotSent   = "not_sent"
	MailWaiting   = "waiting"
	MailFailed    = "failed"
	MailChecked   = "checked"
)

// MailEntry is one message (or one connection check) in the mail log. The content of a message
// is never stored here; a queued message keeps its body in mail_queue until it is done.
type MailEntry struct {
	ID          int64  `json:"id"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	Trigger     string `json:"trigger"`
	Actor       string `json:"actor"`
	Ref         string `json:"ref"`
	From        string `json:"from"`
	FromName    string `json:"from_name"`
	To          string `json:"to"`
	Cc          string `json:"cc"`
	Bcc         string `json:"bcc"`
	ReplyTo     string `json:"reply_to"`
	Subject     string `json:"subject"`
	MessageID   string `json:"message_id"`
	Method      string `json:"method"`
	Mode        string `json:"mode"`
	Status      string `json:"status"`
	Attempts    int    `json:"attempts"`
	Response    string `json:"response"`
	Attachments string `json:"attachments"`
}

const mailCols = `id, created_at, updated_at, trigger, actor, ref, from_addr, from_name, to_addr, cc_addr, bcc_addr, reply_to,
	subject, message_id, method, mode, status, attempts, response, attachments`

func scanMail(r interface{ Scan(...any) error }) (MailEntry, error) {
	var e MailEntry
	err := r.Scan(&e.ID, &e.CreatedAt, &e.UpdatedAt, &e.Trigger, &e.Actor, &e.Ref, &e.From, &e.FromName, &e.To, &e.Cc, &e.Bcc, &e.ReplyTo,
		&e.Subject, &e.MessageID, &e.Method, &e.Mode, &e.Status, &e.Attempts, &e.Response, &e.Attachments)
	return e, err
}

// AddMail stores a log entry and, when body is not empty, queues the message for sending at nextAt.
func (s *Store) AddMail(e MailEntry, body string, nextAt int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.Exec(`INSERT INTO mail_log(created_at, updated_at, trigger, actor, ref, from_addr, from_name, to_addr, cc_addr, bcc_addr, reply_to,
		subject, message_id, method, mode, status, attempts, response, attachments) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		t, t, e.Trigger, e.Actor, e.Ref, e.From, e.FromName, e.To, e.Cc, e.Bcc, e.ReplyTo, e.Subject, e.MessageID, e.Method, e.Mode, e.Status, e.Attempts, e.Response, e.Attachments)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if body != "" {
		if _, err := tx.Exec(`INSERT INTO mail_queue(log_id, body, next_at) VALUES(?,?,?)`, id, body, nextAt); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

// QueuedMail is a message waiting to be sent.
type QueuedMail struct {
	Entry MailEntry
	Body  string
}

// DueMails returns queued messages whose next attempt is due.
func (s *Store) DueMails(at int64, limit int) ([]QueuedMail, error) {
	rows, err := s.db.Query(`SELECT q.body, l.id, l.created_at, l.updated_at, l.trigger, l.actor, l.ref, l.from_addr, l.from_name, l.to_addr,
		l.cc_addr, l.bcc_addr, l.reply_to, l.subject, l.message_id, l.method, l.mode, l.status, l.attempts, l.response, l.attachments
		FROM mail_queue q JOIN mail_log l ON l.id = q.log_id WHERE q.next_at <= ? ORDER BY q.next_at LIMIT ?`, at, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []QueuedMail
	for rows.Next() {
		var q QueuedMail
		var e MailEntry
		if err := rows.Scan(&q.Body, &e.ID, &e.CreatedAt, &e.UpdatedAt, &e.Trigger, &e.Actor, &e.Ref, &e.From, &e.FromName, &e.To, &e.Cc, &e.Bcc, &e.ReplyTo,
			&e.Subject, &e.MessageID, &e.Method, &e.Mode, &e.Status, &e.Attempts, &e.Response, &e.Attachments); err != nil {
			return nil, err
		}
		q.Entry = e
		out = append(out, q)
	}
	return out, rows.Err()
}

// FinishMail records the outcome of an attempt. With retryAt > 0 the message stays queued;
// otherwise it leaves the queue.
func (s *Store) FinishMail(id int64, status, response string, attempts int, retryAt int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE mail_log SET status=?, response=?, attempts=?, updated_at=? WHERE id=?`, status, response, attempts, now(), id); err != nil {
		return err
	}
	if retryAt > 0 {
		_, err = tx.Exec(`UPDATE mail_queue SET next_at=? WHERE log_id=?`, retryAt, id)
	} else {
		_, err = tx.Exec(`DELETE FROM mail_queue WHERE log_id=?`, id)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// MailLog lists the newest entries, optionally since a point in time and with one status.
func (s *Store) MailLog(since int64, status string, limit int) ([]MailEntry, error) {
	q := `SELECT ` + mailCols + ` FROM mail_log WHERE created_at >= ?`
	args := []any{since}
	if status != "" {
		q += ` AND status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MailEntry{}
	for rows.Next() {
		e, err := scanMail(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MailEntryByID returns one entry.
func (s *Store) MailEntryByID(id int64) (MailEntry, error) {
	e, err := scanMail(s.db.QueryRow(`SELECT `+mailCols+` FROM mail_log WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return e, ErrNotFound
	}
	return e, err
}

// PruneMailLog removes entries older than before that are no longer queued.
func (s *Store) PruneMailLog(before int64) (int64, error) {
	res, err := s.db.Exec(`DELETE FROM mail_log WHERE created_at < ? AND id NOT IN (SELECT log_id FROM mail_queue)`, before)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
