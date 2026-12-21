package logging

import (
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
)

// TestWritePreservesMessageText guards the regression where a one-character
// secret ("1") was registered for whole-message redaction, rewriting unrelated
// log content such as the path segment "tsub1" or the counter "pending=1".
func TestWritePreservesMessageText(t *testing.T) {
	var buf bytes.Buffer
	l := &Logger{level: Debug, out: log.New(&buf, "", log.LstdFlags)}

	l.Debugf("record result local=%s status=ok", `d:\apps\ftpup\test\update\tsub1\最浪漫的事 - 赵咏�?mp3`)
	l.Debugf("report idle wait idle=%s threshold=%s pending=%d", "4s", "30m0s", 1)

	out := buf.String()
	for _, want := range []string{"tsub1", "pending=1", "status=ok"} {
		if !strings.Contains(out, want) {
			t.Fatalf("log output lost %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "***") {
		t.Fatalf("log output was modified:\n%s", out)
	}
}

func testLogConfig(t *testing.T, interval time.Duration) (*config.Config, string) {
	t.Helper()
	cfg := config.Defaults()
	cfg.General.LogFile = filepath.Join(testutil.TempDir(t), "logs", "ftpup.log")
	cfg.General.LogFlushInterval = config.Duration(interval)
	return cfg, cfg.General.LogFile
}

func TestLogFlushIntervalSyncsPeriodically(t *testing.T) {
	cfg, path := testLogConfig(t, 15*time.Millisecond)
	var syncs atomic.Int64
	l, err := newFileWithSync(path, cfg, func(*os.File) error {
		syncs.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	l.Infof("periodic sync line")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && syncs.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if syncs.Load() == 0 {
		t.Fatal("periodic flush did not call Sync")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[INFO] periodic sync line") {
		t.Fatalf("log content = %q", data)
	}
}

func TestLogFlushIntervalZeroDisablesPeriodicSync(t *testing.T) {
	cfg, path := testLogConfig(t, 0)
	var syncs atomic.Int64
	l, err := newFileWithSync(path, cfg, func(*os.File) error {
		syncs.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Infof("no periodic sync")
	time.Sleep(80 * time.Millisecond)
	if got := syncs.Load(); got != 0 {
		t.Fatalf("syncs with interval 0 = %d, want 0", got)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if got := syncs.Load(); got != 1 {
		t.Fatalf("syncs after Close = %d, want 1", got)
	}
}

func TestLogCloseFlushesAndStopsTicker(t *testing.T) {
	cfg, path := testLogConfig(t, time.Hour)
	var syncs atomic.Int64
	l, err := newFileWithSync(path, cfg, func(*os.File) error {
		syncs.Add(1)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Warnf("flush me before close")
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := syncs.Load(); got != 1 {
		t.Fatalf("syncs after Close = %d, want 1", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[WARN] flush me before close") {
		t.Fatalf("log content = %q", data)
	}
	// Close is idempotent and must not call Sync again.
	if err := l.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := syncs.Load(); got != 1 {
		t.Fatalf("syncs after second Close = %d, want 1", got)
	}
}

func TestLogSyncFailureIsReportedWithoutBreakingWriter(t *testing.T) {
	cfg, path := testLogConfig(t, 10*time.Millisecond)
	boom := errors.New("disk sync failed")
	var syncs atomic.Int64
	l, err := newFileWithSync(path, cfg, func(*os.File) error {
		syncs.Add(1)
		return boom
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = w
	defer func() { os.Stderr = oldStderr }()

	var mu sync.Mutex
	var captured bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(&captured, r)
	}()

	l.Infof("first line before failed flush")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && syncs.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	l.Infof("second line after failed flush")
	closeErr := l.Close()

	_ = w.Close()
	os.Stderr = oldStderr
	<-done

	if syncs.Load() == 0 {
		t.Fatal("periodic Sync was not attempted")
	}
	if closeErr == nil || !errors.Is(closeErr, boom) {
		t.Fatalf("Close error = %v, want sync failure", closeErr)
	}
	mu.Lock()
	errText := captured.String()
	mu.Unlock()
	if !strings.Contains(errText, "[ERROR] log sync") || !strings.Contains(errText, "disk sync failed") {
		t.Fatalf("sync failure not reported to stderr: %q", errText)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "first line before failed flush") ||
		!strings.Contains(string(data), "second line after failed flush") {
		t.Fatalf("writer stopped after sync failure: %q", data)
	}
}

func TestRotatingFileBackupsAndSyncBeforeRotate(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "ftpup.log")
	fixed := time.Date(2026, 12, 21, 10, 11, 12, 345_000_000, time.Local)
	var syncCalls atomic.Int64
	r := &rotatingFile{
		path:       path,
		maxBytes:   20,
		maxBackups: 5,
		now:        func() time.Time { return fixed },
		syncFn: func(*os.File) error {
			syncCalls.Add(1)
			return nil
		},
	}
	if _, err := r.Write([]byte("first-line\n")); err != nil { // 11 bytes
		t.Fatal(err)
	}
	if _, err := r.Write([]byte("second-line\n")); err != nil { // would exceed 20
		t.Fatal(err)
	}
	if syncCalls.Load() < 1 {
		t.Fatal("rotation did not Sync the old file first")
	}
	backups, err := filepath.Glob(filepath.Join(dir, "ftpup-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 || filepath.Base(backups[0]) != "ftpup-2026-12-21T10-11-12.345.log" {
		t.Fatalf("backups = %v", backups)
	}
	backup, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != "first-line\n" {
		t.Fatalf("backup content = %q", backup)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != "second-line\n" {
		t.Fatalf("current content = %q", current)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRotatingFilePrunesBackups(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "ftpup.log")
	calls := 0
	r := &rotatingFile{
		path:       path,
		maxBytes:   10,
		maxBackups: 2,
		now: func() time.Time {
			calls++
			return time.Date(2026, 12, 21, 10, 0, calls, 0, time.Local)
		},
	}
	for i := 0; i < 4; i++ {
		if _, err := r.Write([]byte("12345678\n")); err != nil { // 9 bytes; triggers rotation after first
			t.Fatal(err)
		}
	}
	backups, err := filepath.Glob(filepath.Join(dir, "ftpup-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 2 {
		t.Fatalf("backups = %v, want 2", backups)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLoggerLevelFilteringUnchanged(t *testing.T) {
	cfg, path := testLogConfig(t, 0)
	l, err := newFileWithSync(path, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Debugf("hidden debug")
	l.Infof("visible info")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hidden debug") || !strings.Contains(string(data), "visible info") {
		t.Fatalf("level filter content = %q", data)
	}
}
