package agent

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/notify"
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

func TestPollerGroupsFileEvents(t *testing.T) {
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
	poller := NewPoller(store, display, &testLogger{}, 5*time.Second)
	poller.PollOnce(context.Background())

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

func TestPollerSeparatesEventsBeyondInterval(t *testing.T) {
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
	poller := NewPoller(store, display, &testLogger{}, 5*time.Second)
	poller.PollOnce(context.Background())

	shown := display.events()
	if len(shown) != 2 {
		t.Fatalf("displayed %d toasts, want 2", len(shown))
	}
	if shown[0].Title != "ok" || shown[1].Title != "ok" {
		t.Fatalf("toasts = %+v", shown)
	}
}

func TestPollerGivesUpAfterThreeFailures(t *testing.T) {
	store := openNotifyStore(t)
	if err := store.AddNotification(state.Notification{
		Kind: state.NotificationFile, Severity: state.SeverityInfo,
		Title: "ok", Body: "ok", CreatedAt: time.Now().In(time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	display := &fakeDisplayer{err: errors.New("powershell missing")}
	log := &testLogger{}
	poller := NewPoller(store, display, log, 5*time.Second)

	for poll := 1; poll <= 3; poll++ {
		poller.PollOnce(context.Background())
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

func TestPollerBacksOffWhileServiceUnavailable(t *testing.T) {
	store := openNotifyStore(t)
	if err := store.AddNotification(state.Notification{
		Kind: state.NotificationFile, Severity: state.SeverityInfo,
		Title: "ok", Body: "ok", Bytes: 10, CreatedAt: time.Now().In(time.UTC),
	}); err != nil {
		t.Fatal(err)
	}

	display := &fakeDisplayer{err: errors.Join(notify.ErrUnavailable, errors.New("no bus"))}
	poller := NewPoller(store, display, &testLogger{}, 5*time.Second)
	now := time.Now().In(time.UTC)
	poller.SetNow(func() time.Time { return now })

	// First poll hits the unavailable error and schedules a 2s backoff without
	// consuming an attempt.
	poller.PollOnce(context.Background())
	if display.callCount() != 1 {
		t.Fatalf("calls = %d, want 1", display.callCount())
	}
	// Inside the backoff window the agent must not call the displayer again.
	now = now.Add(time.Second)
	poller.PollOnce(context.Background())
	if display.callCount() != 1 {
		t.Fatalf("calls during backoff = %d, want 1", display.callCount())
	}
	// Backoff grows (2s -> 4s) and still does not consume attempts.
	now = now.Add(time.Second)
	poller.PollOnce(context.Background())
	if display.callCount() != 2 {
		t.Fatalf("calls after first backoff = %d, want 2", display.callCount())
	}
	now = now.Add(2 * time.Second)
	poller.PollOnce(context.Background())
	if display.callCount() != 2 {
		t.Fatalf("calls inside second backoff = %d, want 2", display.callCount())
	}

	// More than three unavailable cycles must not drop the event.
	now = now.Add(2 * time.Second)
	poller.PollOnce(context.Background())
	now = now.Add(time.Minute)
	poller.PollOnce(context.Background())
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
	poller.PollOnce(context.Background())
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
