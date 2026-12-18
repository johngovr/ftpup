package web

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/johngovr/ftpup/internal/service"
)

// fakeService is a process-control controller the panel can be tested against
// without touching a real SCM or systemctl.
type fakeService struct {
	mu      sync.Mutex
	status  service.Status
	started int
	stopped int
	err     error
}

func (f *fakeService) Status(context.Context) service.Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

func (f *fakeService) Start(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started++
	return f.err
}

func (f *fakeService) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped++
	return f.err
}

func (f *fakeService) counts() (started, stopped int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started, f.stopped
}

// panelWithService builds a panel backed by a fresh database and wired to the
// given process-control controller. A nil controller models a panel with no
// service control at all.
func panelWithService(t *testing.T, c service.Controller) *Server {
	t.Helper()
	return panelWith(t, func(o *Options) { o.Service = c })
}

func postService(t *testing.T, srv *Server, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	return postJSON(t, srv, "/api/service", token, body)
}

// TestServiceStatusMapsStates keeps the panel's running/stopped/unknown
// vocabulary faithful to the controller probe.
func TestServiceStatusMapsStates(t *testing.T) {
	for _, want := range []service.State{service.StateRunning, service.StateStopped, service.StateUnknown} {
		t.Run(string(want), func(t *testing.T) {
			fake := &fakeService{status: service.Status{State: want, Controllable: true}}
			srv := panelWithService(t, fake)
			body := decode[service.Status](t, get(t, srv, "/api/service"))
			if body.State != want {
				t.Fatalf("state = %q, want %q", body.State, want)
			}
			if !body.Controllable {
				t.Fatal("controllable must survive the round-trip")
			}
		})
	}
}

// TestServiceReportsUncontrollableReason requires the panel to relay the
// reason a process-control action is unavailable instead of failing silently.
func TestServiceReportsUncontrollableReason(t *testing.T) {
	fake := &fakeService{status: service.Status{State: service.StateRunning, Controllable: false, Reason: "需要管理员权限"}}
	srv := panelWithService(t, fake)

	body := decode[service.Status](t, get(t, srv, "/api/service"))
	if body.Controllable {
		t.Fatal("controller reported uncontrollable")
	}
	if body.Reason != "需要管理员权限" {
		t.Fatalf("reason = %q, want the controller's reason", body.Reason)
	}
}

func TestServiceEndpointRequiresToken(t *testing.T) {
	fake := &fakeService{status: service.Status{State: service.StateRunning, Controllable: true}}
	srv := panelWithService(t, fake)

	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/service", "", "127.0.0.1", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", rec.Code)
	}
}

// TestServiceActionWiresStartStop proves the panel forwards the requested
// process-level action to the controller exactly once.
func TestServiceActionWiresStartStop(t *testing.T) {
	fake := &fakeService{status: service.Status{State: service.StateStopped, Controllable: true}}
	srv := panelWithService(t, fake)

	if rec := postService(t, srv, testToken, `{"action":"start"}`); rec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if rec := postService(t, srv, testToken, `{"action":"stop"}`); rec.Code != http.StatusOK {
		t.Fatalf("stop status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	started, stopped := fake.counts()
	if started != 1 || stopped != 1 {
		t.Fatalf("started=%d stopped=%d, want 1 and 1", started, stopped)
	}
}

// TestServiceActionRejectedWhenUncontrollable keeps a missing privilege from
// reaching the controller; the panel must refuse and explain.
func TestServiceActionRejectedWhenUncontrollable(t *testing.T) {
	fake := &fakeService{status: service.Status{State: service.StateRunning, Controllable: false, Reason: "需要管理员权限"}}
	srv := panelWithService(t, fake)

	rec := postService(t, srv, testToken, `{"action":"stop"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if started, stopped := fake.counts(); started != 0 || stopped != 0 {
		t.Fatalf("uncontrollable action reached the controller: started=%d stopped=%d", started, stopped)
	}
}

func TestServiceActionRejectsUnknownAction(t *testing.T) {
	fake := &fakeService{status: service.Status{State: service.StateRunning, Controllable: true}}
	srv := panelWithService(t, fake)

	rec := postService(t, srv, testToken, `{"action":"restart"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if started, stopped := fake.counts(); started != 0 || stopped != 0 {
		t.Fatalf("unknown action reached the controller: started=%d stopped=%d", started, stopped)
	}
}

// TestServiceActionHidesControllerError requires the panel to log a failed
// process-control action without relaying the controller's raw (systemctl/SCM)
// output to the browser.
func TestServiceActionHidesControllerError(t *testing.T) {
	fake := &fakeService{
		status: service.Status{State: service.StateStopped, Controllable: true},
		err:    errors.New("systemctl: interactive authentication required"),
	}
	srv := panelWithService(t, fake)

	rec := postService(t, srv, testToken, `{"action":"start"}`)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "interactive authentication required") {
		t.Fatalf("controller detail leaked to the browser: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "service action failed") {
		t.Fatalf("expected a fixed failure message, got %s", rec.Body.String())
	}
}

// TestServiceWithoutController covers a panel that has no process-control
// controller wired at all: it reports why and refuses actions.
func TestServiceWithoutController(t *testing.T) {
	srv := panelWithService(t, nil)

	body := decode[service.Status](t, get(t, srv, "/api/service"))
	if body.Controllable {
		t.Fatal("panel without a controller must report uncontrollable")
	}
	if body.Reason == "" {
		t.Fatal("panel without a controller must explain why")
	}

	rec := postService(t, srv, testToken, `{"action":"start"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}
