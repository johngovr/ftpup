package notify

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
)

type testLogger struct {
	mu       sync.Mutex
	warnings int
}

func (l *testLogger) Debugf(string, ...any) {}
func (l *testLogger) Infof(string, ...any)  {}
func (l *testLogger) Errorf(string, ...any) {}
func (l *testLogger) Warnf(string, ...any) {
	l.mu.Lock()
	l.warnings++
	l.mu.Unlock()
}

type fakeDisplayer struct {
	mu    sync.Mutex
	shown []state.Notification
	err   error
	calls int
}

func (d *fakeDisplayer) Display(_ context.Context, n state.Notification) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	if d.err != nil {
		return d.err
	}
	d.shown = append(d.shown, n)
	return nil
}

func (d *fakeDisplayer) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func (d *fakeDisplayer) setError(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

func (d *fakeDisplayer) events() []state.Notification {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]state.Notification(nil), d.shown...)
}

func openNotifyStore(t *testing.T) *state.Store {
	t.Helper()
	s, err := state.Load(filepath.Join(testutil.TempDir(t), "state.db"), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestNewFileEvent(t *testing.T) {
	now := time.Now()
	item := state.ReportItem{
		Path: "/in/report.csv", FileName: "report.csv", Size: 2048,
		Status: state.StatusOK, RemotePath: "/up/report.csv",
		StartedAt: now, FinishedAt: now.Add(1500 * time.Millisecond),
	}
	n := NewFileEvent(item, now)
	if n.Kind != state.NotificationFile || n.Severity != state.SeverityInfo {
		t.Fatalf("kind/severity = %s/%s", n.Kind, n.Severity)
	}
	if !strings.Contains(n.Title, "report.csv") {
		t.Fatalf("title = %q", n.Title)
	}
	for _, want := range []string{"2.0 KB", "1.5s", "ok"} {
		if !strings.Contains(n.Body, want) {
			t.Fatalf("body missing %q: %q", want, n.Body)
		}
	}
	if strings.Contains(n.Body, "/up/report.csv") {
		t.Fatalf("body must not include the full remote path: %q", n.Body)
	}
	if n.Bytes != 2048 {
		t.Fatalf("bytes = %d", n.Bytes)
	}

	failed := item
	failed.Status = state.StatusFailed
	failed.Error = "connection reset"
	fn := NewFileEvent(failed, now)
	if fn.Severity != state.SeverityError || !strings.Contains(fn.Title, "失败") {
		t.Fatalf("failed event = %+v", fn)
	}
	if !strings.Contains(fn.Body, "connection reset") {
		t.Fatalf("failed body missing error: %q", fn.Body)
	}
}

func TestNewBatchEvent(t *testing.T) {
	now := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	items := []state.ReportItem{
		{FileName: "a", Size: 100, Status: state.StatusOK, StartedAt: now, FinishedAt: now.Add(time.Second)},
		{FileName: "b", Size: 200, Status: state.StatusOverwritten, StartedAt: now.Add(2 * time.Second), FinishedAt: now.Add(3 * time.Second)},
		{FileName: "c", Size: 50, Status: state.StatusFailed, StartedAt: now.Add(2 * time.Second), FinishedAt: now.Add(4 * time.Second)},
		{FileName: "d", Size: 400, Status: state.StatusSkippedSame, StartedAt: now.Add(time.Second), FinishedAt: now.Add(time.Second)},
	}
	n := NewBatchEvent(3, items, 2, now)
	if n.Kind != state.NotificationBatch || n.Severity != state.SeverityError {
		t.Fatalf("kind/severity = %s/%s", n.Kind, n.Severity)
	}
	if !strings.Contains(n.Title, "批次 #3") {
		t.Fatalf("title = %q", n.Title)
	}
	for _, want := range []string{"文件数: 4", "耗时: 4s", "成功: 2 / 失败: 1 / 跳过: 1", "待删除: 2"} {
		if !strings.Contains(n.Body, want) {
			t.Fatalf("body missing %q: %q", want, n.Body)
		}
	}
	if n.Bytes != 750 {
		t.Fatalf("bytes = %d", n.Bytes)
	}
}

func TestAgentGroupsFileEvents(t *testing.T) {
	store := openNotifyStore(t)
	base := time.Now().In(time.UTC)
	add := func(n state.Notification) {
		t.Helper()
		if err := store.AddNotification(n); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		add(state.Notification{
			Kind: state.NotificationFile, Severity: state.SeverityInfo,
			Title: "ok", Body: "ok", Bytes: 100, CreatedAt: base.Add(time.Duration(i) * time.Second),
		})
	}
	add(state.Notification{
		Kind: state.NotificationBatch, Severity: state.SeverityInfo,
		Title: "批次 #7 已发送", Body: "batch", Bytes: 300, CreatedAt: base.Add(3 * time.Second),
	})
	add(state.Notification{
		Kind: state.NotificationFile, Severity: state.SeverityError,
		Title: "上传失败: x.txt", Body: "boom", Bytes: 10, CreatedAt: base.Add(4 * time.Second),
	})

	display := &fakeDisplayer{}
	agent := NewAgent(store, display, &testLogger{}, 5*time.Second)
	agent.PollOnce(context.Background())

	shown := display.events()
	if len(shown) != 3 {
		t.Fatalf("displayed %d toasts, want 3: %+v", len(shown), shown)
	}
	if shown[0].Title != "已上传 3 个文件" || shown[0].Bytes != 300 {
		t.Fatalf("summary toast = %+v", shown[0])
	}
	if shown[1].Title != "批次 #7 已发送" {
		t.Fatalf("batch toast = %+v", shown[1])
	}
	if shown[2].Title != "上传失败: x.txt" {
		t.Fatalf("failure toast = %+v", shown[2])
	}

	pending, err := store.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("events left pending after display: %d", len(pending))
	}
}

func TestAgentSeparatesEventsBeyondInterval(t *testing.T) {
	store := openNotifyStore(t)
	base := time.Now().In(time.UTC)
	for i := 0; i < 2; i++ {
		if err := store.AddNotification(state.Notification{
			Kind: state.NotificationFile, Severity: state.SeverityInfo,
			Title: "ok", Body: "ok", Bytes: 10,
			CreatedAt: base.Add(time.Duration(i) * 10 * time.Second),
		}); err != nil {
			t.Fatal(err)
		}
	}
	display := &fakeDisplayer{}
	agent := NewAgent(store, display, &testLogger{}, 5*time.Second)
	agent.PollOnce(context.Background())

	shown := display.events()
	if len(shown) != 2 {
		t.Fatalf("displayed %d toasts, want 2", len(shown))
	}
	if shown[0].Title != "ok" || shown[1].Title != "ok" {
		t.Fatalf("toasts = %+v", shown)
	}
}

func TestAgentGivesUpAfterThreeFailures(t *testing.T) {
	store := openNotifyStore(t)
	if err := store.AddNotification(state.Notification{
		Kind: state.NotificationFile, Severity: state.SeverityInfo,
		Title: "ok", Body: "ok", CreatedAt: time.Now().In(time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	display := &fakeDisplayer{err: errors.New("powershell missing")}
	log := &testLogger{}
	agent := NewAgent(store, display, log, 5*time.Second)

	for poll := 1; poll <= 3; poll++ {
		agent.PollOnce(context.Background())
		pending, err := store.UndisplayedNotifications(0)
		if err != nil {
			t.Fatal(err)
		}
		if poll < 3 && len(pending) != 1 {
			t.Fatalf("poll %d: pending = %d, want 1", poll, len(pending))
		}
		if poll == 3 && len(pending) != 0 {
			t.Fatalf("poll 3: event should be given up, still pending")
		}
	}
	if log.warnings < 3 {
		t.Fatalf("warnings = %d, want retries logged", log.warnings)
	}
}

func TestAgentBacksOffWhileServiceUnavailable(t *testing.T) {
	store := openNotifyStore(t)
	if err := store.AddNotification(state.Notification{
		Kind: state.NotificationFile, Severity: state.SeverityInfo,
		Title: "ok", Body: "ok", Bytes: 10, CreatedAt: time.Now().In(time.UTC),
	}); err != nil {
		t.Fatal(err)
	}

	display := &fakeDisplayer{err: errors.Join(ErrUnavailable, errors.New("no bus"))}
	agent := NewAgent(store, display, &testLogger{}, 5*time.Second)
	now := time.Now().In(time.UTC)
	agent.SetNow(func() time.Time { return now })

	// First poll hits the unavailable error and schedules a 2s backoff without
	// consuming an attempt.
	agent.PollOnce(context.Background())
	if display.callCount() != 1 {
		t.Fatalf("calls = %d, want 1", display.callCount())
	}
	// Inside the backoff window the agent must not call the displayer again.
	now = now.Add(time.Second)
	agent.PollOnce(context.Background())
	if display.callCount() != 1 {
		t.Fatalf("calls during backoff = %d, want 1", display.callCount())
	}
	// Backoff grows (2s -> 4s) and still does not consume attempts.
	now = now.Add(time.Second)
	agent.PollOnce(context.Background())
	if display.callCount() != 2 {
		t.Fatalf("calls after first backoff = %d, want 2", display.callCount())
	}
	now = now.Add(2 * time.Second)
	agent.PollOnce(context.Background())
	if display.callCount() != 2 {
		t.Fatalf("calls inside second backoff = %d, want 2", display.callCount())
	}

	// More than three unavailable cycles must not drop the event.
	now = now.Add(2 * time.Second)
	agent.PollOnce(context.Background())
	now = now.Add(time.Minute)
	agent.PollOnce(context.Background())
	pending, err := store.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("event dropped while service unavailable: pending=%d", len(pending))
	}

	// Once the service is back the event is displayed and marked.
	display.setError(nil)
	now = now.Add(time.Minute)
	agent.PollOnce(context.Background())
	shown := display.events()
	if len(shown) != 1 || shown[0].Title != "ok" {
		t.Fatalf("shown after recovery = %+v", shown)
	}
	pending, err = store.UndisplayedNotifications(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending after recovery = %d, want 0", len(pending))
	}
}
