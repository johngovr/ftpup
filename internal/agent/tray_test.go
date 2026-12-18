package agent

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/testutil"
	"github.com/johngovr/ftpup/internal/tray"
	"github.com/johngovr/ftpup/internal/web"
)

// fakeControl records the functional-control commands the agent forwards.
type fakeControl struct {
	mu   sync.Mutex
	got  []control.Command
	resp control.Response
	err  error
}

func (f *fakeControl) Do(_ context.Context, cmd control.Command) (control.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, cmd)
	return f.resp, f.err
}

func (f *fakeControl) commands() []control.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]control.Command(nil), f.got...)
}

func newActionAgent(t *testing.T, opts Options) *Agent {
	t.Helper()
	store := openNotifyStore(t)
	opts.Store = store
	opts.Query = store
	opts.Display = &fakeDisplayer{}
	opts.Log = &testLogger{}
	opts.Token = "tok"
	a, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return a
}

func TestTrayActions(t *testing.T) {
	var openedURL, openedPath string
	a := newActionAgent(t, Options{
		LogDir: "/logs",
		Runtime: func() *web.RuntimeInfo {
			return &web.RuntimeInfo{Port: 4321, Token: "tok", PID: os.Getpid()}
		},
		OpenURL:  func(url string) error { openedURL = url; return nil },
		OpenPath: func(path string) error { openedPath = path; return nil },
	})

	quitCalled := false
	acts := a.actions(func() { quitCalled = true })

	// Without a control client the functional-control actions stay disabled
	// placeholders (control.enabled = false).
	if acts.Pause != nil || acts.Resume != nil {
		t.Fatal("pause/resume must stay placeholders without a control client")
	}

	acts.Quit()
	if !quitCalled {
		t.Fatal("Quit action did not stop the agent")
	}

	acts.OpenPanel()
	if openedURL != "http://127.0.0.1:4321/?token=tok" {
		t.Fatalf("OpenPanel opened %q", openedURL)
	}

	acts.OpenLogs()
	if openedPath != "/logs" {
		t.Fatalf("OpenLogs opened %q", openedPath)
	}
}

func TestTrayControlWired(t *testing.T) {
	fake := &fakeControl{resp: control.Response{OK: true, Message: "ok", Data: map[string]any{}}}
	a := newActionAgent(t, Options{Control: fake})

	acts := a.actions(func() {})
	if acts.Pause == nil || acts.Resume == nil {
		t.Fatal("pause/resume must be wired when a control client is present")
	}
	acts.Pause()
	acts.Resume()

	want := []control.Command{control.Pause, control.Resume}
	if got := fake.commands(); !reflect.DeepEqual(got, want) {
		t.Fatalf("forwarded = %v, want %v", got, want)
	}
}

func TestTrayActionNoRuntime(t *testing.T) {
	var openedURL string
	a := newActionAgent(t, Options{
		Runtime:  func() *web.RuntimeInfo { return nil },
		OpenURL:  func(url string) error { openedURL = url; return nil },
		OpenPath: func(string) error { return nil },
	})
	a.openPanel()
	if openedURL != "" {
		t.Fatalf("OpenPanel opened %q without a live agent", openedURL)
	}
}

func TestTrayDisabled(t *testing.T) {
	a := newActionAgent(t, Options{Tray: false})
	if tr := a.startTray(func() {}); tr != nil {
		t.Fatalf("tray started although ui.tray is false: %+v", tr)
	}
}

// fakeTray is a tray whose message loop returns immediately, so the agent's
// shutdown path can be tested without a real desktop.
type fakeTray struct{}

func (f *fakeTray) Run() error { return nil }
func (f *fakeTray) Close()     {}

func TestTrayDegradesWhenUnavailable(t *testing.T) {
	old := newTray
	newTray = func(tray.Actions, tray.Logger) (trayRunner, error) {
		return nil, errors.New("no tray host")
	}
	t.Cleanup(func() { newTray = old })

	a := newActionAgent(t, Options{Tray: true})
	if tr := a.startTray(func() {}); tr != nil {
		t.Fatalf("tray = %+v, want nil when no tray host is available", tr)
	}
}

func TestTrayStartsWhenAvailable(t *testing.T) {
	old := newTray
	newTray = func(tray.Actions, tray.Logger) (trayRunner, error) {
		return &fakeTray{}, nil
	}
	t.Cleanup(func() { newTray = old })

	a := newActionAgent(t, Options{Tray: true})
	if tr := a.startTray(func() {}); tr == nil {
		t.Fatal("tray did not start although one is available")
	}
}

// TestRunReturnsWhenTrayLoopExits guards the shutdown path: when the platform
// message loop returns on its own (not through a context cancellation), Run
// must cancel the panel and poller so it does not hang waiting for them.
func TestRunReturnsWhenTrayLoopExits(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", testutil.TempDir(t))
	old := newTray
	newTray = func(tray.Actions, tray.Logger) (trayRunner, error) {
		return &fakeTray{}, nil
	}
	t.Cleanup(func() { newTray = old })

	a := newActionAgent(t, Options{Tray: true})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run hung after the tray message loop returned")
	}
}

func TestPanelDisabledRunsWithoutPublishingPanel(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", testutil.TempDir(t))
	a := newActionAgent(t, Options{NotificationsOnly: true})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()

	// Poll for a runtime file: if the panel were served it would publish one
	// within milliseconds, so a window that never sees one is a real signal.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if info, err := web.LoadRuntime(); err == nil {
			cancel()
			t.Fatalf("panel runtime written although ui.enabled=false: %+v", info)
		}
		time.Sleep(10 * time.Millisecond)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
}
