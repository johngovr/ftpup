package app

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/testutil"
	"github.com/johngovr/ftpup/internal/uploader"
)

// TestSnapshotReportsInFlightPauseAndQueue locks the live status snapshot end
// to end: a blocked upload is reported in flight, a pause is reflected, and a
// file that arrives while paused shows up as queue depth.
func TestSnapshotReportsInFlightPauseAndQueue(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Remote.Concurrency = 1
	cfg.Report.BatchSize = 100

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	fs := uploader.NewFakeFS()
	fs.UploadHook = func(_, _ string) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	a, _, _ := newTestApp(t, cfg, fs)

	inbox := filepath.Join(watch, "a.txt")
	writeFile(t, inbox, "hello")
	stop := startRun(t, a)
	defer stop()

	waitFor(t, func() bool { return a.Snapshot().InFlight == 1 }, 15*time.Second)
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("upload did not start")
	}

	snap := a.Snapshot()
	if snap.Paused {
		t.Fatal("a fresh daemon must not be paused")
	}
	if !snap.Connected {
		t.Fatal("a fresh daemon must report a connection")
	}
	if len(snap.Files) != 1 || snap.Files[0] != inbox {
		t.Fatalf("in-flight files = %v, want [%s]", snap.Files, inbox)
	}

	if err := a.Pause(); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	waitFor(t, func() bool { return a.Snapshot().Paused }, 5*time.Second)

	// A file that lands while paused waits in the queue.
	writeFile(t, filepath.Join(watch, "b.txt"), "world")
	waitFor(t, func() bool { return a.Snapshot().Queued >= 1 }, 20*time.Second)

	close(release)
	if err := a.Resume(); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	// Both files drain once resumed: nothing stays in flight or queued.
	waitFor(t, func() bool {
		s := a.Snapshot()
		return !s.Paused && s.InFlight == 0 && s.Queued == 0
	}, 20*time.Second)
}

// TestSnapshotReportsConnectionDrop locks the reconnect half of the snapshot: a
// transfer that drops the connection marks the daemon disconnected and bumps
// the reconnect counter.
func TestSnapshotReportsConnectionDrop(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	fs.UploadHook = func(_, _ string) error { return errors.New("connection reset") }
	a, _, _ := newTestApp(t, cfg, fs)

	writeFile(t, filepath.Join(watch, "a.txt"), "hello")
	stop := startRun(t, a)
	defer stop()

	waitFor(t, func() bool {
		snap := a.Snapshot()
		return snap.Reconnects >= 1 && !snap.Connected
	}, 20*time.Second)
}
