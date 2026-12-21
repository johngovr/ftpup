package state

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/testutil"
)

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRecordBatchAndReopen(t *testing.T) {
	dir := testutil.TempDir(t)
	p := filepath.Join(dir, "sub", "ftpup.state.db")
	s := openStore(t, p)
	now := time.Now().Truncate(time.Second)
	item := ReportItem{
		Path:       filepath.Join(dir, "a.csv"),
		FileName:   "a.csv",
		Size:       12,
		ModTime:    now.Add(-time.Minute),
		Status:     StatusOK,
		RemotePath: "/in/a.csv",
		Target:     "ftp://backup@example.com:21/upload",
		StartedAt:  now,
		FinishedAt: now.Add(time.Second),
		Attempts:   1,
	}
	if err := s.RecordResult(item, &now); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	seq, err := s.CompleteBatch(pending[len(pending)-1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 1 {
		t.Fatalf("batch seq = %d, want 1", seq)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	got := openStore(t, p)
	if seq, err := got.BatchSeq(); err != nil || seq != 1 {
		t.Fatalf("batch seq after reopen = %d, %v", seq, err)
	}
	deletes, err := got.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 1 || deletes[0].Path != item.Path {
		t.Fatalf("pending deletes = %+v", deletes)
	}
	reports, err := got.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 0 {
		t.Fatalf("pending report should be empty, got %+v", reports)
	}

	var (
		name, status, remote, target string
		batch                        sql.NullInt64
		reported                     sql.NullInt64
	)
	if err := got.db.QueryRow(`
		SELECT file_name, status, remote_path, target, batch_seq, reported_at
		FROM upload_record`).Scan(&name, &status, &remote, &target, &batch, &reported); err != nil {
		t.Fatal(err)
	}
	if name != "a.csv" || status != string(StatusOK) || remote != "/in/a.csv" ||
		target != item.Target {
		t.Fatalf("history row = name=%q status=%q remote=%q target=%q", name, status, remote, target)
	}
	if !batch.Valid || batch.Int64 != 1 || !reported.Valid {
		t.Fatalf("batch/reported = %+v/%+v", batch, reported)
	}
	if got := countRows(t, got.db, `SELECT COUNT(*) FROM upload_record`); got != 1 {
		t.Fatalf("history rows = %d, want 1", got)
	}
}

func TestMissingDatabaseStartsEmpty(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "nope.db"))
	seq, err := s.BatchSeq()
	if err != nil {
		t.Fatal(err)
	}
	deletes, err := s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	reports, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if seq != 0 || len(deletes) != 0 || len(reports) != 0 {
		t.Fatalf("state not empty: seq=%d deletes=%d reports=%d", seq, len(deletes), len(reports))
	}
}

func TestIncrementDeleteAttempts(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	if err := s.AddPendingDelete("a", time.Now(), StatusOK); err != nil {
		t.Fatal(err)
	}
	if err := s.IncrementDeleteAttempts("a"); err != nil {
		t.Fatal(err)
	}
	if err := s.IncrementDeleteAttempts("b"); err != nil {
		t.Fatal(err)
	}
	deletes, err := s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 1 || deletes[0].Attempts != 1 {
		t.Fatalf("deletes = %+v", deletes)
	}
}

func TestConcurrentRecordResult(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	now := time.Now().Truncate(time.Second)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p := filepath.Join("x", fmt.Sprintf("%d", i))
			errs <- s.RecordResult(ReportItem{
				Path: p, Status: StatusOK, StartedAt: now, FinishedAt: now,
			}, &now)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	deletes, err := s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	reports, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 20 || len(reports) != 20 {
		t.Fatalf("deletes=%d reports=%d, want 20/20", len(deletes), len(reports))
	}
}

func TestPruneHistoryKeepsUnreported(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	old := time.Now().AddDate(0, 0, -30)
	if err := s.RecordResult(ReportItem{
		Path: "reported-old", Status: StatusOK, StartedAt: old, FinishedAt: old,
	}, nil); err != nil {
		t.Fatal(err)
	}
	pending, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteBatch(pending[len(pending)-1].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordResult(ReportItem{
		Path: "unreported-old", Status: StatusFailed, StartedAt: old, FinishedAt: old,
	}, nil); err != nil {
		t.Fatal(err)
	}

	n, err := s.PruneHistory(time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned = %d, want 1", n)
	}
	if got := countRows(t, s.db, `SELECT COUNT(*) FROM upload_record`); got != 1 {
		t.Fatalf("history rows = %d, want 1", got)
	}
	reports, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports[0].Path != "unreported-old" {
		t.Fatalf("unreported row lost: %+v", reports)
	}
}

func TestCorruptDatabaseIsBackedUp(t *testing.T) {
	dir := testutil.TempDir(t)
	p := filepath.Join(dir, "ftpup.state.db")
	if err := os.WriteFile(p, []byte("this is not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := openStore(t, p)
	warns := s.Warnings()
	if len(warns) == 0 || !strings.Contains(strings.ToLower(warns[0]), "corrupt") {
		t.Fatalf("warnings = %v", warns)
	}
	matches, _ := filepath.Glob(p + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("expected one backup, got %v", matches)
	}
	seq, err := s.BatchSeq()
	if err != nil {
		t.Fatal(err)
	}
	if seq != 0 {
		t.Fatalf("new database batch seq = %d, want 0", seq)
	}
}

func TestCompleteBatchLeavesNewerRowsPending(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	now := time.Now().Truncate(time.Second)
	if err := s.RecordResult(ReportItem{Path: "sent", Status: StatusOK, StartedAt: now, FinishedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	sent, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	// A result recorded while the mail is in flight must not be marked reported.
	if err := s.RecordResult(ReportItem{Path: "inflight", Status: StatusOK, StartedAt: now, FinishedAt: now}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CompleteBatch(sent[len(sent)-1].ID); err != nil {
		t.Fatal(err)
	}
	remaining, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].Path != "inflight" {
		t.Fatalf("remaining pending = %+v, want only inflight", remaining)
	}
}

func TestRecordResultIsAtomic(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	now := time.Now()
	item := ReportItem{
		Path: filepath.Join("x", "a.txt"), Status: StatusSkippedExists,
		StartedAt: now, FinishedAt: now,
	}
	if err := s.RecordResult(item, nil); err != nil {
		t.Fatal(err)
	}
	deletes, err := s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 0 {
		t.Fatalf("delete should not be scheduled for %s", item.Status)
	}
	reports, err := s.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports[0].Status != StatusSkippedExists {
		t.Fatalf("reports = %+v", reports)
	}
}

func TestNotificationLifecycle(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	now := time.Now().Truncate(time.Millisecond)

	first := Notification{
		Kind: NotificationFile, Severity: SeverityInfo,
		Title: "a", Body: "body-a", Bytes: 10, CreatedAt: now,
	}
	second := Notification{
		Kind: NotificationBatch, Severity: SeverityError,
		Title: "b", Body: "body-b", Bytes: 20, CreatedAt: now.Add(time.Second),
	}
	if err := s.AddNotification(first); err != nil {
		t.Fatal(err)
	}
	if err := s.AddNotification(second); err != nil {
		t.Fatal(err)
	}

	got, err := s.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("pending notifications = %d, want 2", len(got))
	}
	if got[0].ID >= got[1].ID {
		t.Fatalf("notifications not ordered by id: %+v", got)
	}
	if got[0].Bytes != 10 || got[1].Bytes != 20 {
		t.Fatalf("bytes not preserved: %+v", got)
	}
	if !got[0].CreatedAt.Equal(now) {
		t.Fatalf("created_at = %s, want %s", got[0].CreatedAt, now)
	}

	if err := s.MarkNotificationDisplayed(got[0].ID); err != nil {
		t.Fatal(err)
	}
	remaining, err := s.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != got[1].ID {
		t.Fatalf("remaining = %+v", remaining)
	}

	for want := 1; want <= 2; want++ {
		attempts, err := s.NoteNotificationAttempt(got[1].ID)
		if err != nil {
			t.Fatal(err)
		}
		if attempts != want {
			t.Fatalf("attempts = %d, want %d", attempts, want)
		}
	}

	n, err := s.PruneNotifications(now.Add(time.Hour), now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned = %d, want 1 (displayed row)", n)
	}
	remaining, err = s.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 {
		t.Fatalf("remaining after prune = %d, want 1", len(remaining))
	}
}

func TestNotificationPruneByCreation(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	now := time.Now()
	old := Notification{
		Kind: NotificationFile, Severity: SeverityInfo,
		Title: "old", Body: "old", CreatedAt: now.AddDate(0, 0, -8),
	}
	if err := s.AddNotification(old); err != nil {
		t.Fatal(err)
	}
	n, err := s.PruneNotifications(now.Add(-24*time.Hour), now.AddDate(0, 0, -7))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned = %d, want 1", n)
	}
}

func TestPendingDeleteSourcePersisted(t *testing.T) {
	s := openStore(t, filepath.Join(testutil.TempDir(t), "s.db"))
	now := time.Now().Truncate(time.Millisecond)
	if err := s.AddPendingDelete("same.txt", now, StatusSkippedSame); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPendingDelete("ok.txt", now, StatusOK); err != nil {
		t.Fatal(err)
	}
	deletes, err := s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 2 {
		t.Fatalf("deletes = %+v", deletes)
	}
	if deletes[0].Path != "same.txt" || deletes[0].Source != StatusSkippedSame {
		t.Fatalf("first delete = %+v, want source skipped_same", deletes[0])
	}
	if deletes[1].Path != "ok.txt" || deletes[1].Source != StatusOK {
		t.Fatalf("second delete = %+v, want source ok", deletes[1])
	}

	// Re-adding an existing path updates its source and upload time while
	// preserving delete attempts.
	if err := s.IncrementDeleteAttempts("same.txt"); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Minute)
	if err := s.AddPendingDelete("same.txt", later, StatusOverwritten); err != nil {
		t.Fatal(err)
	}
	deletes, err = s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 2 || deletes[0].Path != "same.txt" ||
		deletes[0].Source != StatusOverwritten || deletes[0].Attempts != 1 ||
		!deletes[0].UploadedAt.Equal(later) {
		t.Fatalf("updated delete = %+v", deletes)
	}
}

func TestSchemaUpgradeFromV2PreservesPendingDeletes(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "s.db")
	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`
CREATE TABLE pending_delete (
	path TEXT PRIMARY KEY,
	uploaded_at INTEGER NOT NULL,
	attempts INTEGER NOT NULL DEFAULT 0
);
PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	uploaded := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if _, err := raw.Exec(`INSERT INTO pending_delete (path, uploaded_at, attempts) VALUES (?, ?, ?)`,
		filepath.Join(dir, "old.txt"), uploaded.UnixMilli(), 2); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s := openStore(t, path)
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("schema version = %d, want %d", version, schemaVersion)
	}
	deletes, err := s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 1 {
		t.Fatalf("pending deletes = %+v, want 1 preserved row", deletes)
	}
	if deletes[0].Path != filepath.Join(dir, "old.txt") || deletes[0].Source != StatusOK ||
		deletes[0].Attempts != 2 || !deletes[0].UploadedAt.Equal(uploaded) {
		t.Fatalf("migrated delete = %+v", deletes[0])
	}
	if err := s.AddPendingDelete("new-same.txt", uploaded, StatusSkippedSame); err != nil {
		t.Fatal(err)
	}
	deletes, err = s.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 2 || deletes[1].Source != StatusSkippedSame {
		t.Fatalf("new source not persisted after migration: %+v", deletes)
	}
}

func TestSchemaUpgradeFromV1(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "s.db")
	s := openStore(t, path)
	now := time.Now()
	if err := s.RecordResult(ReportItem{
		Path: filepath.Join(dir, "a.txt"), FileName: "a.txt", Size: 5,
		Status: StatusOK, StartedAt: now, FinishedAt: now,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded := openStore(t, path)
	var version int
	if err := upgraded.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("schema version = %d, want %d", version, schemaVersion)
	}
	if err := upgraded.AddNotification(Notification{
		Kind: NotificationFile, Severity: SeverityInfo,
		Title: "t", Body: "b", CreatedAt: now,
	}); err != nil {
		t.Fatalf("notification table missing after upgrade: %v", err)
	}
	if got := countRows(t, upgraded.db, `SELECT COUNT(*) FROM upload_record`); got != 1 {
		t.Fatalf("upload history rows = %d, want 1", got)
	}
}

func TestQueryHistory(t *testing.T) {
	loc := time.UTC
	s, err := Load(filepath.Join(testutil.TempDir(t), "s.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	base := time.Date(2026, 12, 17, 12, 0, 0, 0, loc)
	items := []ReportItem{
		{
			Path: "/in/Report.csv", FileName: "Report.csv", Size: 100, Status: StatusOK,
			RemotePath: "/up/Report.csv", StartedAt: base.Add(-3 * time.Hour),
			FinishedAt: base.Add(-3*time.Hour + time.Minute),
		},
		{
			Path: "/in/report2.csv", FileName: "report2.csv", Size: 200, Status: StatusFailed,
			StartedAt: base.Add(-2 * time.Hour), FinishedAt: base.Add(-2*time.Hour + time.Minute),
			Error: "boom",
		},
		{
			Path: "/in/other.txt", FileName: "other.txt", Size: 300, Status: StatusSkippedSame,
			StartedAt: base.Add(-time.Hour), FinishedAt: base.Add(-time.Hour + time.Minute),
		},
	}
	for _, it := range items {
		if err := s.RecordResult(it, nil); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.QueryHistory(HistoryFilter{FileContains: "REPORT", Limit: 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("fuzzy match = %d, want 2", len(got))
	}
	if got[0].FileName != "report2.csv" || got[1].FileName != "Report.csv" {
		t.Fatalf("order = %q, %q (want newest first)", got[0].FileName, got[1].FileName)
	}

	got, err = s.QueryHistory(HistoryFilter{Statuses: []Status{StatusFailed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Status != StatusFailed {
		t.Fatalf("status filter = %+v", got)
	}

	since := base.Add(-130 * time.Minute)
	got, err = s.QueryHistory(HistoryFilter{Since: &since})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("since filter = %d, want 2", len(got))
	}

	got, err = s.QueryHistory(HistoryFilter{Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].FileName != "other.txt" {
		t.Fatalf("limit = %+v", got)
	}

	got, err = s.QueryHistory(HistoryFilter{FileContains: "100%_x"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("LIKE metacharacters should be escaped, got %+v", got)
	}
}

func TestAggregateStats(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	s, err := Load(filepath.Join(testutil.TempDir(t), "s.db"), loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	day1 := time.Date(2026, 12, 16, 10, 0, 0, 0, loc)
	day2 := time.Date(2026, 12, 17, 10, 0, 0, 0, loc)
	records := []ReportItem{
		{Path: "a", FileName: "a", Size: 100, Status: StatusOK, StartedAt: day1, FinishedAt: day1},
		{Path: "b", FileName: "b", Size: 200, Status: StatusOverwritten, StartedAt: day1, FinishedAt: day1.Add(time.Minute)},
		{Path: "c", FileName: "c", Size: 50, Status: StatusFailed, StartedAt: day1, FinishedAt: day1.Add(2 * time.Minute)},
		{Path: "d", FileName: "d", Size: 400, Status: StatusSkippedExists, StartedAt: day1, FinishedAt: day1.Add(3 * time.Minute)},
		{Path: "e", FileName: "e", Size: 300, Status: StatusOK, StartedAt: day2, FinishedAt: day2},
	}
	for _, it := range records {
		if err := s.RecordResult(it, nil); err != nil {
			t.Fatal(err)
		}
	}

	since := time.Date(2026, 12, 16, 0, 0, 0, 0, loc)
	until := time.Date(2026, 12, 18, 0, 0, 0, 0, loc)
	result, err := s.AggregateStats(since, until)
	if err != nil {
		t.Fatal(err)
	}
	if result.Totals.Files != 5 || result.Totals.OK != 3 || result.Totals.Failed != 1 || result.Totals.Skipped != 1 {
		t.Fatalf("totals = %+v", result.Totals)
	}
	if result.Totals.Bytes != 600 {
		t.Fatalf("transferred bytes = %d, want 600 (ok+overwritten only)", result.Totals.Bytes)
	}
	if len(result.Days) != 2 {
		t.Fatalf("days = %d, want 2", len(result.Days))
	}
	if result.Days[0].Bytes != 300 || result.Days[1].Bytes != 300 {
		t.Fatalf("day bytes = %d/%d", result.Days[0].Bytes, result.Days[1].Bytes)
	}
	if result.WindowDays != 2 || result.AverageBytes != 300 {
		t.Fatalf("window/average = %d/%d", result.WindowDays, result.AverageBytes)
	}
	if result.Peak == nil || !result.Peak.Date.Equal(time.Date(2026, 12, 16, 0, 0, 0, 0, loc)) {
		t.Fatalf("peak = %+v", result.Peak)
	}
}

func TestOpenReadOnlyMissingDoesNotCreate(t *testing.T) {
	path := filepath.Join(testutil.TempDir(t), "missing.db")
	if _, err := OpenReadOnly(path, time.UTC); err == nil {
		t.Fatal("expected an error for a missing database")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("read-only open must not create the database, err=%v", err)
	}
}

func TestOpenReadOnlyQueries(t *testing.T) {
	loc := time.UTC
	path := filepath.Join(testutil.TempDir(t), "s.db")
	s, err := Load(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(loc)
	if err := s.RecordResult(ReportItem{
		Path: "/in/a.txt", FileName: "a.txt", Size: 7, Status: StatusOK,
		StartedAt: now, FinishedAt: now,
	}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	ro, err := OpenReadOnly(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	items, err := ro.QueryHistory(HistoryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].FileName != "a.txt" {
		t.Fatalf("read-only query = %+v", items)
	}
}
