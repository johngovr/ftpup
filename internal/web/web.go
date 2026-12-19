package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/service"
	"github.com/johngovr/ftpup/internal/state"
)

// DefaultListen binds an ephemeral port on the loopback interface. The panel
// never listens on an external address. It reuses the config default so the
// panel and the config layer cannot drift apart.
const DefaultListen = config.DefaultUIListen

// Logger is the subset of logging.Logger used by the panel.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// Options configures a panel. Store must be opened read-only; the panel never
// writes to it.
type Options struct {
	Store    *state.Store
	Location *time.Location
	Token    string
	Version  string
	Listen   string
	Log      Logger
	Now      func() time.Time
	// Control, when set, forwards functional-control commands to the daemon's
	// local control channel. When nil the panel reports control unavailable
	// and disables its control buttons.
	Control ControlClient
	// Service, when set, performs process-level control (start/stop) of the
	// daemon service. When nil the panel reports process control unavailable
	// and disables its service buttons.
	Service service.Controller
	// ConfigPath, when set, is the ftpup.toml the panel renders on its 「配置」
	// page and edits through POST /api/config. The panel loads the current file
	// on each request and writes edits back with a comment-preserving atomic
	// replace, so the page reflects what is on disk.
	ConfigPath string
	// OnReady, when set, is called with the full panel URL (bound host, port
	// and token) once the panel is listening and has published its runtime
	// file.
	OnReady func(url string)
}

// Server is the local HTTP panel. Build it with New, hand Handler to a
// test or call Serve to listen and publish a runtime file.
type Server struct {
	opts      Options
	handler   http.Handler
	startedAt time.Time

	mu    sync.RWMutex
	bound string
}

// New validates options and builds the panel handler.
func New(opts Options) (*Server, error) {
	if opts.Store == nil {
		return nil, errors.New("web: state store is required")
	}
	if opts.Token == "" {
		return nil, errors.New("web: token is required")
	}
	if opts.Listen == "" {
		opts.Listen = DefaultListen
	}
	if err := validateListen(opts.Listen); err != nil {
		return nil, err
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Location == nil {
		opts.Location = time.Local
	}
	s := &Server{opts: opts, startedAt: opts.Now()}
	s.handler = s.buildHandler()
	return s, nil
}

// Handler returns the HTTP handler, a seam for handler-level tests.
func (s *Server) Handler() http.Handler { return s.handler }

// Serve listens on the configured address, publishes the runtime file and
// serves until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.opts.Listen)
	if err != nil {
		return fmt.Errorf("listen panel: %w", err)
	}
	defer ln.Close()

	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return fmt.Errorf("listen panel: unexpected address %s", ln.Addr())
	}
	s.mu.Lock()
	s.bound = ln.Addr().String()
	s.mu.Unlock()
	info := RuntimeInfo{
		Host:    addr.IP.String(),
		Port:    addr.Port,
		Token:   s.opts.Token,
		PID:     os.Getpid(),
		Version: s.opts.Version,
	}
	if err := WriteRuntime(info); err != nil {
		return err
	}
	defer func() { _ = RemoveRuntime() }()
	s.logf().Infof("panel listening on %s", ln.Addr())
	if s.opts.OnReady != nil {
		s.opts.OnReady(info.URL())
	}

	srv := &http.Server{Handler: s.handler}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
		s.logf().Infof("panel stopped")
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func (s *Server) logf() Logger {
	if s.opts.Log != nil {
		return s.opts.Log
	}
	return discardLogger{}
}

// boundAddr returns the address the listener is actually bound to, once Serve
// has started. Before that it reports the configured address.
func (s *Server) boundAddr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.bound != "" {
		return s.bound
	}
	return s.opts.Listen
}

func validateListen(addr string) error {
	if err := config.ValidateLoopbackListen(addr); err != nil {
		return fmt.Errorf("web: %w", err)
	}
	return nil
}

// loopbackHost reports whether host names the loopback interface. It reuses the
// config validator so the panel and the config layer never disagree about what
// counts as loopback.
func loopbackHost(host string) bool { return config.IsLoopbackHost(host) }

type discardLogger struct{}

func (discardLogger) Debugf(string, ...any) {}
func (discardLogger) Infof(string, ...any)  {}
func (discardLogger) Warnf(string, ...any)  {}
func (discardLogger) Errorf(string, ...any) {}
