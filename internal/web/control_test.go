package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/johngovr/ftpup/internal/control"
)

// fakeControl records the commands the panel forwards and returns a canned
// response, so the HTTP endpoint can be tested without a daemon.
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
	if f.err != nil {
		return control.Response{}, f.err
	}
	if f.resp.OK || f.resp.Message != "" {
		return f.resp, nil
	}
	return control.Response{OK: true, Message: "ok", Data: map[string]any{}}, nil
}

func (f *fakeControl) commands() []control.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]control.Command(nil), f.got...)
}

// panelWithControl builds a panel backed by a fresh database and wired to the
// given control client. A nil client models control.enabled = false.
func panelWithControl(t *testing.T, c ControlClient) *Server {
	t.Helper()
	return panelWith(t, func(o *Options) { o.Control = c })
}

func postControl(t *testing.T, srv *Server, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postJSON(t, srv, "/api/control", token, body)
}

func TestControlEndpointForwardsCommand(t *testing.T) {
	fake := &fakeControl{}
	srv := panelWithControl(t, fake)

	rec := postControl(t, srv, testToken, `{"cmd":"pause"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	resp := decode[control.Response](t, rec)
	if !resp.OK {
		t.Fatalf("response ok=false: %q", resp.Message)
	}
	if got := fake.commands(); len(got) != 1 || got[0] != control.Pause {
		t.Fatalf("forwarded = %v, want [pause]", got)
	}
}

func TestControlEndpointRequiresToken(t *testing.T) {
	fake := &fakeControl{}
	srv := panelWithControl(t, fake)

	rec := postControl(t, srv, "", `{"cmd":"pause"}`)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if got := fake.commands(); len(got) != 0 {
		t.Fatalf("unauthenticated request reached the daemon: %v", got)
	}
}

func TestControlEndpointRejectsUnknownCommand(t *testing.T) {
	fake := &fakeControl{}
	srv := panelWithControl(t, fake)

	rec := postControl(t, srv, testToken, `{"cmd":"stop-service"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if got := fake.commands(); len(got) != 0 {
		t.Fatalf("unknown command forwarded: %v", got)
	}
}

// TestControlEndpointDisabled keeps a disabled channel from pretending to work.
func TestControlEndpointDisabled(t *testing.T) {
	srv := panelWithControl(t, nil)
	rec := postControl(t, srv, testToken, `{"cmd":"pause"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestControlEndpointReportsChannelError(t *testing.T) {
	fake := &fakeControl{err: context.DeadlineExceeded}
	srv := panelWithControl(t, fake)

	rec := postControl(t, srv, testToken, `{"cmd":"flush-now"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["error"] == "" {
		t.Fatal("channel failure must carry an error message")
	}
}

func TestStatusReportsControlAvailable(t *testing.T) {
	fake := &fakeControl{}
	srv := panelWithControl(t, fake)
	body := decode[statusBody](t, get(t, srv, "/api/status"))
	if !body.Control.Available {
		t.Fatal("status must report control available when a client is wired")
	}
	if body.Control.Reason != "" {
		t.Fatalf("reason = %q, want empty when available", body.Control.Reason)
	}
}

func TestStatusReportsControlDisabledReason(t *testing.T) {
	srv := panelWithControl(t, nil)
	body := decode[statusBody](t, get(t, srv, "/api/status"))
	if body.Control.Available {
		t.Fatal("status reported control available without a client")
	}
	if body.Control.Reason == "" {
		t.Fatal("disabled control must carry a reason")
	}
}

// TestStatusEndpointSurfacesLiveDaemonState proves the panel's status endpoint
// relays the daemon's live snapshot from the control channel.
func TestStatusEndpointSurfacesLiveDaemonState(t *testing.T) {
	fake := &fakeControl{resp: control.Response{
		OK:      true,
		Message: "status",
		Data: map[string]any{
			"paused": true, "in_flight": 2,
			"files":  []any{"/in/a.txt", "/in/b.txt"},
			"queued": 3, "connected": true, "reconnects": 1,
		},
	}}
	srv := panelWithControl(t, fake)

	body := decode[statusBody](t, get(t, srv, "/api/status"))
	if !body.Daemon.Running {
		t.Fatalf("daemon running = false, body %+v", body.Daemon)
	}
	live := body.Daemon.Live
	if live == nil {
		t.Fatal("live snapshot missing while the daemon is running")
	}
	if !live.Paused || !live.Connected {
		t.Fatalf("live = %+v", live)
	}
	if live.InFlight != 2 || live.Queued != 3 || live.Reconnects != 1 {
		t.Fatalf("live counters = %+v", live)
	}
	if len(live.Files) != 2 {
		t.Fatalf("live files = %v", live.Files)
	}
	if got := fake.commands(); len(got) != 1 || got[0] != control.Status {
		t.Fatalf("panel did not poll status exactly once: %v", got)
	}
}

// TestStatusDegradesWhenDaemonUnavailable keeps a stopped daemon from turning
// the panel's status query into an error: it reports "not running" with a
// reason and HTTP 200.
func TestStatusDegradesWhenDaemonUnavailable(t *testing.T) {
	fake := &fakeControl{err: context.DeadlineExceeded}
	srv := panelWithControl(t, fake)

	rec := get(t, srv, "/api/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := decode[statusBody](t, rec)
	if body.Daemon.Running {
		t.Fatal("daemon reported running although the channel failed")
	}
	if body.Daemon.Reason == "" {
		t.Fatal("unavailable daemon must carry a reason")
	}
	if body.Daemon.Live != nil {
		t.Fatalf("live must be omitted when unavailable, got %v", body.Daemon.Live)
	}
}

// TestStatusDegradesWhenControlDisabled covers a panel with no control client:
// the runtime area is disabled with the same reason the control section shows.
func TestStatusDegradesWhenControlDisabled(t *testing.T) {
	srv := panelWithControl(t, nil)
	body := decode[statusBody](t, get(t, srv, "/api/status"))
	if body.Daemon.Running {
		t.Fatal("daemon reported running without a control client")
	}
	if body.Daemon.Reason != body.Control.Reason {
		t.Fatalf("daemon reason %q must match control reason %q", body.Daemon.Reason, body.Control.Reason)
	}
}
