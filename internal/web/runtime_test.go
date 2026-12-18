//go:build linux

package web

import (
	"os"
	"path/filepath"
	"testing"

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
