package control

import (
	"context"
	"encoding/json"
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
	// snap, when set, is returned verbatim from Snapshot; otherwise a minimal
	// snapshot reflects the paused flag the fake tracks.
	snap *Snapshot
	// secrets is returned verbatim from SecretStatus.
	secrets SecretStatus
	// reload is returned verbatim from Reload.
	reload ReloadResult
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

func (b *fakeBackend) Snapshot() Snapshot {
	if b.snap != nil {
		return *b.snap
	}
	return Snapshot{Paused: b.paused}
}

func (b *fakeBackend) SecretStatus() SecretStatus { return b.secrets }

func (b *fakeBackend) Reload() (ReloadResult, error) {
	if err := b.record(Reload); err != nil {
		return ReloadResult{}, err
	}
	return b.reload, nil
}

func TestHandleDispatcher(t *testing.T) {
	b := &fakeBackend{}

	for _, cmd := range []Command{Pause, Resume, RetryNow, FlushNow, Reload} {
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
	if want := []Command{Pause, Resume, RetryNow, FlushNow, Reload}; !reflect.DeepEqual(b.calls, want) {
		t.Fatalf("dispatched = %v, want %v", b.calls, want)
	}
}

func TestHandleStatusReportsPaused(t *testing.T) {
	b := &fakeBackend{paused: true}
	resp := handle(b, Request{Cmd: Status})
	if !resp.OK {
		t.Fatalf("status ok=false: %q", resp.Message)
	}
	// Assert the wire shape, not the in-process representation, so a future
	// change to Data's Go type cannot break this test.
	var decoded struct {
		Data Snapshot `json:"data"`
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal status response: %v", err)
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal status response: %v", err)
	}
	if !decoded.Data.Paused {
		t.Fatalf("status data = %+v, want paused true", decoded.Data)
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
	live, ok := resp.Data.(map[string]any)
	if !ok {
		t.Fatalf("status data type = %T, want a JSON object", resp.Data)
	}
	if live["paused"] != true {
		t.Fatalf("status data = %v, want paused true", live)
	}
}

// TestStatusSnapshotRoundTrip locks the status wire shape end to end: every
// field of the daemon's live snapshot survives the newline-delimited JSON
// protocol unchanged.
func TestStatusSnapshotRoundTrip(t *testing.T) {
	b := &fakeBackend{snap: &Snapshot{
		Paused:     true,
		InFlight:   2,
		Files:      []string{"/in/a.txt", "/in/b.txt"},
		Queued:     3,
		Connected:  true,
		Reconnects: 1,
	}}
	_, addr := startServer(t, b)
	c := testClient(addr)

	resp, err := c.Do(context.Background(), Status)
	if err != nil {
		t.Fatalf("Do(status): %v", err)
	}
	if !resp.OK {
		t.Fatalf("status ok=false message=%q", resp.Message)
	}
	// Decode the wire object back into the typed snapshot to prove each field
	// survives the newline-delimited JSON protocol unchanged.
	raw, err := json.Marshal(resp.Data)
	if err != nil {
		t.Fatalf("marshal status data: %v", err)
	}
	var got Snapshot
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal status data: %v", err)
	}
	want := Snapshot{
		Paused:     true,
		InFlight:   2,
		Files:      []string{"/in/a.txt", "/in/b.txt"},
		Queued:     3,
		Connected:  true,
		Reconnects: 1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("status snapshot = %+v, want %+v", got, want)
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
	for _, s := range []string{"pause", "resume", "retry-now", "flush-now", "status", "secrets", "reload"} {
		if _, ok := ParseCommand(s); !ok {
			t.Errorf("ParseCommand(%q) not recognized", s)
		}
	}
	if _, ok := ParseCommand("stop"); ok {
		t.Error("ParseCommand accepted an unknown command")
	}
}

// TestSecretsReportsEnvironmentPresence locks the secrets wire shape: the
// daemon reports, per config field key, whether the environment variable it
// names is set. No secret value crosses the channel.
func TestSecretsReportsEnvironmentPresence(t *testing.T) {
	b := &fakeBackend{secrets: SecretStatus{Fields: map[string]bool{
		"remote.password_env":       true,
		"remote.key_passphrase_env": false,
	}}}
	_, addr := startServer(t, b)
	c := testClient(addr)

	resp, err := c.Do(context.Background(), Secrets)
	if err != nil {
		t.Fatalf("Do(secrets): %v", err)
	}
	if !resp.OK {
		t.Fatalf("secrets ok=false message=%q", resp.Message)
	}
	raw, err := json.Marshal(resp.Data)
	if err != nil {
		t.Fatalf("marshal secrets data: %v", err)
	}
	var got SecretStatus
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal secrets data: %v", err)
	}
	if !got.Fields["remote.password_env"] {
		t.Fatalf("secrets fields = %+v, want remote.password_env set", got.Fields)
	}
	if got.Fields["remote.key_passphrase_env"] {
		t.Fatalf("secrets fields = %+v, want remote.key_passphrase_env unset", got.Fields)
	}
}

// TestReloadRoundTrip locks the reload wire shape end to end: the daemon reports
// which fields applied immediately and which need a restart, by dotted config
// key, over the newline-delimited JSON protocol.
func TestReloadRoundTrip(t *testing.T) {
	b := &fakeBackend{reload: ReloadResult{
		Applied:         []string{"remote.base_path", "delete.enabled"},
		RestartRequired: []string{"remote.concurrency"},
	}}
	_, addr := startServer(t, b)
	c := testClient(addr)

	resp, err := c.Do(context.Background(), Reload)
	if err != nil {
		t.Fatalf("Do(reload): %v", err)
	}
	if !resp.OK {
		t.Fatalf("reload ok=false message=%q", resp.Message)
	}
	raw, err := json.Marshal(resp.Data)
	if err != nil {
		t.Fatalf("marshal reload data: %v", err)
	}
	var got ReloadResult
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal reload data: %v", err)
	}
	if !reflect.DeepEqual(got.Applied, []string{"remote.base_path", "delete.enabled"}) {
		t.Fatalf("applied = %v", got.Applied)
	}
	if !reflect.DeepEqual(got.RestartRequired, []string{"remote.concurrency"}) {
		t.Fatalf("restart_required = %v", got.RestartRequired)
	}
	if len(b.calls) != 1 || b.calls[0] != Reload {
		t.Fatalf("daemon received = %v, want [reload]", b.calls)
	}
}

// TestReloadReportsFailure keeps a failed reload from pretending to succeed: a
// backend error becomes ok=false with a message and an empty data object.
func TestReloadReportsFailure(t *testing.T) {
	b := &fakeBackend{err: errors.New("config invalid")}
	_, addr := startServer(t, b)
	c := testClient(addr)

	resp, err := c.Do(context.Background(), Reload)
	if err != nil {
		t.Fatalf("Do(reload): %v", err)
	}
	if resp.OK {
		t.Fatal("failed reload reported ok=true")
	}
	if resp.Message == "" {
		t.Fatal("failed reload has an empty message")
	}
	if resp.Data == nil {
		t.Fatal("failed reload must still carry a data object")
	}
}
