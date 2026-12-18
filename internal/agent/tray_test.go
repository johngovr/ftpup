package agent

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/testutil"
	"github.com/johngovr/ftpup/internal/tray"
	"github.com/johngovr/ftpup/internal/web"
)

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

	// Pause and Resume stay disabled placeholders until the control channel
	// lands (ticket 03).
	if acts.Pause != nil || acts.Resume != nil {
		t.Fatal("pause/resume must stay placeholders until the control channel lands")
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

func TestTrayDegradesWhenUnavailable(t *testing.T) {
	old := newTray
	newTray = func(tray.Actions, tray.Logger) (*tray.Tray, error) {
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
	newTray = func(tray.Actions, tray.Logger) (*tray.Tray, error) {
		return &tray.Tray{}, nil
	}
	t.Cleanup(func() { newTray = old })

	a := newActionAgent(t, Options{Tray: true})
	if tr := a.startTray(func() {}); tr == nil {
		t.Fatal("tray did not start although one is available")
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
