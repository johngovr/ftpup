package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/logging"
	"github.com/johngovr/ftpup/internal/mailer"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
	"github.com/johngovr/ftpup/internal/uploader"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) Now() time.Time          { return f.t }
func (f *fakeClock) Advance(d time.Duration) { f.t = f.t.Add(d) }

type fakeMailer struct {
	mu   sync.Mutex
	sent []mailer.Batch
	err  error
}

func (m *fakeMailer) Send(b mailer.Batch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, b)
	return nil
}

func (m *fakeMailer) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sent)
}

func testConfig(t *testing.T, watchDir, failedDir string) *config.Config {
	t.Helper()
	cfg := config.Defaults()
	cfg.Watch.Dir = watchDir
	cfg.Watch.StabilitySeconds = 1
	cfg.Watch.ScanIntervalSeconds = 1
	cfg.Watch.IncludeExisting = true
	cfg.Remote.Host = "example.com"
	cfg.Remote.User = "backup"
	cfg.Remote.BasePath = "/upload"
	cfg.Remote.FailedDir = failedDir
	cfg.Remote.Retries = 1
	cfg.Remote.RetryBackoffDurations = []time.Duration{0}
	cfg.Remote.Concurrency = 1
	cfg.Delete.AfterUpload = config.Duration(5 * time.Minute)
	cfg.Delete.RetryInterval = config.Duration(time.Minute)
	cfg.Report.BatchSize = 50
	cfg.Report.IdleFlush = config.Duration(30 * time.Minute)
	cfg.SMTP.Host = "smtp.example.com"
	cfg.SMTP.To = []string{"ops@example.com"}
	cfg.General.LogFile = filepath.Join(testutil.TempDir(t), "ftpup.log")
	cfg.General.StateDB = filepath.Join(testutil.TempDir(t), "ftpup.state.db")
	return cfg
}

func newTestApp(t *testing.T, cfg *config.Config, fs *uploader.FakeFS) (*App, *state.Store, *fakeMailer) {
	t.Helper()
	store, err := state.Load(cfg.General.StateDB, cfg.General.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mail := &fakeMailer{}
	a := New(cfg, store, fs.Factory(), mail, logging.NewForTest(logging.Error))
	return a, store, mail
}

func writeFile(t *testing.T, path, data string) os.FileInfo {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestProcessUploadAndDelayedDelete(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	failed := filepath.Join(dir, "failed")
	cfg := testConfig(t, watch, failed)
	fs := uploader.NewFakeFS()
	a, store, _ := newTestApp(t, cfg, fs)
	clock := &fakeClock{t: time.Now()}
	a.SetClock(clock)

	local := filepath.Join(watch, "a.txt")
	writeFile(t, local, "hello")
	target, _ := fs.Factory()()

	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusOK || r.item.Error != "" {
		t.Fatalf("result = %+v", r)
	}
	if !strings.HasSuffix(r.item.RemotePath, "/upload/a.txt") {
		t.Fatalf("remote path = %s", r.item.RemotePath)
	}
	if fs.UploadCount() != 1 {
		t.Fatalf("uploads = %d", fs.UploadCount())
	}
	a.handleResult(r)
	reports, err := store.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(reports); got != 1 {
		t.Fatalf("pending report = %d", got)
	}
	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(deletes); got != 1 {
		t.Fatalf("pending delete = %d", got)
	}

	clock.Advance(4 * time.Minute)
	a.processDeletes(clock.Now())
	if _, err := os.Stat(local); err != nil {
		t.Fatalf("file deleted too early: %v", err)
	}
	clock.Advance(2 * time.Minute)
	a.processDeletes(clock.Now())
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("file should be deleted, err=%v", err)
	}
	after, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if got := len(after); got != 0 {
		t.Fatalf("pending delete after cleanup = %d", got)
	}
}

func TestProcessSkippedSame(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "a.txt")
	info := writeFile(t, local, "hello")
	fs.Put("/upload/a.txt", info.Size(), info.ModTime())

	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusSkippedSame {
		t.Fatalf("status = %s", r.item.Status)
	}
	if fs.UploadCount() != 0 {
		t.Fatalf("should not upload, got %d", fs.UploadCount())
	}
}

func TestProcessSkippedExists(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "a.txt")
	info := writeFile(t, local, "hello")
	fs.Put("/upload/a.txt", info.Size(), info.ModTime().Add(time.Hour))

	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusSkippedExists {
		t.Fatalf("status = %s", r.item.Status)
	}
	if fs.UploadCount() != 0 {
		t.Fatalf("should not upload, got %d", fs.UploadCount())
	}
}

func TestProcessOverwrite(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Remote.ExistPolicy = "overwrite"
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "a.txt")
	info := writeFile(t, local, "hello")
	fs.Put("/upload/a.txt", info.Size()+100, info.ModTime())

	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusOverwritten {
		t.Fatalf("status = %s", r.item.Status)
	}
	if fs.UploadCount() != 1 {
		t.Fatalf("uploads = %d", fs.UploadCount())
	}
}

func TestRetriesExhaustedMovesToFailedDir(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	failed := filepath.Join(dir, "failed")
	cfg := testConfig(t, watch, failed)
	fs := uploader.NewFakeFS()
	fs.UploadHook = func(_, _ string) error { return errors.New("boom") }
	a, store, _ := newTestApp(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "sub", "a.txt")
	writeFile(t, local, "hello")

	// Pre-create a conflicting destination so a timestamp suffix is added.
	// preserve_relative_path defaults to false, so the archive flattens just
	// like the upload would.
	existing := filepath.Join(failed, "a.txt")
	writeFile(t, existing, "old")

	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusFailed {
		t.Fatalf("status = %s (%+v)", r.item.Status, r)
	}
	if r.item.Attempts != 2 {
		t.Fatalf("attempts = %d", r.item.Attempts)
	}
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("local file should be moved away, err=%v", err)
	}
	matches, _ := filepath.Glob(filepath.Join(failed, "a.*.txt"))
	if len(matches) != 1 {
		t.Fatalf("expected timestamped failed file, got %v", matches)
	}
	a.handleResult(r)
	reports, err := store.PendingReport()
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports[0].Status != state.StatusFailed {
		t.Fatalf("pending report = %+v", reports)
	}
	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 0 {
		t.Fatalf("failed upload must not schedule delete")
	}
}

// TestFailedDirMatchesUploadPath locks the archive and the upload together:
// the failed-directory copy lands at the same relative path the upload would
// have used, for both settings of preserve_relative_path.
func TestFailedDirMatchesUploadPath(t *testing.T) {
	for _, preserve := range []bool{false, true} {
		t.Run(fmt.Sprintf("preserve=%t", preserve), func(t *testing.T) {
			dir := testutil.TempDir(t)
			watch := filepath.Join(dir, "update")
			failed := filepath.Join(dir, "ftpup-failed")
			cfg := testConfig(t, watch, failed)
			cfg.Remote.BasePath = "tobearch"
			cfg.Remote.PreserveRelativePath = preserve
			fs := uploader.NewFakeFS()
			fs.UploadHook = func(_, _ string) error { return errors.New("boom") }
			a, _, _ := newTestApp(t, cfg, fs)

			local := filepath.Join(watch, "tsub1", "a.mp3")
			writeFile(t, local, "hello")
			target, _ := fs.Factory()()

			r := a.process(context.Background(), target, local)
			if r.item.Status != state.StatusFailed {
				t.Fatalf("status = %s (%+v)", r.item.Status, r)
			}
			relRemote := strings.TrimPrefix(r.item.RemotePath, cfg.Remote.BasePath+"/")
			dest := filepath.Join(failed, filepath.FromSlash(relRemote))
			if _, err := os.Stat(dest); err != nil {
				t.Fatalf("failed archive %s missing: %v", dest, err)
			}
			if _, err := os.Stat(local); !os.IsNotExist(err) {
				t.Fatalf("local file should be moved away, err=%v", err)
			}
		})
	}
}

func TestHandleResultNoDeleteWhenDisabled(t *testing.T) {
	dir := testutil.TempDir(t)
	cfg := testConfig(t, filepath.Join(dir, "inbox"), filepath.Join(dir, "failed"))
	cfg.Delete.Enabled = false
	a, store, _ := newTestApp(t, cfg, uploader.NewFakeFS())

	for _, status := range []state.Status{state.StatusOK, state.StatusSkippedSame, state.StatusOverwritten} {
		a.handleResult(result{item: state.ReportItem{Path: string(status) + ".txt", Status: status}})
	}

	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 0 {
		t.Fatalf("pending delete = %d, want 0 when delete.enabled = false", len(deletes))
	}
}

func TestProcessKeepsLocalFileWhenDeleteDisabled(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Delete.Enabled = false
	fs := uploader.NewFakeFS()
	a, store, _ := newTestApp(t, cfg, fs)
	clock := &fakeClock{t: time.Now()}
	a.SetClock(clock)

	local := filepath.Join(watch, "a.txt")
	writeFile(t, local, "hello")
	target, _ := fs.Factory()()

	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusOK {
		t.Fatalf("status = %s", r.item.Status)
	}
	a.handleResult(r)
	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 0 {
		t.Fatalf("pending delete = %d, want 0", len(deletes))
	}

	// Even past after_upload, the local file must survive.
	clock.Advance(cfg.Delete.AfterUpload.D() + time.Minute)
	a.processDeletes(clock.Now())
	if _, err := os.Stat(local); err != nil {
		t.Fatalf("local file deleted although delete.enabled = false: %v", err)
	}
}

func TestRecoverClearsStalePendingDeletesWhenDisabled(t *testing.T) {
	dir := testutil.TempDir(t)
	cfg := testConfig(t, filepath.Join(dir, "inbox"), filepath.Join(dir, "failed"))
	a, store, _ := newTestApp(t, cfg, uploader.NewFakeFS())

	// Simulate rows left over from a run with deletion enabled.
	if err := store.AddPendingDelete(filepath.Join(dir, "old.txt"), time.Now(), state.StatusOK); err != nil {
		t.Fatal(err)
	}

	cfg.Delete.Enabled = false
	a.cfg = cfg
	a.recover()
	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 0 {
		t.Fatalf("stale pending deletes = %d, want 0 after recover with delete disabled", len(deletes))
	}
}

func TestRemotePathPreservesRelative(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Remote.PreserveRelativePath = true
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)

	local := filepath.Join(watch, "sub", "deep", "a.txt")
	if got := a.remotePath(local); got != "/upload/sub/deep/a.txt" {
		t.Fatalf("remote path = %s", got)
	}
}

func TestRunEndToEnd(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Watch.ScanIntervalSeconds = 1
	cfg.Watch.StabilitySeconds = 1
	cfg.Delete.AfterUpload = config.Duration(time.Hour)
	cfg.Report.BatchSize = 1
	cfg.General.LogFile = filepath.Join(dir, "ftpup.log")
	fs := uploader.NewFakeFS()
	a, _, mail := newTestApp(t, cfg, fs)

	local := filepath.Join(watch, "a.txt")
	writeFile(t, local, "hello")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if mail.count() > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if mail.count() == 0 {
		t.Fatal("expected a batch e-mail")
	}
	if fs.UploadCount() == 0 {
		t.Fatal("expected an upload")
	}
}

func TestRealClockUsesConfiguredLocation(t *testing.T) {
	loc := time.FixedZone("plus1", 3600)
	c := realClock{loc: loc}
	if _, off := c.Now().Zone(); off != 3600 {
		t.Fatalf("offset = %d, want 3600", off)
	}
}

func TestHandleResultOnlyDeletesVerifiedUploads(t *testing.T) {
	dir := testutil.TempDir(t)
	cfg := testConfig(t, filepath.Join(dir, "inbox"), filepath.Join(dir, "failed"))
	a, store, _ := newTestApp(t, cfg, uploader.NewFakeFS())

	for _, tc := range []struct {
		path   string
		status state.Status
		delete bool
	}{
		{"ok.txt", state.StatusOK, true},
		{"same.txt", state.StatusSkippedSame, true},
		{"overwrote.txt", state.StatusOverwritten, true},
		{"exists.txt", state.StatusSkippedExists, false},
		{"failed.txt", state.StatusFailed, false},
	} {
		a.handleResult(result{item: state.ReportItem{Path: tc.path, Status: tc.status}})
	}

	want := map[string]bool{"ok.txt": true, "same.txt": true, "overwrote.txt": true}
	got := map[string]bool{}
	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range deletes {
		got[d.Path] = true
	}
	for _, tc := range []string{"ok.txt", "same.txt", "overwrote.txt", "exists.txt", "failed.txt"} {
		if got[tc] != want[tc] {
			t.Errorf("pending delete for %s = %v, want %v", tc, got[tc], want[tc])
		}
	}
}

func TestRemotePathFlattensSubdirByDefault(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "update")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Remote.BasePath = "tobearch"
	a, _, _ := newTestApp(t, cfg, uploader.NewFakeFS())

	local := filepath.Join(watch, "tsub1", "a.mp3")
	if got := a.remotePath(local); got != "tobearch/a.mp3" {
		t.Fatalf("remote path = %s, want flattened tobearch/a.mp3", got)
	}
}

func TestProcessMirrorsSubdirWhenPreserveEnabled(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "update")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Remote.BasePath = "tobearch"
	cfg.Remote.PreserveRelativePath = true
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)

	local := filepath.Join(watch, "tsub1", "a.mp3")
	writeFile(t, local, "hello")
	target, _ := fs.Factory()()

	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusOK {
		t.Fatalf("status = %s error = %q", r.item.Status, r.item.Error)
	}
	if r.item.RemotePath != "tobearch/tsub1/a.mp3" {
		t.Fatalf("remote path = %s", r.item.RemotePath)
	}
	if _, ok := fs.Get("tobearch/tsub1/a.mp3"); !ok {
		t.Fatalf("uploaded files = %v", fs.Files)
	}
}

func TestRemotePathMultiRoot(t *testing.T) {
	dir := testutil.TempDir(t)
	r1 := filepath.Join(dir, "inbox1")
	r2 := filepath.Join(dir, "inbox2")
	cfg := testConfig(t, r1, filepath.Join(dir, "failed"))
	cfg.Watch.Dirs = []string{r1, r2}
	cfg.Remote.PreserveRelativePath = true
	a, _, _ := newTestApp(t, cfg, uploader.NewFakeFS())

	if got := a.remotePath(filepath.Join(r1, "a.txt")); got != "/upload/a.txt" {
		t.Fatalf("root1 path = %s", got)
	}
	if got := a.remotePath(filepath.Join(r2, "sub", "b.txt")); got != "/upload/sub/b.txt" {
		t.Fatalf("root2 path = %s", got)
	}
	// A file outside every root falls back to its base name.
	if got := a.remotePath(filepath.Join(dir, "other", "c.txt")); got != "/upload/c.txt" {
		t.Fatalf("outside path = %s", got)
	}
}

func TestRunMultipleWatchDirs(t *testing.T) {
	dir := testutil.TempDir(t)
	r1 := filepath.Join(dir, "inbox1")
	r2 := filepath.Join(dir, "inbox2")
	cfg := testConfig(t, r1, filepath.Join(dir, "failed"))
	cfg.Watch.Dirs = []string{r1, r2}
	cfg.Watch.ScanIntervalSeconds = 1
	cfg.Watch.StabilitySeconds = 1
	cfg.Delete.AfterUpload = config.Duration(time.Hour)
	cfg.Report.BatchSize = 2
	cfg.General.LogFile = filepath.Join(dir, "ftpup.log")
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)

	writeFile(t, filepath.Join(r1, "a.txt"), "one")
	writeFile(t, filepath.Join(r2, "b.txt"), "two")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && fs.UploadCount() < 2 {
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if fs.UploadCount() != 2 {
		t.Fatalf("uploads = %d, want 2", fs.UploadCount())
	}
	for _, remote := range []string{"/upload/a.txt", "/upload/b.txt"} {
		if _, ok := fs.Get(remote); !ok {
			t.Errorf("missing remote file %s", remote)
		}
	}
}

func pendingNotifications(t *testing.T, store *state.Store) []state.Notification {
	t.Helper()
	events, err := store.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func TestFileNotificationEmitted(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, store, _ := newTestApp(t, cfg, fs)
	clock := &fakeClock{t: time.Now()}
	a.SetClock(clock)

	local := filepath.Join(watch, "a.txt")
	writeFile(t, local, "hello")
	target, _ := fs.Factory()()

	r := a.process(context.Background(), target, local)
	a.handleResult(r)

	events := pendingNotifications(t, store)
	if len(events) != 1 {
		t.Fatalf("notifications = %d, want 1", len(events))
	}
	n := events[0]
	if n.Kind != state.NotificationFile || n.Severity != state.SeverityInfo {
		t.Fatalf("event = %+v", n)
	}
	if !strings.Contains(n.Title, "a.txt") || !strings.Contains(n.Body, "ok") {
		t.Fatalf("event content = %q / %q", n.Title, n.Body)
	}
	if n.Bytes != 5 {
		t.Fatalf("bytes = %d, want 5", n.Bytes)
	}
}

func TestSkippedNotificationGate(t *testing.T) {
	dir := testutil.TempDir(t)
	cfg := testConfig(t, filepath.Join(dir, "inbox"), filepath.Join(dir, "failed"))
	cfg.Notify.IncludeSkipped = false
	a, store, _ := newTestApp(t, cfg, uploader.NewFakeFS())
	now := time.Now()

	a.handleResult(result{item: state.ReportItem{
		Path: filepath.Join(dir, "skip.txt"), FileName: "skip.txt", Size: 1,
		Status: state.StatusSkippedSame, StartedAt: now, FinishedAt: now,
	}})
	if events := pendingNotifications(t, store); len(events) != 0 {
		t.Fatalf("skipped event emitted with include_skipped=false: %+v", events)
	}

	cfg.Notify.IncludeSkipped = true
	a.handleResult(result{item: state.ReportItem{
		Path: filepath.Join(dir, "skip.txt"), FileName: "skip.txt", Size: 1,
		Status: state.StatusSkippedSame, StartedAt: now, FinishedAt: now,
	}})
	events := pendingNotifications(t, store)
	if len(events) != 1 {
		t.Fatalf("skipped event not emitted with include_skipped=true: %d", len(events))
	}
}

func TestNotifyDisabledAndEventFilter(t *testing.T) {
	dir := testutil.TempDir(t)
	cfg := testConfig(t, filepath.Join(dir, "inbox"), filepath.Join(dir, "failed"))
	cfg.Notify.Enabled = false
	a, store, _ := newTestApp(t, cfg, uploader.NewFakeFS())
	now := time.Now()
	item := state.ReportItem{
		Path: filepath.Join(dir, "a.txt"), FileName: "a.txt", Size: 1,
		Status: state.StatusOK, StartedAt: now, FinishedAt: now,
	}
	a.handleResult(result{item: item})
	if events := pendingNotifications(t, store); len(events) != 0 {
		t.Fatalf("notify.enabled=false still emitted %d events", len(events))
	}

	cfg.Notify.Enabled = true
	cfg.Notify.Events = []string{"batch"}
	a.handleResult(result{item: item})
	if events := pendingNotifications(t, store); len(events) != 0 {
		t.Fatalf("file event emitted when events=[batch]: %+v", events)
	}
}

func TestRunEmitsBatchNotification(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Watch.ScanIntervalSeconds = 1
	cfg.Watch.StabilitySeconds = 1
	cfg.Delete.AfterUpload = config.Duration(time.Hour)
	cfg.Report.BatchSize = 1
	cfg.General.LogFile = filepath.Join(dir, "ftpup.log")
	fs := uploader.NewFakeFS()
	a, store, _ := newTestApp(t, cfg, fs)

	writeFile(t, filepath.Join(watch, "a.txt"), "hello")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	var batchEvent *state.Notification
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		events := pendingNotifications(t, store)
		if len(events) > 0 {
			for i := range events {
				if events[i].Kind == state.NotificationBatch {
					batchEvent = &events[i]
					break
				}
			}
			if batchEvent != nil {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if batchEvent == nil {
		t.Fatal("expected a batch notification event")
	}
	if !strings.Contains(batchEvent.Title, "批次 #1") || !strings.Contains(batchEvent.Body, "文件数: 1") {
		t.Fatalf("batch event = %+v", batchEvent)
	}
}

func TestBatchNotificationNotEmittedOnSendFailure(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Watch.ScanIntervalSeconds = 1
	cfg.Watch.StabilitySeconds = 1
	cfg.Report.BatchSize = 1
	cfg.General.LogFile = filepath.Join(dir, "ftpup.log")
	fs := uploader.NewFakeFS()
	a, store, mail := newTestApp(t, cfg, fs)
	mail.err = errors.New("smtp down")

	writeFile(t, filepath.Join(watch, "a.txt"), "hello")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	time.Sleep(2 * time.Second)
	for _, n := range pendingNotifications(t, store) {
		if n.Kind == state.NotificationBatch {
			t.Fatalf("batch event emitted although send failed: %+v", n)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	for _, n := range pendingNotifications(t, store) {
		if n.Kind == state.NotificationBatch {
			t.Fatalf("batch event emitted on shutdown although send failed: %+v", n)
		}
	}
}

type blockingMailer struct {
	started chan struct{}
	release chan struct{}
}

func (m *blockingMailer) Send(mailer.Batch) error {
	close(m.started)
	<-m.release
	return nil
}

func TestShutdownEmitsBatchNotificationForInFlightBatch(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Watch.ScanIntervalSeconds = 1
	cfg.Watch.StabilitySeconds = 1
	cfg.Report.BatchSize = 1
	cfg.Report.FlushOnShutdown = true
	cfg.General.LogFile = filepath.Join(dir, "ftpup.log")

	store, err := state.Load(cfg.General.StateDB, cfg.General.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	mail := &blockingMailer{started: make(chan struct{}), release: make(chan struct{})}
	a := New(cfg, store, uploader.NewFakeFS().Factory(), mail, logging.NewForTest(logging.Error))

	writeFile(t, filepath.Join(watch, "a.txt"), "hello")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	select {
	case <-mail.started:
	case <-time.After(15 * time.Second):
		t.Fatal("batch mail did not start")
	}
	cancel()
	close(mail.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not stop")
	}

	events := pendingNotifications(t, store)
	var batch *state.Notification
	for i := range events {
		if events[i].Kind == state.NotificationBatch {
			batch = &events[i]
			break
		}
	}
	if batch == nil {
		t.Fatalf("no batch notification after in-flight shutdown, events=%+v", events)
	}
	if !strings.Contains(batch.Title, "批次 #1") || !strings.Contains(batch.Body, "文件数: 1") {
		t.Fatalf("batch notification = %+v", batch)
	}
}

type memLogger struct {
	mu    sync.Mutex
	lines []string
}

func (m *memLogger) logf(level, format string, args ...any) {
	m.mu.Lock()
	m.lines = append(m.lines, level+" "+fmt.Sprintf(format, args...))
	m.mu.Unlock()
}

func (m *memLogger) Debugf(format string, args ...any) { m.logf("DEBUG", format, args...) }
func (m *memLogger) Infof(format string, args ...any)  { m.logf("INFO", format, args...) }
func (m *memLogger) Warnf(format string, args ...any)  { m.logf("WARN", format, args...) }
func (m *memLogger) Errorf(format string, args ...any) { m.logf("ERROR", format, args...) }

func (m *memLogger) has(level, substr string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.lines {
		if strings.HasPrefix(l, level+" ") && strings.Contains(l, substr) {
			return true
		}
	}
	return false
}

func newTestAppWithLog(t *testing.T, cfg *config.Config, fs *uploader.FakeFS) (*App, *state.Store, *memLogger) {
	t.Helper()
	store, err := state.Load(cfg.General.StateDB, cfg.General.Location)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	log := &memLogger{}
	a := New(cfg, store, fs.Factory(), &fakeMailer{}, log)
	return a, store, log
}

func TestUploadBeginLoggedAtInfo(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, _, log := newTestAppWithLog(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "a.txt")
	writeFile(t, local, "hello")
	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusOK {
		t.Fatalf("status = %s", r.item.Status)
	}
	if !log.has("INFO", "upload begin local="+local) {
		t.Fatal("missing INFO upload begin line")
	}
}

func TestSkippedFilesDoNotLogUploadBegin(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, _, log := newTestAppWithLog(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	same := filepath.Join(watch, "same.txt")
	info := writeFile(t, same, "hello")
	fs.Put("/upload/same.txt", info.Size(), info.ModTime())
	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, same)
	if r.item.Status != state.StatusSkippedSame {
		t.Fatalf("status = %s", r.item.Status)
	}
	if log.has("INFO", "upload begin") {
		t.Fatal("skipped_same produced an upload begin INFO line")
	}
	if !log.has("DEBUG", "skipped_same local="+same) {
		t.Fatal("missing DEBUG skipped_same details line")
	}
	if !log.has("DEBUG", "local_size=5") || !log.has("DEBUG", "remote_size=5") {
		t.Fatal("DEBUG skipped_same line lacks size/mtime details")
	}

	exists := filepath.Join(watch, "exists.txt")
	writeFile(t, exists, "hello")
	fs.Put("/upload/exists.txt", info.Size()+100, info.ModTime())
	cfg.Remote.ExistPolicy = "skip"
	target2, _ := fs.Factory()()
	if r := a.process(context.Background(), target2, exists); r.item.Status != state.StatusSkippedExists {
		t.Fatalf("status = %s", r.item.Status)
	}
	if log.has("INFO", "upload begin") {
		t.Fatal("skipped_exists produced an upload begin INFO line")
	}
}

func TestDeleteSkippedSameLogsWarnWithLocalPath(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, store, log := newTestAppWithLog(t, cfg, fs)
	clock := &fakeClock{t: time.Now()}
	a.SetClock(clock)

	local := filepath.Join(watch, "same.txt")
	info := writeFile(t, local, "hello")
	fs.Put("/upload/same.txt", info.Size(), info.ModTime())
	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusSkippedSame {
		t.Fatalf("status = %s", r.item.Status)
	}
	a.handleResult(r)

	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 1 || deletes[0].Source != state.StatusSkippedSame {
		t.Fatalf("pending deletes = %+v, want one skipped_same source", deletes)
	}

	clock.Advance(cfg.Delete.AfterUpload.D() + time.Minute)
	a.processDeletes(clock.Now())
	if _, err := os.Stat(local); !os.IsNotExist(err) {
		t.Fatalf("skipped_same local file not deleted: %v", err)
	}
	if !log.has("WARN", "deleted "+local+" after skipped_same") {
		t.Fatal("missing WARN deletion log with local path for skipped_same")
	}
	if log.has("INFO", "deleted "+local+" after upload") {
		t.Fatal("skipped_same deletion must not be logged at INFO")
	}
}

func TestDeleteUploadedLogsInfo(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	fs := uploader.NewFakeFS()
	a, store, log := newTestAppWithLog(t, cfg, fs)
	clock := &fakeClock{t: time.Now()}
	a.SetClock(clock)

	local := filepath.Join(watch, "new.txt")
	writeFile(t, local, "hello")
	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusOK {
		t.Fatalf("status = %s", r.item.Status)
	}
	a.handleResult(r)

	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 1 || deletes[0].Source != state.StatusOK {
		t.Fatalf("pending deletes = %+v, want one ok source", deletes)
	}

	clock.Advance(cfg.Delete.AfterUpload.D() + time.Minute)
	a.processDeletes(clock.Now())
	if !log.has("INFO", "deleted "+local+" after upload") {
		t.Fatal("missing INFO deletion log for uploaded file")
	}
}

func TestDeleteSkippedSameDisabled(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Delete.SkippedSame = false
	fs := uploader.NewFakeFS()
	a, store, _ := newTestAppWithLog(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "same.txt")
	info := writeFile(t, local, "hello")
	fs.Put("/upload/same.txt", info.Size(), info.ModTime())
	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.Status != state.StatusSkippedSame {
		t.Fatalf("status = %s", r.item.Status)
	}
	a.handleResult(r)

	deletes, err := store.PendingDeletes()
	if err != nil {
		t.Fatal(err)
	}
	if len(deletes) != 0 {
		t.Fatalf("pending deletes = %d, want 0 when delete.skipped_same = false", len(deletes))
	}
}

type failingTarget struct{ closed *int }

func (t *failingTarget) Stat(context.Context, string) (uploader.RemoteFile, error) {
	return uploader.RemoteFile{}, uploader.ErrNotExist
}
func (t *failingTarget) MkdirAll(context.Context, string) error { return nil }
func (t *failingTarget) Upload(context.Context, string, string, uploader.UploadOptions) error {
	return errors.New("boom")
}
func (t *failingTarget) Rename(context.Context, string, string) error { return nil }
func (t *failingTarget) Close() error {
	*t.closed = *t.closed + 1
	return nil
}

func TestFailedAttemptRetriesWithFreshTarget(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	cfg := testConfig(t, watch, filepath.Join(dir, "failed"))
	cfg.Remote.Retries = 1
	fs := uploader.NewFakeFS()
	a, _, log := newTestAppWithLog(t, cfg, fs)
	a.SetClock(&fakeClock{t: time.Now()})

	local := filepath.Join(watch, "a.txt")
	writeFile(t, local, "hello")
	fresh, _ := fs.Factory()()

	closed := 0
	calls := 0
	factory := func() (uploader.Target, error) {
		calls++
		if calls == 1 {
			return &failingTarget{closed: &closed}, nil
		}
		return fresh, nil
	}

	r := a.processWithFactory(context.Background(), nil, factory, local)
	if r.item.Status != state.StatusOK {
		t.Fatalf("status = %s, want ok", r.item.Status)
	}
	if calls != 2 {
		t.Fatalf("factory calls = %d, want 2 (fresh target per attempt)", calls)
	}
	if closed != 1 {
		t.Fatalf("failed target closes = %d, want 1", closed)
	}
	if r.target == nil {
		t.Fatal("result target is nil after successful retry")
	}
	if !log.has("WARN", "attempt 1/2 failed") {
		t.Fatal("missing WARN for the first failed attempt")
	}
}
