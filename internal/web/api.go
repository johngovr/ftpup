package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/service"
	"github.com/johngovr/ftpup/internal/state"
)

const (
	defaultHistoryLimit = 50
	maxHistoryLimit     = 500
	defaultNotifyLimit  = 50
	maxNotifyLimit      = 500
	maxDays             = 3660
)

func (s *Server) buildHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/history", s.handleHistory)
	mux.HandleFunc("GET /api/stats", s.handleStats)
	mux.HandleFunc("GET /api/notifications", s.handleNotifications)
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/config", s.handleConfig)
	mux.HandleFunc("POST /api/config", s.handleConfigSave)
	mux.HandleFunc("POST /api/control", s.handleControl)
	mux.HandleFunc("GET /api/service", s.handleService)
	mux.HandleFunc("POST /api/service", s.handleServiceAction)
	mux.HandleFunc("GET /api/", http.NotFound)
	mux.Handle("GET /", staticHandler())
	return s.security(mux)
}

// security enforces the loopback-only access rules: the Host header must name
// this machine, the Origin (when present) must match, and every API call must
// carry the run's random token.
func (s *Server) security(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hostAllowed(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden host")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin, r.Host) {
			writeError(w, http.StatusForbidden, "forbidden origin")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			token := r.Header.Get("X-FTPUP-Token")
			if subtle.ConstantTimeCompare([]byte(token), []byte(s.opts.Token)) != 1 {
				writeError(w, http.StatusUnauthorized, "invalid or missing token")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func hostAllowed(host string) bool {
	h, _, err := splitHostPort(host)
	if err != nil {
		return false
	}
	return loopbackHost(h)
}

// originAllowed accepts an Origin only when it is the same http origin as the
// request Host. It is deliberately narrower than hostAllowed: a loopback origin
// on another port is a different origin, and accepting it would widen the CSRF
// and DNS-rebinding surface.
func originAllowed(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

// splitHostPort tolerates a bare host without a port.
func splitHostPort(host string) (string, string, error) {
	if strings.Contains(host, ":") {
		h, p, err := net.SplitHostPort(host)
		if err != nil {
			return "", "", err
		}
		return strings.Trim(h, "[]"), p, nil
	}
	return host, "", nil
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	statuses, err := state.ParseStatuses(q["status"])
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := intParam(q, "limit", defaultHistoryLimit, 0, maxHistoryLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	offset, err := intParam(q, "offset", 0, 0, 1<<30)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	days, err := intParam(q, "days", 0, 0, maxDays)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	filter := state.HistoryFilter{
		FileContains: strings.TrimSpace(q.Get("file")),
		Statuses:     statuses,
		Limit:        limit,
		Offset:       offset,
	}
	if days > 0 {
		since, until := state.DaysWindow(days, s.opts.Now(), s.opts.Location)
		filter.Since = &since
		filter.Until = &until
	}

	items, err := s.opts.Store.QueryHistory(filter)
	if err != nil {
		s.logf().Warnf("panel history: %v", err)
		writeError(w, http.StatusInternalServerError, "query history failed")
		return
	}
	if items == nil {
		items = []state.ReportItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"count":  len(items),
		"limit":  limit,
		"offset": offset,
	})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	days, err := intParam(r.URL.Query(), "days", 7, 1, maxDays)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	since, until := state.DaysWindow(days, s.opts.Now(), s.opts.Location)
	result, err := s.opts.Store.AggregateStats(since, until)
	if err != nil {
		s.logf().Warnf("panel stats: %v", err)
		writeError(w, http.StatusInternalServerError, "query stats failed")
		return
	}
	if result.Days == nil {
		result.Days = []state.DayStat{}
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	limit, err := intParam(r.URL.Query(), "limit", defaultNotifyLimit, 0, maxNotifyLimit)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	items, err := s.opts.Store.RecentNotifications(limit)
	if err != nil {
		s.logf().Warnf("panel notifications: %v", err)
		writeError(w, http.StatusInternalServerError, "query notifications failed")
		return
	}
	if items == nil {
		items = []state.Notification{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

type controlStatus struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

// controlDisabledMessage explains why the panel's functional-control buttons
// are greyed out.
const controlDisabledMessage = "控制通道已关闭 (control.enabled = false)"

// ControlClient forwards a functional-control command to the daemon's local
// control channel. When the panel has no client, control is disabled and the
// UI greys its buttons out with a reason.
type ControlClient interface {
	Do(ctx context.Context, cmd control.Command) (control.Response, error)
}

type statusResponse struct {
	Version       string        `json:"version"`
	PID           int           `json:"pid"`
	StartedAt     time.Time     `json:"started_at"`
	UptimeSeconds int64         `json:"uptime_seconds"`
	Listen        string        `json:"listen"`
	Control       controlStatus `json:"control"`
	Daemon        daemonStatus  `json:"daemon"`
}

// daemonStatus reports the daemon's live runtime state. Running is false with a
// Reason whenever the control channel is disabled or cannot reach the daemon;
// the panel then shows "not running" instead of failing.
type daemonStatus struct {
	Running bool           `json:"running"`
	Reason  string         `json:"reason,omitempty"`
	Live    map[string]any `json:"live,omitempty"`
}

// daemonUnavailableMessage explains why the panel's runtime area shows "not
// running" when the control channel cannot reach the daemon.
const daemonUnavailableMessage = "守护进程未运行"

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctrl := controlStatus{Available: s.opts.Control != nil}
	daemon := daemonStatus{}
	switch {
	case !ctrl.Available:
		ctrl.Reason = controlDisabledMessage
		daemon.Reason = controlDisabledMessage
	default:
		resp, err := s.opts.Control.Do(r.Context(), control.Status)
		switch {
		case err != nil:
			// A missing or broken channel is a graceful "not running", never a
			// panel error, so it can never affect uploads, deletes or batches.
			s.logf().Debugf("panel status: control channel unavailable: %v", err)
			daemon.Reason = daemonUnavailableMessage
		case !resp.OK:
			daemon.Reason = resp.Message
		default:
			daemon.Running = true
			if live, ok := resp.Data.(map[string]any); ok {
				daemon.Live = live
			}
		}
	}
	now := s.opts.Now()
	writeJSON(w, http.StatusOK, statusResponse{
		Version:       s.opts.Version,
		PID:           os.Getpid(),
		StartedAt:     s.startedAt,
		UptimeSeconds: int64(now.Sub(s.startedAt).Seconds()),
		Listen:        s.boundAddr(),
		Control:       ctrl,
		Daemon:        daemon,
	})
}

// handleControl forwards a functional-control command from the panel to the
// daemon. It is POST-only (the route pattern enforces that), requires the run's
// token and a same-origin request (both enforced by security), and never lets a
// channel failure touch uploads, deletes or batch delivery.
func (s *Server) handleControl(w http.ResponseWriter, r *http.Request) {
	if s.opts.Control == nil {
		writeError(w, http.StatusServiceUnavailable, controlDisabledMessage)
		return
	}
	var req struct {
		Cmd string `json:"cmd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid control request")
		return
	}
	cmd, ok := control.ParseCommand(req.Cmd)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown control command %q", req.Cmd))
		return
	}
	resp, err := s.opts.Control.Do(r.Context(), cmd)
	if err != nil {
		s.logf().Warnf("panel control %s: %v", cmd, err)
		writeError(w, http.StatusBadGateway, "control channel unavailable")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// serviceUnavailableMessage explains why the panel's process-control buttons
// are greyed out when no controller is wired at all.
const serviceUnavailableMessage = "进程级控制不可用"

// handleService reports the daemon service's process-level state and whether
// this process may control it. It always succeeds: a missing controller, an
// unsupported platform or a missing privilege is reported through the
// controllable flag and reason, so the panel can grey its buttons out.
func (s *Server) handleService(w http.ResponseWriter, r *http.Request) {
	if s.opts.Service == nil {
		writeJSON(w, http.StatusOK, service.Status{
			State:        service.StateUnknown,
			Controllable: false,
			Reason:       serviceUnavailableMessage,
		})
		return
	}
	writeJSON(w, http.StatusOK, s.opts.Service.Status(r.Context()))
}

// handleServiceAction performs one process-level action (start/stop). It is
// POST-only, requires the run's token and a same-origin request (both enforced
// by security), and refuses with an explicit status when the process lacks the
// privilege instead of letting the action fail silently in the background.
func (s *Server) handleServiceAction(w http.ResponseWriter, r *http.Request) {
	if s.opts.Service == nil {
		writeError(w, http.StatusServiceUnavailable, serviceUnavailableMessage)
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid service request")
		return
	}

	var run func(context.Context) error
	switch req.Action {
	case "start":
		run = s.opts.Service.Start
	case "stop":
		run = s.opts.Service.Stop
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unknown service action %q", req.Action))
		return
	}

	status := s.opts.Service.Status(r.Context())
	if !status.Controllable {
		writeError(w, http.StatusForbidden, status.Reason)
		return
	}

	if err := run(r.Context()); err != nil {
		// The controller error can carry systemctl/SCM output; log it but never
		// relay the raw detail to the browser.
		s.logf().Warnf("panel service %s: %v", req.Action, err)
		writeError(w, http.StatusBadGateway, "service action failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleConfig serves the panel's 「配置」page: the current values, field
// schema and effective tiers for the exposed config tables, plus each
// secret-bearing field's set/unset status as reported by the running daemon,
// the soft machine-fact warnings and the file fingerprint the save endpoint
// expects back.
//
// The page must always render: a control failure degrades the secret status to
// "unknown" and never fails the request, so a panel feature can never affect
// uploads, deletes or batch delivery.
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if s.opts.ConfigPath == "" {
		writeError(w, http.StatusServiceUnavailable, configUnavailableMessage)
		return
	}
	cfg, err := config.Load(s.opts.ConfigPath)
	if err != nil {
		s.configLoadFailed(w, "load", err)
		return
	}
	fp, err := config.Fingerprint(s.opts.ConfigPath)
	if err != nil {
		s.configLoadFailed(w, "fingerprint", err)
		return
	}
	writeJSON(w, http.StatusOK, configResponse{
		Sections:    config.Describe(cfg),
		Secrets:     s.secretStatus(r.Context()),
		Warnings:    cfg.Warnings(),
		Fingerprint: fp,
	})
}

// configLoadFailed logs a config read failure and replies with a fixed,
// path-free 500 message. The raw error (which carries the file path and the OS
// detail) is only logged, never relayed to the browser.
func (s *Server) configLoadFailed(w http.ResponseWriter, what string, err error) {
	s.logf().Warnf("panel config %s: %v", what, err)
	writeError(w, http.StatusInternalServerError, "load config failed")
}

// handleConfigSave applies the panel's edits to ftpup.toml. It is POST-only
// (the route pattern enforces that), requires the run's token and a same-origin
// request (both enforced by security), and never lets a panel failure touch
// uploads, deletes or batch delivery.
//
// Status codes distinguish the failure classes the operator cares about: 400
// for an invalid edit (the file is untouched), 409 for a file changed under us
// (never a silent overwrite), 403 for a missing write privilege. When
// validate_only is set the edit is checked without writing, so the panel can
// give immediate feedback while the operator types.
func (s *Server) handleConfigSave(w http.ResponseWriter, r *http.Request) {
	if s.opts.ConfigPath == "" {
		writeError(w, http.StatusServiceUnavailable, configUnavailableMessage)
		return
	}
	var req struct {
		Edits        map[string]string `json:"edits"`
		Fingerprint  string            `json:"fingerprint"`
		Force        bool              `json:"force"`
		ValidateOnly bool              `json:"validate_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config request")
		return
	}

	if req.ValidateOnly {
		warnings, err := config.ValidateEdits(s.opts.ConfigPath, req.Edits)
		if err == nil {
			writeJSON(w, http.StatusOK, configSaveResponse{OK: true, Warnings: warnings})
			return
		}
		// A validation failure is the only class whose reason the browser may
		// see; it names a config field and carries no filesystem path. Any
		// other failure (read, stat, permissions) is a server-side problem:
		// log it and return a fixed message so the path never reaches the
		// browser.
		if config.IsValidationError(err) {
			writeJSON(w, http.StatusOK, configSaveResponse{OK: false, Message: err.Error(), Warnings: warnings})
			return
		}
		s.configLoadFailed(w, "validate", err)
		return
	}

	if len(req.Edits) == 0 {
		writeJSON(w, http.StatusOK, configSaveResponse{OK: true, Message: "没有改动"})
		return
	}

	// Detect an external edit before writing. A missing expected fingerprint is
	// treated as stale so the browser must re-read the file before saving; only
	// an explicit confirmation (force) may overwrite.
	if !req.Force {
		current, err := config.Fingerprint(s.opts.ConfigPath)
		if err != nil {
			s.configLoadFailed(w, "save fingerprint", err)
			return
		}
		if req.Fingerprint == "" || req.Fingerprint != current {
			writeError(w, http.StatusConflict, configConflictMessage)
			return
		}
	}

	if err := config.ApplyEdits(s.opts.ConfigPath, req.Edits); err != nil {
		// Log the detail; relay a readable, non-sensitive message to the panel.
		s.logf().Warnf("panel config save: %v", err)
		switch {
		case config.IsValidationError(err):
			writeError(w, http.StatusBadRequest, err.Error())
		case config.IsWriteError(err) && errors.Is(err, fs.ErrPermission):
			// Only a write-stage permission failure is "no write privilege".
			// A read/stat permission failure is a server-side problem and
			// falls through to the fixed 500 below.
			writeError(w, http.StatusForbidden, configPermissionMessage)
		default:
			writeError(w, http.StatusInternalServerError, "save config failed")
		}
		return
	}

	fp, err := config.Fingerprint(s.opts.ConfigPath)
	if err != nil {
		s.logf().Warnf("panel config save fingerprint: %v", err)
		writeError(w, http.StatusInternalServerError, "save config failed")
		return
	}
	writeJSON(w, http.StatusOK, configSaveResponse{OK: true, Message: "已保存", Fingerprint: fp})
}

// configConflictMessage tells the operator the file changed under the panel and
// that a confirmation is required, so the panel never silently overwrites.
const configConflictMessage = "配置文件已被外部修改，请刷新后确认覆盖"

// configPermissionMessage explains a write-privilege failure without leaking
// the raw OS error (which may contain a path), matching the service endpoints.
const configPermissionMessage = "无写入权限，无法保存配置（配置文件可能属于服务账户或 root）"

// configUnavailableMessage explains why the config page cannot render at all.
const configUnavailableMessage = "配置不可用（未指定配置文件）"

// secretStatusResponse reports whether each secret-bearing environment variable
// is set, as seen by the running daemon. Available is false (with a reason) when
// the control channel is disabled or the daemon is not running; the panel then
// shows 「未知」 instead of guessing from its own environment.
type secretStatusResponse struct {
	Available bool              `json:"available"`
	Reason    string            `json:"reason,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
}

// Secret presence values the panel renders as 已设置 / 未设置.
const (
	secretSet   = "set"
	secretUnset = "unset"
)

// secretStatus asks the daemon which secret variables are set. Any channel
// failure is only logged and degrades to "unknown".
func (s *Server) secretStatus(ctx context.Context) secretStatusResponse {
	if s.opts.Control == nil {
		return secretStatusResponse{Available: false, Reason: controlDisabledMessage}
	}
	resp, err := s.opts.Control.Do(ctx, control.Secrets)
	switch {
	case err != nil:
		s.logf().Debugf("panel config secrets: %v", err)
		return secretStatusResponse{Available: false, Reason: daemonUnavailableMessage}
	case !resp.OK:
		return secretStatusResponse{Available: false, Reason: resp.Message}
	}

	// The control client's Data is untyped JSON; decode it back into the typed
	// status so a fake and a real daemon behave the same.
	raw, err := json.Marshal(resp.Data)
	if err != nil {
		s.logf().Warnf("panel config secrets: marshal: %v", err)
		return secretStatusResponse{Available: false, Reason: daemonUnavailableMessage}
	}
	var status control.SecretStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		s.logf().Warnf("panel config secrets: decode: %v", err)
		return secretStatusResponse{Available: false, Reason: daemonUnavailableMessage}
	}
	fields := make(map[string]string, len(status.Fields))
	for key, set := range status.Fields {
		if set {
			fields[key] = secretSet
		} else {
			fields[key] = secretUnset
		}
	}
	return secretStatusResponse{Available: true, Fields: fields}
}

type configResponse struct {
	Sections    []config.Section     `json:"sections"`
	Secrets     secretStatusResponse `json:"secrets"`
	Warnings    []config.Warning     `json:"warnings,omitempty"`
	Fingerprint string               `json:"fingerprint"`
}

// configSaveResponse reports the result of a save or a validate-only request.
// Errors carries the human-readable reason; the HTTP status carries the class
// (400 invalid, 403 no privilege, 409 external change).
type configSaveResponse struct {
	OK          bool             `json:"ok"`
	Message     string           `json:"message,omitempty"`
	Warnings    []config.Warning `json:"warnings,omitempty"`
	Fingerprint string           `json:"fingerprint,omitempty"`
}

func intParam(q url.Values, name string, def, min, max int) (int, error) {
	raw := strings.TrimSpace(q.Get(name))
	if raw == "" {
		return def, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q", name, raw)
	}
	if v < min || v > max {
		return 0, fmt.Errorf("%s must be between %d and %d", name, min, max)
	}
	return v, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
