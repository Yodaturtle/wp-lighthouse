// Package store is the persistence layer. It owns the SQLite schema, applies
// versioned migrations and exposes typed queries. No business rules live here.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // pure Go SQLite driver
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// ErrConflict is returned when a name is taken already.
var ErrConflict = errors.New("conflict")

// database is the handle with a count of the statements sent through it. The count costs one
// atomic addition per statement and tells how many round trips a request or a run needed.
type database struct {
	*sql.DB
	statements atomic.Int64
	// trace, when set, is told every statement; measurements use it to see what a request sends.
	trace atomic.Pointer[func(string)]
}

func (d *database) sent(q string) {
	d.statements.Add(1)
	if t := d.trace.Load(); t != nil {
		(*t)(q)
	}
}

func (d *database) Query(q string, args ...any) (*sql.Rows, error) {
	d.sent(q)
	return d.DB.Query(q, args...)
}

func (d *database) QueryRow(q string, args ...any) *sql.Row {
	d.sent(q)
	return d.DB.QueryRow(q, args...)
}

func (d *database) Exec(q string, args ...any) (sql.Result, error) {
	d.sent(q)
	return d.DB.Exec(q, args...)
}

func (d *database) Begin() (*sql.Tx, error) {
	d.sent("BEGIN")
	return d.DB.Begin()
}

// Store wraps the database handle.
type Store struct {
	db       *database
	settings settingsCache
	touched  sessionTouches
	// OnChange, when set, is told about changes open windows should see at once ("jobs", "sites").
	OnChange func(topic string)
}

func (s *Store) changed(topic string) {
	if s.OnChange != nil {
		s.OnChange(topic)
	}
}

// Open opens (and creates) the database inside dataDir and migrates it.
func Open(dataDir string) (*Store, error) {
	path := filepath.Join(dataDir, "lighthouse.db")
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(4)
	s := &Store{db: &database{DB: db}}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Statements returns how many statements and transactions went to the database since the start.
func (s *Store) Statements() int64 { return s.db.statements.Load() }

// Trace hands every statement to fn from now on; nil stops it.
func (s *Store) Trace(fn func(statement string)) {
	if fn == nil {
		s.db.trace.Store(nil)
		return
	}
	s.db.trace.Store(&fn)
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping verifies the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

func now() int64 { return time.Now().Unix() }

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("prepare migrations: %w", err)
	}
	var current int
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	for i := current; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d failed: %w", i+1, err)
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?,?)`, i+1, now()); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// tx runs fn inside a transaction.
func (s *Store) tx(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func queryAll[T any](db *database, scan func(*sql.Rows) (T, error), q string, args ...any) ([]T, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func one[T any](list []T, err error) (T, error) {
	var zero T
	if err != nil {
		return zero, err
	}
	if len(list) == 0 {
		return zero, ErrNotFound
	}
	return list[0], nil
}

// ---- settings --------------------------------------------------------------

// The settings are few, read with nearly every request and written rarely, and this process
// is the only one writing the database: they are held in memory and read from the table once.
type settingsCache struct {
	mu     sync.RWMutex
	loaded bool
	values map[string]string
}

// settingsMap returns the settings, reading the table when they are not in memory.
func (s *Store) settingsMap() (map[string]string, error) {
	c := &s.settings
	c.mu.RLock()
	if c.loaded {
		defer c.mu.RUnlock()
		return c.values, nil
	}
	c.mu.RUnlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded {
		return c.values, nil
	}
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		values[k] = v
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	c.values, c.loaded = values, true
	return values, nil
}

// forgetSettings makes the next read take the settings from the table again.
func (s *Store) forgetSettings() {
	s.settings.mu.Lock()
	s.settings.loaded, s.settings.values = false, nil
	s.settings.mu.Unlock()
}

// Setting returns a stored setting or def when it is missing.
func (s *Store) Setting(key, def string) string {
	values, err := s.settingsMap()
	if err != nil {
		return def
	}
	s.settings.mu.RLock()
	defer s.settings.mu.RUnlock()
	if v, ok := values[key]; ok {
		return v
	}
	return def
}

// LookupSetting reads a setting and reports read errors; a missing setting is "" without error.
func (s *Store) LookupSetting(key string) (string, error) {
	values, err := s.settingsMap()
	if err != nil {
		return "", err
	}
	s.settings.mu.RLock()
	defer s.settings.mu.RUnlock()
	return values[key], nil
}

// ErrInitialized reports that the first-run setup has already been completed.
var ErrInitialized = errors.New("already initialized")

// Initialize creates the first local account and the given settings in one transaction.
// It fails with ErrInitialized when the instance is marked as set up or a local account exists.
func (s *Store) Initialize(username, passwordHash string, settings map[string]string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var marked, users int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM settings WHERE key='initialized'`).Scan(&marked); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE kind='local'`).Scan(&users); err != nil {
		return err
	}
	if marked > 0 || users > 0 {
		return ErrInitialized
	}
	if _, err := tx.Exec(`INSERT INTO users(kind, username, display_name, password_hash, created_at) VALUES('local',?,?,?,?)`,
		username, username, passwordHash, now()); err != nil {
		return err
	}
	for k, v := range settings {
		if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES('initialized','1')`); err != nil {
		return err
	}
	defer s.forgetSettings()
	return tx.Commit()
}

// SetSetting writes a setting.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	s.forgetSettings()
	return err
}

// SetSettingIfMissing writes a setting only if it does not exist yet and returns the effective value.
func (s *Store) SetSettingIfMissing(key, value string) (string, error) {
	_, err := s.db.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES(?,?)`, key, value)
	s.forgetSettings()
	if err != nil {
		return "", err
	}
	return s.Setting(key, value), nil
}

// Schema lists the columns of every table, for the check that the privacy report covers them.
func (s *Store) Schema() (map[string][]string, error) {
	tables, err := queryAll(s.db, func(r *sql.Rows) (string, error) {
		var name string
		return name, r.Scan(&name)
	}, `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, table := range tables {
		// Table names come from the database itself, never from a request.
		cols, err := queryAll(s.db, func(r *sql.Rows) (string, error) {
			var name string
			return name, r.Scan(&name)
		}, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
		if err != nil {
			return nil, err
		}
		out[table] = cols
	}
	return out, nil
}
