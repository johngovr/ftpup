package state

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HistoryFilter narrows a history query. Zero values mean "no restriction".
type HistoryFilter struct {
	// FileContains matches file_name as a case-insensitive substring.
	FileContains string
	Statuses     []Status
	Since        *time.Time
	Until        *time.Time
	// Limit <= 0 means no limit.
	Limit int
	// Offset skips this many of the newest matching rows. It is only
	// meaningful together with Limit and powers paginated callers.
	Offset int
}

// DayStat is one calendar day of upload statistics.
type DayStat struct {
	Date    time.Time `json:"date"`
	Files   int       `json:"files"`
	OK      int       `json:"ok"`
	Failed  int       `json:"failed"`
	Skipped int       `json:"skipped"`
	Bytes   int64     `json:"bytes"`
}

// StatsResult is the aggregation of a time window.
type StatsResult struct {
	Days         []DayStat `json:"days"`
	Totals       DayStat   `json:"totals"`
	AverageBytes int64     `json:"average_bytes"`
	Peak         *DayStat  `json:"peak,omitempty"`
	WindowDays   int       `json:"window_days"`
}

// OpenReadOnly opens an existing state database for queries. It never creates
// the file, tables or schema migrations.
func OpenReadOnly(path string, loc *time.Location) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("state database path is empty")
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("state database %s does not exist", path)
		}
		return nil, fmt.Errorf("stat state database: %w", err)
	}
	location := time.Local
	if loc != nil {
		location = loc
	}
	s := &Store{path: path, loc: location}

	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err == nil {
		err = db.Ping()
	}
	if err != nil {
		// A WAL database without its -shm file cannot be opened read-only
		// (for example when the daemon is not running). Fall back to a regular
		// handle, still without any schema initialization.
		if db != nil {
			_ = db.Close()
		}
		db, err = sql.Open("sqlite", readWriteQueryDSN(path))
		if err == nil {
			err = db.Ping()
		}
		if err != nil {
			if db != nil {
				_ = db.Close()
			}
			return nil, fmt.Errorf("open state database: %w", err)
		}
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s.db = db
	return s, nil
}

func readOnlyDSN(path string) string {
	return "file:" + filepath.ToSlash(path) +
		"?mode=ro&_pragma=busy_timeout(5000)"
}

// readWriteQueryDSN opens an existing database without the WAL pragma so a
// query never changes the journal mode.
func readWriteQueryDSN(path string) string {
	return "file:" + filepath.ToSlash(path) +
		"?mode=rw&_pragma=busy_timeout(5000)"
}

// QueryHistory returns upload records matching the filter, newest first.
func (s *Store) QueryHistory(f HistoryFilter) ([]ReportItem, error) {
	db, err := s.conn()
	if err != nil {
		return nil, err
	}

	var where []string
	var args []any
	if f.Since != nil {
		where = append(where, "finished_at >= ?")
		args = append(args, f.Since.UnixMilli())
	}
	if f.Until != nil {
		where = append(where, "finished_at < ?")
		args = append(args, f.Until.UnixMilli())
	}
	if len(f.Statuses) > 0 {
		marks := make([]string, len(f.Statuses))
		for i, st := range f.Statuses {
			marks[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "status IN ("+strings.Join(marks, ",")+")")
	}
	if f.FileContains != "" {
		where = append(where, `file_name LIKE ? ESCAPE '\'`)
		args = append(args, "%"+escapeLike(f.FileContains)+"%")
	}

	q := `SELECT id, local_path, file_name, size, mtime_ms, status, remote_path, target,
		         started_at, finished_at, attempts, error
	      FROM upload_record`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY finished_at DESC, id DESC"
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
		if f.Offset > 0 {
			q += " OFFSET ?"
			args = append(args, f.Offset)
		}
	} else if f.Offset > 0 {
		// SQLite requires a LIMIT clause before OFFSET.
		q += " LIMIT -1 OFFSET ?"
		args = append(args, f.Offset)
	}

	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("query upload history: %w", err)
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
		return nil, fmt.Errorf("iterate upload history: %w", err)
	}
	return out, nil
}

// AggregateStats groups upload records by calendar day in the store's
// location. Bytes only counts statuses that actually transferred data.
func (s *Store) AggregateStats(since, until time.Time) (StatsResult, error) {
	db, err := s.conn()
	if err != nil {
		return StatsResult{}, err
	}
	rows, err := db.Query(
		`SELECT status, size, finished_at FROM upload_record
		 WHERE finished_at >= ? AND finished_at < ?`,
		since.UnixMilli(), until.UnixMilli())
	if err != nil {
		return StatsResult{}, fmt.Errorf("query upload stats: %w", err)
	}
	defer rows.Close()

	byDay := make(map[string]*DayStat)
	var totals DayStat
	for rows.Next() {
		var status string
		var size, finishedMS int64
		if err := rows.Scan(&status, &size, &finishedMS); err != nil {
			return StatsResult{}, fmt.Errorf("scan upload stats: %w", err)
		}
		t := time.UnixMilli(finishedMS).In(s.loc)
		key := t.Format("2006-01-02")
		day, ok := byDay[key]
		if !ok {
			day = &DayStat{Date: time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, s.loc)}
			byDay[key] = day
		}
		day.Files++
		totals.Files++
		switch Status(status) {
		case StatusFailed:
			day.Failed++
			totals.Failed++
		case StatusSkippedSame, StatusSkippedExists:
			day.Skipped++
			totals.Skipped++
		default:
			day.OK++
			day.Bytes += size
			totals.OK++
			totals.Bytes += size
		}
	}
	if err := rows.Err(); err != nil {
		return StatsResult{}, fmt.Errorf("iterate upload stats: %w", err)
	}

	result := StatsResult{Totals: totals}
	for _, day := range byDay {
		result.Days = append(result.Days, *day)
	}
	sortDayStats(result.Days)

	result.WindowDays = daysInWindow(since, until, s.loc)
	if result.WindowDays < 1 {
		result.WindowDays = 1
	}
	result.AverageBytes = totals.Bytes / int64(result.WindowDays)
	for i := range result.Days {
		day := result.Days[i]
		if result.Peak == nil || day.Bytes > result.Peak.Bytes {
			result.Peak = &result.Days[i]
		}
	}
	return result, nil
}

// RecentNotifications returns the most recent notification events, newest
// first, including ones already displayed. A limit <= 0 means no limit.
func (s *Store) RecentNotifications(limit int) ([]Notification, error) {
	db, err := s.conn()
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = -1
	}
	rows, err := db.Query(`
		SELECT id, kind, severity, title, body, bytes, created_at, displayed_at, attempts
		FROM notification
		ORDER BY id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query recent notifications: %w", err)
	}
	defer rows.Close()

	var out []Notification
	for rows.Next() {
		var n Notification
		var createdMS int64
		var displayedMS sql.NullInt64
		if err := rows.Scan(&n.ID, &n.Kind, &n.Severity, &n.Title, &n.Body, &n.Bytes,
			&createdMS, &displayedMS, &n.Attempts); err != nil {
			return nil, fmt.Errorf("scan recent notification: %w", err)
		}
		n.CreatedAt = s.fromMS(createdMS)
		if displayedMS.Valid {
			t := s.fromMS(displayedMS.Int64)
			n.DisplayedAt = &t
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate recent notifications: %w", err)
	}
	return out, nil
}

// DaysWindow returns the half-open [since, until) window for "the last N days,
// counting today" in loc, ending at now. Both `ftpup stats` and the panel use
// it so their day windows cannot drift apart.
func DaysWindow(days int, now time.Time, loc *time.Location) (time.Time, time.Time) {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc).
		AddDate(0, 0, -(days - 1))
	return start, now
}

func sortDayStats(days []DayStat) {
	for i := 1; i < len(days); i++ {
		for j := i; j > 0 && days[j].Date.Before(days[j-1].Date); j-- {
			days[j], days[j-1] = days[j-1], days[j]
		}
	}
}

// daysInWindow counts calendar days touched by [since, until).
func daysInWindow(since, until time.Time, loc *time.Location) int {
	if !until.After(since) {
		return 0
	}
	start := time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, loc)
	last := until.Add(-time.Nanosecond)
	end := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, loc)
	n := 0
	for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
		n++
	}
	return n
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
