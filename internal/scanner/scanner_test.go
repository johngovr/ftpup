package scanner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/logging"
	"github.com/johngovr/ftpup/internal/testutil"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) Now() time.Time { return f.t }

func write(t *testing.T, path string, data string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
}

func newScanner(t *testing.T, cfg Config) *Scanner {
	t.Helper()
	return New(cfg, &fakeClock{t: time.Now()}, logging.NewForTest(logging.Error))
}

func TestStabilityWindow(t *testing.T) {
	dir := testutil.TempDir(t)
	f := filepath.Join(dir, "a.txt")
	base := time.Now()
	write(t, f, "one", base)

	s := newScanner(t, Config{Dir: dir, Recursive: true, Stability: 15 * time.Second, IncludeExisting: true})

	if got := s.Scan(base); len(got) != 0 {
		t.Fatalf("new file should not be eligible: %v", got)
	}
	if got := s.Scan(base.Add(14 * time.Second)); len(got) != 0 {
		t.Fatalf("file too fresh: %v", got)
	}
	if got := s.Scan(base.Add(15 * time.Second)); len(got) != 1 || got[0] != f {
		t.Fatalf("expected eligible file, got %v", got)
	}
	// Already emitted; stays quiet.
	if got := s.Scan(base.Add(20 * time.Second)); len(got) != 0 {
		t.Fatalf("file should only be emitted once: %v", got)
	}

	// A change inside the window restarts the timer.
	write(t, f, "two", base.Add(25*time.Second))
	if got := s.Scan(base.Add(25 * time.Second)); len(got) != 0 {
		t.Fatalf("changed file should reset: %v", got)
	}
	if got := s.Scan(base.Add(39 * time.Second)); len(got) != 0 {
		t.Fatalf("not stable yet: %v", got)
	}
	if got := s.Scan(base.Add(40 * time.Second)); len(got) != 1 {
		t.Fatalf("expected eligible after reset, got %v", got)
	}
}

func TestIgnoreRules(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	write(t, filepath.Join(dir, "keep.txt"), "x", base.Add(-time.Minute))
	write(t, filepath.Join(dir, "empty.bin"), "", base.Add(-time.Minute))
	write(t, filepath.Join(dir, ".hidden"), "x", base.Add(-time.Minute))
	write(t, filepath.Join(dir, "sync.tmp"), "x", base.Add(-time.Minute))

	s := newScanner(t, Config{
		Dir: dir, Recursive: true, Stability: time.Second,
		IncludeExisting: true, IgnoreZeroByte: true,
		IgnorePatterns: []string{".tmp"},
	})
	got := s.Scan(base.Add(2 * time.Second))
	if len(got) != 1 || filepath.Base(got[0]) != "keep.txt" {
		t.Fatalf("eligible = %v", got)
	}
}

func TestRecursiveAndDepth(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	root := filepath.Join(dir, "root.txt")
	one := filepath.Join(dir, "sub", "one.txt")
	two := filepath.Join(dir, "sub", "deep", "two.txt")
	for _, f := range []string{root, one, two} {
		write(t, f, "x", base.Add(-time.Minute))
	}
	at := base.Add(2 * time.Second)

	flat := newScanner(t, Config{Dir: dir, Recursive: false, Stability: time.Second, IncludeExisting: true})
	got := flat.Scan(at)
	if len(got) != 1 || got[0] != root {
		t.Fatalf("flat scan = %v", got)
	}

	limited := newScanner(t, Config{Dir: dir, Recursive: true, Depth: 1, Stability: time.Second, IncludeExisting: true})
	got = limited.Scan(at)
	if len(got) != 2 {
		t.Fatalf("depth 1 scan = %v", got)
	}

	full := newScanner(t, Config{Dir: dir, Recursive: true, Stability: time.Second, IncludeExisting: true})
	if got := full.Scan(at); len(got) != 3 {
		t.Fatalf("full scan = %v", got)
	}
}

func TestFailedDirExcluded(t *testing.T) {
	root := testutil.TempDir(t)
	failed := filepath.Join(root, "failed")
	base := time.Now()
	write(t, filepath.Join(root, "ok.txt"), "x", base.Add(-time.Minute))
	write(t, filepath.Join(failed, "bad.txt"), "x", base.Add(-time.Minute))

	s := newScanner(t, Config{
		Dir: root, Recursive: true, Stability: time.Second,
		IncludeExisting: true, FailedDir: failed,
	})
	got := s.Scan(base.Add(2 * time.Second))
	if len(got) != 1 || filepath.Base(got[0]) != "ok.txt" {
		t.Fatalf("failed dir not excluded: %v", got)
	}
}

func TestIncludeExistingFalse(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	f := filepath.Join(dir, "old.txt")
	write(t, f, "x", base.Add(-time.Minute))

	s := newScanner(t, Config{Dir: dir, Recursive: true, Stability: time.Second, IncludeExisting: false})
	if got := s.Scan(base); len(got) != 0 {
		t.Fatalf("existing file should be ignored: %v", got)
	}
	if got := s.Scan(base.Add(10 * time.Second)); len(got) != 0 {
		t.Fatalf("existing file should stay ignored: %v", got)
	}

	write(t, f, "y", base.Add(11*time.Second))
	s.Scan(base.Add(11 * time.Second))
	if got := s.Scan(base.Add(13 * time.Second)); len(got) != 1 {
		t.Fatalf("modified existing file should become eligible: %v", got)
	}
}

func TestRearm(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	f := filepath.Join(dir, "a.txt")
	write(t, f, "x", base.Add(-time.Minute))

	clock := &fakeClock{t: base.Add(2 * time.Second)}
	s := New(Config{Dir: dir, Recursive: true, Stability: time.Second, IncludeExisting: true}, clock, logging.NewForTest(logging.Error))
	if got := s.Scan(base.Add(2 * time.Second)); len(got) != 1 {
		t.Fatalf("expected eligible: %v", got)
	}
	s.Rearm(f)
	if got := s.Scan(base.Add(3 * time.Second)); len(got) != 1 {
		t.Fatalf("expected re-armed file: %v", got)
	}
}

// TestRunScanNowScansImmediately locks the retry-now seam: with the polling
// interval set to an hour and fsnotify disabled, only ScanNow can surface an
// eligible file.
func TestRunScanNowScansImmediately(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	s := New(Config{
		Dir: dir, Recursive: true, Stability: time.Second,
		ScanInterval: time.Hour, IncludeExisting: true, UseFSNotify: false,
	}, &fakeClock{t: base.Add(2 * time.Second)}, logging.NewForTest(logging.Error))

	out := make(chan string, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = s.Run(ctx, out) }()

	// Let the initial scan settle; the directory is still empty.
	time.Sleep(100 * time.Millisecond)
	write(t, filepath.Join(dir, "a.txt"), "x", base.Add(-time.Minute))

	s.ScanNow()
	select {
	case p := <-out:
		if filepath.Base(p) != "a.txt" {
			t.Fatalf("unexpected eligible file %s", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ScanNow did not trigger an immediate scan")
	}
}

func TestMultipleRoots(t *testing.T) {
	d1 := testutil.TempDir(t)
	d2 := testutil.TempDir(t)
	base := time.Now()
	f1 := filepath.Join(d1, "a.txt")
	f2 := filepath.Join(d2, "b.txt")
	write(t, f1, "one", base.Add(-time.Minute))
	write(t, f2, "two", base.Add(-time.Minute))

	s := newScanner(t, Config{
		Dirs: []string{d1, d2}, Recursive: true,
		Stability: time.Second, IncludeExisting: true,
	})
	got := s.Scan(base.Add(2 * time.Second))
	if len(got) != 2 {
		t.Fatalf("eligible = %v", got)
	}
	if !(got[0] == f1 || got[0] == f2) || !(got[1] == f1 || got[1] == f2) || got[0] == got[1] {
		t.Fatalf("eligible = %v, want both %s and %s", got, f1, f2)
	}
}

func TestIncludeExtensions(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	csv := filepath.Join(dir, "data.csv")
	txt := filepath.Join(dir, "notes.txt")
	xml := filepath.Join(dir, "report.XML")
	for _, f := range []string{csv, txt, xml} {
		write(t, f, "x", base.Add(-time.Minute))
	}

	s := newScanner(t, Config{
		Dir: dir, Recursive: true, Stability: time.Second,
		IncludeExisting: true, IncludeExtensions: []string{".csv", ".xml"},
	})
	got := s.Scan(base.Add(2 * time.Second))
	if len(got) != 2 || got[0] != csv || got[1] != xml {
		t.Fatalf("eligible = %v, want [%s %s]", got, csv, xml)
	}
}

func TestMinAge(t *testing.T) {
	dir := testutil.TempDir(t)
	base := time.Now()
	f := filepath.Join(dir, "a.txt")
	write(t, f, "x", base)

	s := newScanner(t, Config{
		Dir: dir, Recursive: true, Stability: time.Second,
		MinAge: 10 * time.Second, IncludeExisting: true,
	})
	if got := s.Scan(base.Add(5 * time.Second)); len(got) != 0 {
		t.Fatalf("file younger than min age should not be eligible: %v", got)
	}
	if got := s.Scan(base.Add(10 * time.Second)); len(got) != 1 || got[0] != f {
		t.Fatalf("expected eligible at min age: %v", got)
	}
}
