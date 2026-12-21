package state

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const schemaVersion = 3

type Status string

const (
	StatusOK            Status = "ok"
	StatusSkippedSame   Status = "skipped_same"
	StatusSkippedExists Status = "skipped_exists"
	StatusOverwritten   Status = "overwritten"
	StatusFailed        Status = "failed"
)

// Notification kinds and severities.
const (
	NotificationFile  = "file"
	NotificationBatch = "batch"

	SeverityInfo  = "info"
	SeverityError = "error"
)

// Notification is a pending desktop notification produced by the daemon and
// displayed by the notify agent.
type Notification struct {
	ID          int64      `json:"id"`
	Kind        string     `json:"kind"`
	Severity    string     `json:"severity"`
	Title       string     `json:"title"`
	Body        string     `json:"body"`
	Bytes       int64      `json:"bytes"`
	CreatedAt   time.Time  `json:"created_at,omitempty"`
	DisplayedAt *time.Time `json:"displayed_at,omitempty"`
	Attempts    int        `json:"attempts"`
}

// PendingDelete records a local file awaiting delayed deletion.
type PendingDelete struct {
	Path       string    `json:"path"`
	UploadedAt time.Time `json:"uploaded_at"`
	Attempts   int       `json:"attempts"`
	Source     Status    `json:"source"`
}

// ReportItem is one upload result. It is both a pending e-mail row and a
// permanent history row; the database's reported_at column distinguishes them.
type ReportItem struct {
	// ID is the database row id, used to mark exactly the rows that were
	// included in a sent batch.
	ID         int64     `json:"-"`
	Path       string    `json:"path"`
	FileName   string    `json:"file_name,omitempty"`
	Size       int64     `json:"size"`
	ModTime    time.Time `json:"mod_time,omitempty"`
	Status     Status    `json:"status"`
	RemotePath string    `json:"remote_path"`
	Target     string    `json:"target,omitempty"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Attempts   int       `json:"attempts"`
	Error      string    `json:"error,omitempty"`
}

// Store persists operational state and upload history in SQLite.
type Store struct {
	db       *sql.DB
	path     string
	loc      *time.Location
	warnings []string
}

var errClosed = errors.New("state database is closed")

// Load opens the SQLite state database, creating it when missing. A database
// that is clearly corrupt is moved aside and replaced with an empty one; the
// reason is exposed via Warnings.
//
// The optional location is used when converting stored timestamps back to
// time.Time so e-mail reports keep the configured timezone.
func Load(path string, loc ...*time.Location) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("state database path is empty")
	}
	location := time.Local
	if len(loc) > 0 && loc[0] != nil {
		location = loc[0]
	}
	s := &Store{path: path, loc: location}
	if err := s.open(); err != nil {
		if !looksCorrupt(err) {
			return nil, err
		}
		backup, berr := backupCorrupt(path)
		if berr != nil {
			return nil, fmt.Errorf("open state database: %w (backup corrupt state: %v)", err, berr)
		}
		s.warnings = append(s.warnings,
			fmt.Sprintf("state database corrupt; backed up to %s", backup))
		if rerr := s.open(); rerr != nil {
			return nil, fmt.Errorf("reopen state database after backup: %w", rerr)
		}
	}
	return s, nil
}

func (s *Store) open() error {
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create state directory: %w", err)
		}
	}
	db, err := sql.Open("sqlite", sqliteDSN(s.path))
	if err != nil {
		return fmt.Errorf("open state database: %w", err)
	}
	// One connection keeps SQLite writes serialized without SQLITE_BUSY
	// retries; the daemon is a single process with low write volume.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return fmt.Errorf("ping state database: %w", err)
	}
	if err := initSchema(db); err != nil {
		db.Close()
		return fmt.Errorf("init state database: %w", err)
	}
	s.db = db
	return nil
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Warnings returns non-fatal problems encountered while loading.
func (s *Store) Warnings() []string {
	return append([]string(nil), s.warnings...)
}

func (s *Store) conn() (*sql.DB, error) {
	if s.db == nil {
		return nil, errClosed
	}
	return s.db, nil
}

// BatchSeq returns the last completed batch number.
func (s *Store) BatchSeq() (int, error) {
	db, err := s.conn()
	if err != nil {
		return 0, err
	}
	return readBatchSeq(db)
}

// AddPendingDelete schedules a local file for delayed deletion. Re-adding an
// existing path refreshes its upload time without resetting attempts.
func (s *Store) AddPendingDelete(path string, uploadedAt time.Time, source Status) error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	return upsertPendingDelete(db, path, uploadedAt, source)
}

func (s *Store) PendingDeletes() ([]PendingDelete, error) {
	db, err := s.conn()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT path, uploaded_at, attempts, source FROM pending_delete ORDER BY rowid`)
	if err != nil {
		return nil, fmt.Errorf("query pending deletes: %w", err)
	}
	defer rows.Close()

	var out []PendingDelete
	for rows.Next() {
		var p PendingDelete
		var uploadedMS int64
		var source string
		if err := rows.Scan(&p.Path, &uploadedMS, &p.Attempts, &source); err != nil {
			return nil, fmt.Errorf("scan pending delete: %w", err)
		}
		p.UploadedAt = s.fromMS(uploadedMS)
		p.Source = Status(source)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending deletes: %w", err)
	}
	return out, nil
}

func (s *Store) RemovePendingDelete(path string) error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	if _, err := db.Exec(`DELETE FROM pending_delete WHERE path = ?`, path); err != nil {
		return fmt.Errorf("remove pending delete: %w", err)
	}
	return nil
}

func (s *Store) IncrementDeleteAttempts(path string) error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	if _, err := db.Exec(`UPDATE pending_delete SET attempts = attempts + 1 WHERE path = ?`, path); err != nil {
		return fmt.Errorf("increment delete attempts: %w", err)
	}
	return nil
}

// ClearPendingDeletes removes every scheduled local deletion. Used when delayed
// deletion is disabled so rows left over from an earlier run cannot fire later.
func (s *Store) ClearPendingDeletes() error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	if _, err := db.Exec(`DELETE FROM pending_delete`); err != nil {
		return fmt.Errorf("clear pending deletes: %w", err)
	}
	return nil
}

// RecordResult writes an upload history row and, when deleteAt is non-nil,
// schedules the local file for delayed deletion in the same transaction.
func (s *Store) RecordResult(item ReportItem, deleteAt *time.Time) error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin record result: %w", err)
	}
	defer tx.Rollback()

	if err := insertReport(tx, item); err != nil {
		return err
	}
	if deleteAt != nil {
		if err := upsertPendingDelete(tx, item.Path, *deleteAt, item.Status); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit record result: %w", err)
	}
	return nil
}

// PendingReport returns upload results not yet acknowledged by a sent batch.
func (s *Store) PendingReport() ([]ReportItem, error) {
	db, err := s.conn()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`
		SELECT id, local_path, file_name, size, mtime_ms, status, remote_path, target,
		       started_at, finished_at, attempts, error
		FROM upload_record
		WHERE reported_at IS NULL
		ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("query pending report: %w", err)
	}
	defer rows.Close()

	var out []ReportItem
	for rows.Next() {
		item, err := scanReport(rows, s.loc)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate pending report: %w", err)
	}
	return out, nil
}

// CompleteBatch assigns the next batch number to the pending rows that were
// included in the sent batch (id <= maxID) and marks them reported. Rows added
// while the mail was in flight stay pending for the next batch. History rows
// are retained.
func (s *Store) CompleteBatch(maxID int64) (int, error) {
	db, err := s.conn()
	if err != nil {
		return 0, err
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin complete batch: %w", err)
	}
	defer tx.Rollback()

	seq, err := readBatchSeq(tx)
	if err != nil {
		return 0, err
	}
	next := seq + 1
	if _, err := tx.Exec(`UPDATE meta SET value = ? WHERE name = 'batch_seq'`, strconv.Itoa(next)); err != nil {
		return 0, fmt.Errorf("update batch seq: %w", err)
	}
	if _, err := tx.Exec(
		`UPDATE upload_record SET batch_seq = ?, reported_at = ?
		 WHERE reported_at IS NULL AND id <= ?`,
		next, time.Now().UnixMilli(), maxID); err != nil {
		return 0, fmt.Errorf("mark batch reported: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit batch: %w", err)
	}
	return next, nil
}

// PruneHistory deletes history rows older than before. Unreported rows are
// never removed so a failed e-mail cannot lose data.
func (s *Store) PruneHistory(before time.Time) (int64, error) {
	db, err := s.conn()
	if err != nil {
		return 0, err
	}
	res, err := db.Exec(
		`DELETE FROM upload_record WHERE reported_at IS NOT NULL AND started_at < ?`,
		before.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("prune history: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count pruned history: %w", err)
	}
	return n, nil
}

// AddNotification records a pending notification event for the notify agent.
func (s *Store) AddNotification(n Notification) error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	_, err = db.Exec(`
		INSERT INTO notification (kind, severity, title, body, bytes, created_at, attempts)
		VALUES (?, ?, ?, ?, ?, ?, 0)`,
		n.Kind, n.Severity, n.Title, n.Body, n.Bytes, n.CreatedAt.UnixMilli())
	if err != nil {
		return fmt.Errorf("insert notification: %w", err)
	}
	return nil
}

// UndisplayedNotifications returns pending notifications ordered by id.
// A limit <= 0 means no limit.
func (s *Store) UndisplayedNotifications(limit int) ([]Notification, error) {
	db, err := s.conn()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := db.Query(`
		SELECT id, kind, severity, title, body, bytes, created_at, attempts
		FROM notification
		WHERE displayed_at IS NULL
		ORDER BY id
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query notifications: %w", err)
	}
	defer rows.Close()

	var out []Notification
	for rows.Next() {
		var n Notification
		var createdMS int64
		if err := rows.Scan(&n.ID, &n.Kind, &n.Severity, &n.Title, &n.Body, &n.Bytes, &createdMS, &n.Attempts); err != nil {
			return nil, fmt.Errorf("scan notification: %w", err)
		}
		n.CreatedAt = s.fromMS(createdMS)
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate notifications: %w", err)
	}
	return out, nil
}

// MarkNotificationDisplayed records that a notification was shown (or given
// up on) so it is not selected again.
func (s *Store) MarkNotificationDisplayed(id int64) error {
	db, err := s.conn()
	if err != nil {
		return err
	}
	if _, err := db.Exec(
		`UPDATE notification SET displayed_at = ? WHERE id = ?`,
		time.Now().UnixMilli(), id); err != nil {
		return fmt.Errorf("mark notification displayed: %w", err)
	}
	return nil
}

// NoteNotificationAttempt increments and returns the display attempt count.
func (s *Store) NoteNotificationAttempt(id int64) (int, error) {
	db, err := s.conn()
	if err != nil {
		return 0, err
	}
	var attempts int
	if err := db.QueryRow(
		`UPDATE notification SET attempts = attempts + 1 WHERE id = ? RETURNING attempts`,
		id).Scan(&attempts); err != nil {
		return 0, fmt.Errorf("note notification attempt: %w", err)
	}
	return attempts, nil
}

// PruneNotifications deletes notifications displayed before displayedBefore
// and notifications created before createdBefore.
func (s *Store) PruneNotifications(displayedBefore, createdBefore time.Time) (int64, error) {
	db, err := s.conn()
	if err != nil {
		return 0, err
	}
	res, err := db.Exec(
		`DELETE FROM notification
		 WHERE (displayed_at IS NOT NULL AND displayed_at < ?) OR created_at < ?`,
		displayedBefore.UnixMilli(), createdBefore.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("prune notifications: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count pruned notifications: %w", err)
	}
	return n, nil
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insertReport(e execer, item ReportItem) error {
	name := item.FileName
	if name == "" {
		name = filepath.Base(item.Path)
	}
	_, err := e.Exec(`
		INSERT INTO upload_record (
			local_path, file_name, size, mtime_ms, status, remote_path, target,
			started_at, finished_at, attempts, error, batch_seq, reported_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, ?)`,
		item.Path, name, item.Size, item.ModTime.UnixMilli(), string(item.Status),
		item.RemotePath, item.Target, item.StartedAt.UnixMilli(), item.FinishedAt.UnixMilli(),
		item.Attempts, item.Error, time.Now().UnixMilli())
	if err != nil {
		return fmt.Errorf("insert upload history: %w", err)
	}
	return nil
}

func upsertPendingDelete(e execer, path string, uploadedAt time.Time, source Status) error {
	if source == "" {
		// Rows created before delete sources were tracked behaved as uploads.
		source = StatusOK
	}
	_, err := e.Exec(`
		INSERT INTO pending_delete (path, uploaded_at, attempts, source)
		VALUES (?, ?, 0, ?)
		ON CONFLICT(path) DO UPDATE SET uploaded_at = excluded.uploaded_at, source = excluded.source`,
		path, uploadedAt.UnixMilli(), string(source))
	if err != nil {
		return fmt.Errorf("upsert pending delete: %w", err)
	}
	return nil
}

func scanReport(rows *sql.Rows, loc *time.Location) (ReportItem, error) {
	var item ReportItem
	var status string
	var mtimeMS, startedMS, finishedMS int64
	if err := rows.Scan(
		&item.ID, &item.Path, &item.FileName, &item.Size, &mtimeMS, &status,
		&item.RemotePath, &item.Target, &startedMS, &finishedMS,
		&item.Attempts, &item.Error,
	); err != nil {
		return ReportItem{}, fmt.Errorf("scan upload history: %w", err)
	}
	item.Status = Status(status)
	item.ModTime = time.UnixMilli(mtimeMS).In(loc)
	item.StartedAt = time.UnixMilli(startedMS).In(loc)
	item.FinishedAt = time.UnixMilli(finishedMS).In(loc)
	return item, nil
}

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func readBatchSeq(q rowQuerier) (int, error) {
	var raw string
	if err := q.QueryRow(`SELECT value FROM meta WHERE name = 'batch_seq'`).Scan(&raw); err != nil {
		return 0, fmt.Errorf("read batch seq: %w", err)
	}
	seq, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("parse batch seq %q: %w", raw, err)
	}
	return seq, nil
}

func (s *Store) fromMS(v int64) time.Time {
	return time.UnixMilli(v).In(s.loc)
}

func sqliteDSN(path string) string {
	return "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
}

var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS meta (
		name TEXT PRIMARY KEY,
		value TEXT NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS pending_delete (
		path TEXT PRIMARY KEY,
		uploaded_at INTEGER NOT NULL,
		attempts INTEGER NOT NULL DEFAULT 0,
		source TEXT NOT NULL DEFAULT 'ok'
	)`,
	`CREATE TABLE IF NOT EXISTS upload_record (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		local_path TEXT NOT NULL,
		file_name TEXT NOT NULL,
		size INTEGER NOT NULL,
		mtime_ms INTEGER NOT NULL,
		status TEXT NOT NULL,
		remote_path TEXT NOT NULL DEFAULT '',
		target TEXT NOT NULL DEFAULT '',
		started_at INTEGER NOT NULL,
		finished_at INTEGER NOT NULL,
		attempts INTEGER NOT NULL,
		error TEXT NOT NULL DEFAULT '',
		batch_seq INTEGER,
		reported_at INTEGER,
		created_at INTEGER NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_upload_record_reported ON upload_record(reported_at)`,
	`CREATE INDEX IF NOT EXISTS idx_upload_record_path ON upload_record(local_path, started_at)`,
	`CREATE INDEX IF NOT EXISTS idx_upload_record_started ON upload_record(started_at)`,
	`CREATE TABLE IF NOT EXISTS notification (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,
		severity TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		bytes INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		displayed_at INTEGER,
		attempts INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS idx_notification_pending ON notification(displayed_at, id)`,
	`CREATE INDEX IF NOT EXISTS idx_notification_created ON notification(created_at)`,
}

func initSchema(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("state database schema version %d is newer than supported %d",
			version, schemaVersion)
	}
	for _, stmt := range schemaStatements {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("create schema: %w", err)
		}
	}
	if version >= 1 && version < 3 {
		// v2 pending_delete rows predate the delete source; treat them as
		// ordinary uploaded-file deletions.
		if err := addColumnIfMissing(db, "pending_delete", "source", `TEXT NOT NULL DEFAULT 'ok'`); err != nil {
			return err
		}
	}
	if version < schemaVersion {
		if _, err := db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, schemaVersion)); err != nil {
			return fmt.Errorf("set schema version: %w", err)
		}
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO meta (name, value) VALUES ('batch_seq', '0')`); err != nil {
		return fmt.Errorf("init batch seq: %w", err)
	}
	return nil
}

func addColumnIfMissing(db *sql.DB, table, column, definition string) error {
	rows, err := db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, table))
	if err != nil {
		return fmt.Errorf("inspect %s columns: %w", table, err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid       int
			name      string
			ctype     string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
			return fmt.Errorf("scan %s columns: %w", table, err)
		}
		if strings.EqualFold(name, column) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate %s columns: %w", table, err)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if _, err := db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, definition)); err != nil {
		return fmt.Errorf("add %s.%s: %w", table, column, err)
	}
	return nil
}

func looksCorrupt(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, marker := range []string{"not a database", "malformed", "corrupt", "invalid database"} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func backupCorrupt(path string) (string, error) {
	backup := path + ".corrupt-" + time.Now().Format("20060102-150405")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		src := path + suffix
		if _, err := os.Stat(src); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if err := os.Rename(src, backup+suffix); err != nil {
			return "", err
		}
	}
	return backup, nil
}
