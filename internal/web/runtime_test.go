//go:build linux

package web

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
)

func TestRuntimeFileRoundTrip(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", testutil.TempDir(t))
	path, err := RuntimePath()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "ftpup-agent.json" {
		t.Fatalf("runtime path = %s", path)
	}

	want := RuntimeInfo{Port: 43210, Token: "abc", PID: os.Getpid(), Version: "test"}
	if err := WriteRuntime(want); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("runtime file mode = %o, want 600", perm)
	}

	got, err := LoadRuntime()
	if err != nil {
		t.Fatal(err)
	}
	if *got != want {
		t.Fatalf("runtime = %+v, want %+v", *got, want)
	}

	if err := RemoveRuntime(); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntime(); err == nil {
		t.Fatal("expected an error after the runtime file was removed")
	}
	if err := RemoveRuntime(); err != nil {
		t.Fatalf("removing a missing runtime file must be idempotent: %v", err)
	}
}

func TestProcessAlive(t *testing.T) {
	if !ProcessAlive(os.Getpid()) {
		t.Fatal("the current process must be reported alive")
	}
	if ProcessAlive(0) || ProcessAlive(-1) {
		t.Fatal("non-positive pids must not be reported alive")
	}
}

func TestLiveRuntimeRequiresLiveProcessAndToken(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", testutil.TempDir(t))

	if got := LiveRuntime(); got != nil {
		t.Fatalf("LiveRuntime with no file = %+v, want nil", got)
	}
	if err := WriteRuntime(RuntimeInfo{Port: 1, Token: "tok", PID: 0}); err != nil {
		t.Fatal(err)
	}
	if got := LiveRuntime(); got != nil {
		t.Fatalf("LiveRuntime with dead pid = %+v, want nil", got)
	}
	if err := WriteRuntime(RuntimeInfo{Port: 1, Token: "", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	if got := LiveRuntime(); got != nil {
		t.Fatalf("LiveRuntime without a token = %+v, want nil", got)
	}

	want := RuntimeInfo{Port: 43210, Token: "tok", PID: os.Getpid(), Version: "v1"}
	if err := WriteRuntime(want); err != nil {
		t.Fatal(err)
	}
	got := LiveRuntime()
	if got == nil || *got != want {
		t.Fatalf("LiveRuntime = %+v, want %+v", got, want)
	}
}

func TestNewTokenIsRandom(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) < 32 {
		t.Fatalf("tokens are not random enough: %q %q", a, b)
	}
}

func TestServePublishesRuntimeAndNotifiesReady(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", testutil.TempDir(t))
	ro, err := state.OpenReadOnly(testutilTempDB(t), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })

	ready := make(chan int, 1)
	srv, err := New(Options{
		Store:  ro,
		Token:  testToken,
		Listen: "127.0.0.1:0",
		OnReady: func(port int) {
			ready <- port
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	select {
	case port := <-ready:
		if port <= 0 {
			t.Fatalf("OnReady port = %d", port)
		}
		info, err := LoadRuntime()
		if err != nil {
			t.Fatalf("LoadRuntime: %v", err)
		}
		if info.Port != port || info.Token != testToken || info.PID != os.Getpid() {
			t.Fatalf("runtime info = %+v, want port %d token %q pid %d", info, port, testToken, os.Getpid())
		}
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("panel did not report ready")
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if info, err := LoadRuntime(); err == nil {
		t.Fatalf("runtime file survived shutdown: %+v", info)
	}
}
