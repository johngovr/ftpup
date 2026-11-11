package state

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/testutil"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	p := filepath.Join(testutil.TempDir(t), "sub", "ftpup.state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	s.AddPendingDelete("C:/data/a.csv", now)
	s.AddReport(ReportItem{
		Path: "C:/data/a.csv", Size: 12, Status: StatusOK,
		RemotePath: "/in/a.csv", StartedAt: now, FinishedAt: now, Attempts: 1,
	})
	s.CompleteBatch()
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.BatchSeq() != 1 {
		t.Fatalf("batch seq = %d", got.BatchSeq())
	}
	if len(got.PendingDeletes()) != 1 || got.PendingDeletes()[0].Path != "C:/data/a.csv" {
		t.Fatalf("pending delete = %+v", got.PendingDeletes())
	}
	if len(got.PendingReport()) != 0 {
		t.Fatalf("pending report should be cleared")
	}
}

func TestCorruptStateIsBackedUp(t *testing.T) {
	dir := testutil.TempDir(t)
	p := filepath.Join(dir, "ftpup.state.json")
	if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	warns := s.Warnings()
	if len(warns) == 0 || !strings.Contains(warns[0], "corrupt") {
		t.Fatalf("warnings = %v", warns)
	}
	matches, _ := filepath.Glob(p + ".corrupt-*")
	if len(matches) != 1 {
		t.Fatalf("expected one backup, got %v", matches)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("original state file should be gone")
	}
}

func TestConcurrentMutations(t *testing.T) {
	p := filepath.Join(testutil.TempDir(t), "ftpup.state.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.AddPendingDelete(filepath.Join("x", string(rune('a'+i))), time.Now())
			s.AddReport(ReportItem{Path: "x", Status: StatusOK})
			_ = s.Save()
		}(i)
	}
	wg.Wait()
	if len(s.PendingDeletes()) != 20 || len(s.PendingReport()) != 20 {
		t.Fatalf("deletes=%d reports=%d", len(s.PendingDeletes()), len(s.PendingReport()))
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.PendingDeletes()) != 20 {
		t.Fatalf("persisted deletes = %d", len(got.PendingDeletes()))
	}
}

func TestMissingStateStartsEmpty(t *testing.T) {
	s, err := Load(filepath.Join(testutil.TempDir(t), "nope.json"))
	if err != nil {
		t.Fatal(err)
	}
	if s.BatchSeq() != 0 || len(s.PendingDeletes()) != 0 || len(s.PendingReport()) != 0 {
		t.Fatalf("state not empty")
	}
}

func TestIncrementDeleteAttempts(t *testing.T) {
	s, _ := Load(filepath.Join(testutil.TempDir(t), "s.json"))
	s.AddPendingDelete("a", time.Now())
	s.IncrementDeleteAttempts("a")
	s.IncrementDeleteAttempts("b")
	if s.PendingDeletes()[0].Attempts != 1 {
		t.Fatalf("attempts = %d", s.PendingDeletes()[0].Attempts)
	}
}
