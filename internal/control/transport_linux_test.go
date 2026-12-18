//go:build linux

package control

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestUnixSocketTransportRoundTrip exercises the real Linux transport: the
// daemon binds $XDG_RUNTIME_DIR/ftpup-agent.sock with 0600 permissions and the
// client reaches it through NewClient.
func TestUnixSocketTransportRoundTrip(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	path, err := SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	// Leave a stale socket in place to prove the server replaces it.
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	b := &fakeBackend{}
	srv := NewServer(b, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("Serve did not stop after cancel")
		}
	})

	deadline := time.Now().Add(3 * time.Second)
	for {
		if fi, err := os.Stat(path); err == nil && fi.Mode()&os.ModeSocket != 0 {
			if perm := fi.Mode().Perm(); perm != 0o600 {
				t.Fatalf("socket permissions = %o, want 0600", perm)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("control socket was not created")
		}
		time.Sleep(10 * time.Millisecond)
	}

	resp, err := NewClient().Do(ctx, Pause)
	if err != nil {
		t.Fatalf("Do(pause): %v", err)
	}
	if !resp.OK || !b.paused {
		t.Fatalf("pause response = %+v, backend paused = %t", resp, b.paused)
	}
}
