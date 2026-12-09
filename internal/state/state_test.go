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
	if err := s.AddPendingDelete("a", time.Now()); err != nil {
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
