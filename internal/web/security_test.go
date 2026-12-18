package web

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
)

func TestSecurityRequiresToken(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)

	// No token at all.
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", "", "127.0.0.1", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status = %d, want 401", rec.Code)
	}
	// Wrong token.
	rec = do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", "nope", "127.0.0.1", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}
	// Correct token.
	rec = do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", testToken, "127.0.0.1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200", rec.Code)
	}
}

func TestSecurityRejectsForeignHost(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", testToken, "evil.example.com", "")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign host status = %d, want 403", rec.Code)
	}
}

// TestSecurityOriginMustMatchHost requires the Origin to name the same host
// (and port) as the request Host. A loopback origin on another port is a
// different origin and must be refused, not accepted just because it is
// loopback.
func TestSecurityOriginMustMatchHost(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)

	// A foreign origin is rejected.
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", testToken, "127.0.0.1", "http://evil.example.com")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign origin status = %d, want 403", rec.Code)
	}
	// A loopback origin on a different port than the request Host is rejected.
	rec = do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", testToken, "127.0.0.1", "http://127.0.0.1:9999")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-port loopback origin status = %d, want 403", rec.Code)
	}
	// A non-http origin is rejected.
	rec = do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", testToken, "127.0.0.1", "https://127.0.0.1")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("https origin status = %d, want 403", rec.Code)
	}
	// The panel's own origin (scheme http, host equal to the request Host) passes.
	rec = do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1:8080/api/status", testToken, "127.0.0.1:8080", "http://127.0.0.1:8080")
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin status = %d, want 200", rec.Code)
	}
	// A missing Origin (same-origin browser GET) passes.
	rec = do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/status", testToken, "127.0.0.1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("missing origin status = %d, want 200", rec.Code)
	}
}

func TestUnknownAPIPathIsNotFound(t *testing.T) {
	loc := time.UTC
	srv, _ := seedPanel(t, loc, nil)
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/nope", testToken, "127.0.0.1", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown api status = %d, want 404", rec.Code)
	}
}

func TestNewRejectsNonLoopbackListen(t *testing.T) {
	loc := time.UTC
	ro, err := state.OpenReadOnly(filepath.Join(testutilTempDB(t)), loc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ro.Close() })
	if _, err := New(Options{Store: ro, Token: testToken, Listen: "0.0.0.0:0"}); err == nil {
		t.Fatal("expected non-loopback listen to be rejected")
	}
}

// TestPanelNeverWritesDatabase asserts the read-only invariant: browsing every
// endpoint leaves the row counts, schema version and notification state intact.
func TestPanelNeverWritesDatabase(t *testing.T) {
	loc := time.UTC
	srv, path := seedPanel(t, loc, func(s *state.Store) {
		now := time.Now().In(loc)
		if err := s.RecordResult(state.ReportItem{
			Path: "/in/a.txt", FileName: "a.txt", Size: 5, Status: state.StatusOK,
			StartedAt: now, FinishedAt: now,
		}, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.AddNotification(state.Notification{
			Kind: state.NotificationFile, Severity: state.SeverityInfo,
			Title: "hello", Body: "body", CreatedAt: now,
		}); err != nil {
			t.Fatal(err)
		}
	})

	for _, p := range []string{"/api/history", "/api/stats?days=7", "/api/notifications", "/api/status"} {
		if rec := get(t, srv, p); rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", p, rec.Code)
		}
	}

	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("schema version changed to %d", version)
	}
	var records, notifications, undisplayed int
	if err := db.QueryRow(`SELECT COUNT(*) FROM upload_record`).Scan(&records); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM notification`).Scan(&notifications); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM notification WHERE displayed_at IS NULL`).Scan(&undisplayed); err != nil {
		t.Fatal(err)
	}
	if records != 1 || notifications != 1 || undisplayed != 1 {
		t.Fatalf("panel changed the database: records=%d notifications=%d undisplayed=%d", records, notifications, undisplayed)
	}
}

func testutilTempDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(testutil.TempDir(t), "state.db")
	s, err := state.Load(path, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
