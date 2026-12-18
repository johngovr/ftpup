package control

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"
)

// fakeBackend records the commands the channel dispatches and can be told to
// fail, so the protocol can be exercised without a real daemon.
type fakeBackend struct {
	calls  []Command
	err    error
	paused bool
}

func (b *fakeBackend) record(cmd Command) error {
	b.calls = append(b.calls, cmd)
	return b.err
}

func (b *fakeBackend) Pause() error {
	if err := b.record(Pause); err != nil {
		return err
	}
	b.paused = true
	return nil
}

func (b *fakeBackend) Resume() error {
	if err := b.record(Resume); err != nil {
		return err
	}
	b.paused = false
	return nil
}

func (b *fakeBackend) RetryNow() error { return b.record(RetryNow) }
func (b *fakeBackend) FlushNow() error { return b.record(FlushNow) }
func (b *fakeBackend) Paused() bool    { return b.paused }

func TestHandleDispatcher(t *testing.T) {
	b := &fakeBackend{}

	for _, cmd := range []Command{Pause, Resume, RetryNow, FlushNow} {
		resp := handle(b, Request{Cmd: cmd})
		if !resp.OK {
			t.Fatalf("%s: ok=false message=%q", cmd, resp.Message)
		}
		if resp.Message == "" {
			t.Fatalf("%s: empty message", cmd)
		}
		if resp.Data == nil {
			t.Fatalf("%s: data must be an object, got nil", cmd)
		}
	}
	if want := []Command{Pause, Resume, RetryNow, FlushNow}; !reflect.DeepEqual(b.calls, want) {
		t.Fatalf("dispatched = %v, want %v", b.calls, want)
	}
}

func TestHandleStatusReportsPaused(t *testing.T) {
	b := &fakeBackend{paused: true}
	resp := handle(b, Request{Cmd: Status})
	if !resp.OK {
		t.Fatalf("status ok=false: %q", resp.Message)
	}
	if resp.Data["paused"] != true {
		t.Fatalf("status data = %v, want paused true", resp.Data)
	}
}

func TestHandleUnknownCommand(t *testing.T) {
	resp := handle(&fakeBackend{}, Request{Cmd: "explode"})
	if resp.OK {
		t.Fatal("unknown command reported ok=true")
	}
	if resp.Data == nil {
		t.Fatal("unknown command response must still carry a data object")
	}
}

func TestHandleReportsBackendError(t *testing.T) {
	resp := handle(&fakeBackend{err: errors.New("boom")}, Request{Cmd: Pause})
	if resp.OK {
		t.Fatal("backend error reported ok=true")
	}
	if resp.Message == "" {
		t.Fatal("empty error message")
	}
}

// startServer runs a server over an injected loopback listener and returns its
// address. The listener is injected so the protocol can be tested without the
// platform transport.
func startServer(t *testing.T, b Backend) (*Server, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(b, nil)
	srv.listen = func() (net.Listener, error) { return ln, nil }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()

	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve returned %v, want nil on shutdown", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Serve did not stop after cancel")
		}
	})
	return srv, ln.Addr().String()
}

// testClient dials the injected listener instead of the platform transport.
func testClient(addr string) *Client {
	return &Client{dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}}
}

func TestClientServerRoundTrip(t *testing.T) {
	b := &fakeBackend{}
	_, addr := startServer(t, b)
	c := testClient(addr)
	ctx := context.Background()

	for _, cmd := range []Command{Pause, Resume, RetryNow, FlushNow} {
		resp, err := c.Do(ctx, cmd)
		if err != nil {
			t.Fatalf("Do(%s): %v", cmd, err)
		}
		if !resp.OK {
			t.Fatalf("Do(%s): ok=false message=%q", cmd, resp.Message)
		}
	}
	if want := []Command{Pause, Resume, RetryNow, FlushNow}; !reflect.DeepEqual(b.calls, want) {
		t.Fatalf("daemon received = %v, want %v", b.calls, want)
	}

	b.paused = true
	resp, err := c.Do(ctx, Status)
	if err != nil {
		t.Fatalf("Do(status): %v", err)
	}
	if resp.Data["paused"] != true {
		t.Fatalf("status data = %v, want paused true", resp.Data)
	}
}

func TestClientReportsUnavailableChannel(t *testing.T) {
	// A listener that is immediately closed stands in for a daemon that is
	// not running.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	c := testClient(addr)
	if _, err := c.Do(context.Background(), Pause); err == nil {
		t.Fatal("expected an error when no daemon is listening")
	}
}

func TestParseCommand(t *testing.T) {
	for _, s := range []string{"pause", "resume", "retry-now", "flush-now", "status"} {
		if _, ok := ParseCommand(s); !ok {
			t.Errorf("ParseCommand(%q) not recognized", s)
		}
	}
	if _, ok := ParseCommand("stop"); ok {
		t.Error("ParseCommand accepted an unknown command")
	}
}
