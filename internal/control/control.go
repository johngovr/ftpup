// Package control implements the daemon's local control channel: a
// newline-delimited JSON protocol spoken over a per-user local IPC transport
// (a unix socket on Linux, a named pipe on Windows). The operating system
// isolates the channel by user, so no application-layer token is added.
//
// The daemon runs the Server; the desktop agent runs the Client. The protocol
// carries functional control only — pausing transfers, triggering a scan or a
// report flush and reading a status snapshot. It never touches the upload,
// delete or batch paths, and a channel failure is reported to the caller
// without affecting them.
package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

// Command is a functional-control verb sent to the daemon.
type Command string

const (
	// Pause stops the daemon from accepting new uploads. Uploads already in
	// flight finish, so the pause is graceful and leaves no half-written
	// upload or orphan temporary file behind.
	Pause Command = "pause"
	// Resume restarts accepting new uploads.
	Resume Command = "resume"
	// RetryNow asks the daemon to scan for eligible files now instead of
	// waiting for the next scan interval.
	RetryNow Command = "retry-now"
	// FlushNow sends the pending report batch immediately, like an early idle
	// flush, without dropping any pending result.
	FlushNow Command = "flush-now"
	// Status returns the daemon's functional-control snapshot.
	Status Command = "status"
	// Secrets reports, per secret-bearing config field, whether the environment
	// variable it names is set in the daemon's environment. It carries no
	// secret value, only presence.
	Secrets Command = "secrets"
	// Reload asks the daemon to reread its config file, validate it and replace
	// the in-memory config without rebuilding the objects snapshotted at
	// construction (scanner, connection factory, logger, mailer, control
	// server). It reports which changes took effect immediately and which need
	// a daemon restart.
	Reload Command = "reload"
)

// ParseCommand maps a wire string to a Command. The boolean is false for a
// verb the daemon does not know.
func ParseCommand(s string) (Command, bool) {
	switch c := Command(s); c {
	case Pause, Resume, RetryNow, FlushNow, Status, Secrets, Reload:
		return c, true
	default:
		return "", false
	}
}

// Request is one newline-delimited request line.
type Request struct {
	Cmd Command `json:"cmd"`
}

// Response is one newline-delimited response line. Data is always an object so
// clients can rely on its shape even for commands that carry no payload.
type Response struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

// Snapshot is the daemon's live runtime state, returned by the status command.
// It is assembled from in-memory counters only: reading it never touches the
// state database and never affects uploads, deletes or batch delivery.
type Snapshot struct {
	// Paused reports whether the daemon is currently accepting new uploads.
	Paused bool `json:"paused"`
	// InFlight is the number of uploads a worker is transferring right now.
	InFlight int `json:"in_flight"`
	// Files lists the local paths of those in-flight uploads.
	Files []string `json:"files"`
	// Queued is the number of eligible files waiting for a worker.
	Queued int `json:"queued"`
	// Connected reports whether the daemon holds a usable remote connection;
	// it is cleared when a transfer drops the connection and restored once a
	// later transfer succeeds.
	Connected bool `json:"connected"`
	// Reconnects counts connection drops the daemon handled since it started.
	Reconnects int `json:"reconnects"`
}

// Backend is the daemon behaviour the channel drives. It is satisfied by
// *app.App.
type Backend interface {
	Pause() error
	Resume() error
	RetryNow() error
	FlushNow() error
	// Snapshot returns the daemon's live runtime state for the status command.
	Snapshot() Snapshot
	// SecretStatus reports which secret-bearing environment variables the daemon
	// reads are set. It never reveals a secret value.
	SecretStatus() SecretStatus
	// Reload rereads the daemon's config file, validates it and replaces the
	// in-memory config, without rebuilding the objects snapshotted at
	// construction. It reports which fields applied immediately and which need
	// a daemon restart. A read or validation failure returns an error and
	// leaves the running config untouched.
	Reload() (ReloadResult, error)
}

// ReloadResult reports the outcome of a config reload: the fields whose changes
// took effect immediately and those that require a daemon restart. Keys are
// dotted config keys, e.g. "remote.base_path".
//
// It covers only what the daemon itself drives. agent-restart fields (ui.*,
// notify.min_interval) and no-op fields (remote.host_key_check, remote.passive)
// are deliberately absent: the daemon neither applies nor restarts for them, so
// the panel reads their tier from the config schema (GET /api/config) and
// presents them on its own. Keeping them off the wire is what makes this a
// faithful report of the daemon's action.
type ReloadResult struct {
	// Applied lists the fields a running daemon picked up right away (tier hot).
	Applied []string `json:"applied"`
	// RestartRequired lists the fields that only take effect after the daemon
	// restarts (tier daemon-restart).
	RestartRequired []string `json:"restart_required"`
}

// SecretStatus reports whether the environment variable each secret-bearing
// config field names is set in the daemon's own environment. Fields maps a
// config field key (e.g. "remote.password_env") to whether that variable is
// present. The panel renders "已设置 / 未设置" from it and never sees a value.
//
// It is a config-level fact rather than live runtime state, so it lives beside
// the status snapshot instead of inside it.
type SecretStatus struct {
	Fields map[string]bool `json:"fields"`
}

// handle maps one request to a response. An unknown verb and a backend error
// both become ok=false with a message, never a dropped connection.
func handle(b Backend, req Request) Response {
	switch req.Cmd {
	case Pause:
		if err := b.Pause(); err != nil {
			return failure(req.Cmd, err)
		}
		return success("transfers paused", nil)
	case Resume:
		if err := b.Resume(); err != nil {
			return failure(req.Cmd, err)
		}
		return success("transfers resumed", nil)
	case RetryNow:
		if err := b.RetryNow(); err != nil {
			return failure(req.Cmd, err)
		}
		return success("scan requested", nil)
	case FlushNow:
		if err := b.FlushNow(); err != nil {
			return failure(req.Cmd, err)
		}
		return success("report flush requested", nil)
	case Status:
		return success("status", b.Snapshot())
	case Secrets:
		return success("secrets", b.SecretStatus())
	case Reload:
		res, err := b.Reload()
		if err != nil {
			return failure(req.Cmd, err)
		}
		return success("config reloaded", res)
	default:
		return Response{
			OK:      false,
			Message: fmt.Sprintf("unknown command %q", req.Cmd),
			Data:    map[string]any{},
		}
	}
}

func success(message string, data any) Response {
	if data == nil {
		data = map[string]any{}
	}
	return Response{OK: true, Message: message, Data: data}
}

func failure(cmd Command, err error) Response {
	return Response{
		OK:      false,
		Message: fmt.Sprintf("%s: %v", cmd, err),
		Data:    map[string]any{},
	}
}

// Logger is the subset of logging.Logger used by the control channel.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// Server serves the control protocol to local clients over the platform
// transport.
type Server struct {
	backend Backend
	log     Logger
	listen  func() (net.Listener, error)

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

// NewServer builds a server over the platform transport (a unix socket on
// Linux, a named pipe on Windows).
func NewServer(backend Backend, log Logger) *Server {
	return &Server{
		backend: backend,
		log:     log,
		listen:  listenPlatform,
		conns:   make(map[net.Conn]struct{}),
	}
}

// Serve listens and serves until ctx is cancelled, then closes the listener
// and any open connection. It returns nil on a clean shutdown.
func (s *Server) Serve(ctx context.Context) error {
	ln, err := s.listen()
	if err != nil {
		return err
	}
	defer ln.Close()

	s.logf().Infof("control channel listening on %s", ln.Addr())

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			s.closeAll(ln)
		case <-stop:
		}
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				s.wg.Wait()
				return nil
			}
			return fmt.Errorf("control: accept: %w", err)
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serveConn(conn)
	}
}

// closeAll closes the listener and every open connection so Accept and the
// per-connection decoders return promptly on shutdown.
func (s *Server) closeAll(ln net.Listener) {
	_ = ln.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.Close()
	}
}

func (s *Server) serveConn(conn net.Conn) {
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
		s.wg.Done()
	}()

	dec := json.NewDecoder(conn)
	enc := json.NewEncoder(conn)
	for {
		var req Request
		if err := dec.Decode(&req); err != nil {
			return
		}
		if err := enc.Encode(handle(s.backend, req)); err != nil {
			return
		}
	}
}

func (s *Server) logf() Logger {
	if s.log != nil {
		return s.log
	}
	return discardLogger{}
}

// requestTimeout bounds a control round-trip so the panel and tray cannot hang
// on a stuck daemon.
const requestTimeout = 5 * time.Second

// Client sends functional-control commands to a running daemon.
type Client struct {
	dial func(ctx context.Context) (net.Conn, error)
}

// NewClient builds a client over the platform transport.
func NewClient() *Client {
	return &Client{dial: dialPlatform}
}

// Do sends one command and returns the daemon's response. A transport error
// (no daemon listening, channel closed) is returned as an error and never
// affects the daemon's upload, delete or batch paths.
func (c *Client) Do(ctx context.Context, cmd Command) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	conn, err := c.dial(ctx)
	if err != nil {
		return Response{}, fmt.Errorf("control: connect: %w", err)
	}
	defer conn.Close()

	// ctx always carries the request deadline; propagate it to the socket so a
	// stuck daemon cannot hang the caller.
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}

	if err := json.NewEncoder(conn).Encode(Request{Cmd: cmd}); err != nil {
		return Response{}, fmt.Errorf("control: send %s: %w", cmd, err)
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return Response{}, fmt.Errorf("control: read response to %s: %w", cmd, err)
	}
	return resp, nil
}

type discardLogger struct{}

func (discardLogger) Debugf(string, ...any) {}
func (discardLogger) Infof(string, ...any)  {}
func (discardLogger) Warnf(string, ...any)  {}
func (discardLogger) Errorf(string, ...any) {}
