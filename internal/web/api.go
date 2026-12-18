package web

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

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
		if origin := r.Header.Get("Origin"); origin != "" && !originAllowed(origin) {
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

func originAllowed(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return hostAllowed(u.Host)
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
	Available bool `json:"available"`
}

type statusResponse struct {
	Version       string        `json:"version"`
	PID           int           `json:"pid"`
	StartedAt     time.Time     `json:"started_at"`
	UptimeSeconds int64         `json:"uptime_seconds"`
	Listen        string        `json:"listen"`
	Control       controlStatus `json:"control"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	now := s.opts.Now()
	writeJSON(w, http.StatusOK, statusResponse{
		Version:       s.opts.Version,
		PID:           os.Getpid(),
		StartedAt:     s.startedAt,
		UptimeSeconds: int64(now.Sub(s.startedAt).Seconds()),
		Listen:        s.boundAddr(),
		// Functional control arrives with the control channel (M3); until then
		// the panel reports it as unavailable rather than pretending.
		Control: controlStatus{Available: false},
	})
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
