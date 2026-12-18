package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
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
	loc := time.UTC
	path := filepath.Join(testutil.TempDir(t), "state.db")
	w, err := state.Load(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := state.OpenReadOnly(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })

	srv, err := New(Options{Store: ro, Location: loc, Token: testToken, Version: "test", Control: c})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func postControl(t *testing.T, srv *Server, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/control", strings.NewReader(body))
	req.Host = "127.0.0.1"
	req.Header.Set("Origin", "http://127.0.0.1")
	if token != "" {
		req.Header.Set("X-FTPUP-Token", token)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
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
