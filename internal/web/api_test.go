package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
)

const testToken = "test-token-1234567890"

// seedPanel writes records into a fresh database and returns a panel backed by
// a read-only store, plus the database path.
func seedPanel(t *testing.T, loc *time.Location, seed func(*state.Store)) (*Server, string) {
	t.Helper()
	return seedPanelAt(t, loc, nil, seed)
}

// seedPanelAt is seedPanel with an injectable clock; a nil now means time.Now.
func seedPanelAt(t *testing.T, loc *time.Location, now func() time.Time, seed func(*state.Store)) (*Server, string) {
	t.Helper()
	path := filepath.Join(testutil.TempDir(t), "state.db")
	w, err := state.Load(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	if seed != nil {
		seed(w)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := state.OpenReadOnly(path, loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })

	opts := Options{Store: ro, Location: loc, Token: testToken, Version: "test", Now: now}
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return srv, path
}

// panelWith builds a panel over a fresh empty database. Store, Location, Token
// and Version are filled in; apply sets any additional options (a control
// client, a service controller).
func panelWith(t *testing.T, apply func(*Options)) *Server {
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

	opts := Options{Store: ro, Location: loc, Token: testToken, Version: "test"}
	if apply != nil {
		apply(&opts)
	}
	srv, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// postJSON sends a JSON POST to path as the panel's own origin, optionally
// carrying the run token.
func postJSON(t *testing.T, srv *Server, path, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1"+path, strings.NewReader(body))
	req.Host = "127.0.0.1"
	req.Header.Set("Origin", "http://127.0.0.1")
	if token != "" {
		req.Header.Set("X-FTPUP-Token", token)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func do(t *testing.T, h http.Handler, method, target, token, host, origin string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	if host != "" {
		req.Host = host
	}
	if token != "" {
		req.Header.Set("X-FTPUP-Token", token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func get(t *testing.T, srv *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1"+path, testToken, "127.0.0.1", "")
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(rec.Body).Decode(&v); err != nil {
		t.Fatalf("decode response: %v (body %s)", err, rec.Body.String())
	}
	return v
}

func seedHistory(t *testing.T, loc *time.Location) func(*state.Store) {
	return func(s *state.Store) {
		base := time.Date(2026, 12, 17, 12, 0, 0, 0, loc)
		items := []state.ReportItem{
			{FileName: "Report.csv", Size: 100, Status: state.StatusOK,
				StartedAt: base.Add(-3 * time.Hour), FinishedAt: base.Add(-3*time.Hour + time.Minute)},
			{FileName: "report2.csv", Size: 200, Status: state.StatusFailed,
				StartedAt: base.Add(-2 * time.Hour), FinishedAt: base.Add(-2*time.Hour + time.Minute), Error: "boom"},
			{FileName: "other.txt", Size: 300, Status: state.StatusSkippedSame,
				StartedAt: base.Add(-time.Hour), FinishedAt: base.Add(-time.Hour + time.Minute)},
			{FileName: "big.bin", Size: 4000, Status: state.StatusOverwritten,
				StartedAt: base, FinishedAt: base.Add(time.Minute)},
			{FileName: "small.bin", Size: 10, Status: state.StatusOK,
				StartedAt: base.Add(time.Hour), FinishedAt: base.Add(time.Hour + time.Minute)},
		}
		for _, it := range items {
			it.Path = filepath.Join("/in", it.FileName)
			if err := s.RecordResult(it, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
}

type historyResponse struct {
	Items  []state.ReportItem `json:"items"`
	Count  int                `json:"count"`
	Limit  int                `json:"limit"`
	Offset int                `json:"offset"`
}

func TestHistoryEndpointFiltersAndPaginates(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, seedHistory(t, loc))

	all := decode[historyResponse](t, get(t, srv, "/api/history"))
	if all.Count != 5 {
		t.Fatalf("count = %d, want 5", all.Count)
	}
	// Newest first.
	if all.Items[0].FileName != "small.bin" || all.Items[4].FileName != "Report.csv" {
		t.Fatalf("order = %q..%q", all.Items[0].FileName, all.Items[4].FileName)
	}

	filtered := decode[historyResponse](t, get(t, srv, "/api/history?file=REPORT"))
	if filtered.Count != 2 {
		t.Fatalf("fuzzy filter count = %d, want 2", filtered.Count)
	}

	byStatus := decode[historyResponse](t, get(t, srv, "/api/history?status=failed,skipped_same"))
	if byStatus.Count != 2 {
		t.Fatalf("status filter count = %d, want 2", byStatus.Count)
	}

	page1 := decode[historyResponse](t, get(t, srv, "/api/history?limit=2&offset=0"))
	page2 := decode[historyResponse](t, get(t, srv, "/api/history?limit=2&offset=2"))
	if page1.Count != 2 || page2.Count != 2 {
		t.Fatalf("page counts = %d/%d", page1.Count, page2.Count)
	}
	if page1.Items[1].FileName == page2.Items[0].FileName {
		t.Fatalf("pages overlap: %q", page1.Items[1].FileName)
	}
	if page2.Offset != 2 || page2.Limit != 2 {
		t.Fatalf("pagination echo = offset %d limit %d", page2.Offset, page2.Limit)
	}
}

func TestHistoryEndpointRejectsBadStatus(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)
	rec := get(t, srv, "/api/history?status=bogus")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHistoryEndpointDaysWindow(t *testing.T) {
	loc := time.UTC
	// The seeded rows all fall on 2026-12-17.
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, loc)
	srv, _ := seedPanelAt(t, loc, func() time.Time { return now }, seedHistory(t, loc))

	// days=1 covers only 2026-12-18, so none of the seeded rows match.
	if rec := get(t, srv, "/api/history?days=1"); decode[historyResponse](t, rec).Count != 0 {
		t.Fatalf("days=1 should exclude rows from the previous day")
	}
	// days=2 reaches back to 2026-12-17 and includes every seeded row.
	all := decode[historyResponse](t, get(t, srv, "/api/history?days=2"))
	if all.Count != 5 {
		t.Fatalf("days=2 count = %d, want 5", all.Count)
	}
	// Without a days filter nothing is excluded by time.
	if unfiltered := decode[historyResponse](t, get(t, srv, "/api/history")); unfiltered.Count != 5 {
		t.Fatalf("no-days count = %d, want 5", unfiltered.Count)
	}
}

func TestStatsEndpointCountsOnlyTransferred(t *testing.T) {
	loc := time.UTC
	now := time.Now().In(loc)
	srv, _ := seedPanel(t, loc, func(s *state.Store) {
		records := []state.ReportItem{
			{FileName: "a", Size: 100, Status: state.StatusOK},
			{FileName: "b", Size: 250, Status: state.StatusOverwritten},
			{FileName: "c", Size: 999, Status: state.StatusSkippedSame},
			{FileName: "d", Size: 777, Status: state.StatusFailed},
		}
		for _, it := range records {
			it.Path = "/in/" + it.FileName
			it.StartedAt = now.Add(-time.Minute)
			it.FinishedAt = now.Add(-time.Minute)
			if err := s.RecordResult(it, nil); err != nil {
				t.Fatal(err)
			}
		}
	})

	rec := get(t, srv, "/api/stats?days=7")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	result := decode[state.StatsResult](t, rec)
	if result.Totals.Bytes != 350 {
		t.Fatalf("transferred bytes = %d, want 350 (ok+overwritten only)", result.Totals.Bytes)
	}
	if result.Totals.OK != 2 || result.Totals.Skipped != 1 || result.Totals.Failed != 1 {
		t.Fatalf("totals = %+v", result.Totals)
	}
}

func TestStatsEndpointEmptyWindowReturnsArray(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)
	rec := get(t, srv, "/api/stats?days=7")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	result := decode[state.StatsResult](t, rec)
	if result.Days == nil {
		t.Fatalf("empty window must encode as [] not null")
	}
	if len(result.Days) != 0 {
		t.Fatalf("days = %+v", result.Days)
	}
}

func TestNotificationsEndpointShowsRecent(t *testing.T) {
	loc := time.UTC
	base := time.Date(2026, 12, 17, 12, 0, 0, 0, loc)
	srv, _ := seedPanel(t, loc, func(s *state.Store) {
		for i, title := range []string{"first", "second", "third"} {
			if err := s.AddNotification(state.Notification{
				Kind: state.NotificationFile, Severity: state.SeverityInfo,
				Title: title, Body: "body", Bytes: int64(i), CreatedAt: base.Add(time.Duration(i) * time.Minute),
			}); err != nil {
				t.Fatal(err)
			}
		}
		pending, err := s.UndisplayedNotifications(0)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.MarkNotificationDisplayed(pending[0].ID); err != nil {
			t.Fatal(err)
		}
	})

	rec := get(t, srv, "/api/notifications?limit=10")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := decode[struct {
		Items []state.Notification `json:"items"`
	}](t, rec)
	if len(body.Items) != 3 {
		t.Fatalf("items = %d, want 3 (displayed included)", len(body.Items))
	}
	if body.Items[0].Title != "third" {
		t.Fatalf("newest first, got %q", body.Items[0].Title)
	}
	var displayed int
	for _, n := range body.Items {
		if n.DisplayedAt != nil {
			displayed++
		}
	}
	if displayed != 1 {
		t.Fatalf("displayed count = %d, want 1", displayed)
	}
}

type statusBody struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
	Control struct {
		Available bool   `json:"available"`
		Reason    string `json:"reason"`
	} `json:"control"`
	Daemon struct {
		Running bool              `json:"running"`
		Reason  string            `json:"reason"`
		Live    *control.Snapshot `json:"live"`
	} `json:"daemon"`
}

func TestStatusEndpoint(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)
	rec := get(t, srv, "/api/status")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := decode[statusBody](t, rec)
	if body.Version != "test" || body.PID != os.Getpid() {
		t.Fatalf("status = %+v", body)
	}
	// A panel built without a control client reports control as unavailable.
	if body.Control.Available {
		t.Fatal("control must report unavailable without a control client")
	}
}

func TestServesIndexWithoutToken(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/", "", "127.0.0.1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("index status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct == "" {
		t.Fatalf("missing content type")
	}
	// The page could not function without its script.
	js := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/app.js", "", "127.0.0.1", "")
	if js.Code != http.StatusOK {
		t.Fatalf("app.js status = %d", js.Code)
	}
}
