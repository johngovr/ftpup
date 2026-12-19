package web

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
)

// writeCommentConfig writes a loadable config with comments and alignment, the
// shape the panel must survive when it writes an edit back.
func writeCommentConfig(t *testing.T) string {
	t.Helper()
	dir := testutil.TempDir(t)
	watch := filepath.ToSlash(filepath.Join(dir, "inbox"))
	body := "# 顶部说明：请勿删除\n" +
		"[watch]\n" +
		"dir       = \"" + watch + "\"   # 监控目录\n" +
		"recursive = true\n" +
		"\n" +
		"[remote]\n" +
		"host         = \"old.example.com\"  # 远端主机\n" +
		"user         = \"backup\"\n" +
		"password_env = \"FTPUP_TEST_PANEL_PASSWORD\"\n"
	path := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func readPanelFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func panelFingerprint(t *testing.T, srv *Server) string {
	t.Helper()
	body := decode[configBody](t, get(t, srv, "/api/config"))
	if body.Fingerprint == "" {
		t.Fatal("GET /api/config returned an empty fingerprint")
	}
	return body.Fingerprint
}

type configSaveBody struct {
	OK          bool             `json:"ok"`
	Message     string           `json:"message"`
	Warnings    []config.Warning `json:"warnings"`
	Fingerprint string           `json:"fingerprint"`
}

type errorBody struct {
	Error string `json:"error"`
}

func saveBody(fingerprint string, edits string) string {
	return fmt.Sprintf(`{"fingerprint":%q,"edits":{%s}}`, fingerprint, edits)
}

// TestConfigSavePreservesComments is the ticket's headline contract: a save
// through the panel changes only the edited values and leaves every comment and
// untouched line byte-for-byte intact.
func TestConfigSavePreservesComments(t *testing.T) {
	path := writeCommentConfig(t)
	srv := panelWithConfig(t, path, nil)
	fp := panelFingerprint(t, srv)
	before := readPanelFile(t, path)

	rec := postJSON(t, srv, "/api/config", testToken,
		saveBody(fp, `"remote.host":"new.example.com","watch.recursive":"false"`))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := decode[configSaveBody](t, rec)
	if !body.OK {
		t.Fatalf("save not ok: %+v", body)
	}

	got := readPanelFile(t, path)
	for _, want := range []string{
		"# 顶部说明：请勿删除",
		"# 监控目录",
		"# 远端主机",
		`host         = "new.example.com"  # 远端主机`,
		"recursive = false",
		`password_env = "FTPUP_TEST_PANEL_PASSWORD"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("saved file missing %q\n---\n%s", want, got)
		}
	}
	if strings.Contains(got, "old.example.com") {
		t.Error("old value survived the save")
	}
	if strings.Count(before, "\n") != strings.Count(got, "\n") {
		t.Errorf("line count changed: before %d after %d", strings.Count(before, "\n"), strings.Count(got, "\n"))
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("saved config must load: %v", err)
	}
}

// TestConfigSaveRejectsInvalidValueKeepsFile proves a hard validation failure is
// a 400 with an explicit reason and leaves the file unchanged.
func TestConfigSaveRejectsInvalidValueKeepsFile(t *testing.T) {
	cases := []struct {
		name  string
		edits string
		want  string
	}{
		{"enum", `"remote.protocol":"gopher"`, "remote.protocol"},
		{"range", `"remote.concurrency":"0"`, "remote.concurrency"},
		{"required", `"remote.host":""`, "remote.host"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeCommentConfig(t)
			srv := panelWithConfig(t, path, nil)
			fp := panelFingerprint(t, srv)
			before := readPanelFile(t, path)

			rec := postJSON(t, srv, "/api/config", testToken, saveBody(fp, tc.edits))
			if rec.Code != 400 {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			if body := decode[errorBody](t, rec); !strings.Contains(body.Error, tc.want) {
				t.Fatalf("error = %q, want it to mention %q", body.Error, tc.want)
			}
			if after := readPanelFile(t, path); after != before {
				t.Fatalf("file changed on a rejected save\n---before---\n%s\n---after---\n%s", before, after)
			}
		})
	}
}

// TestConfigSaveDetectsExternalChange pins the anti-silent-overwrite rule: a
// stale fingerprint is refused with 409 and the external edit survives until the
// operator confirms with force.
func TestConfigSaveDetectsExternalChange(t *testing.T) {
	path := writeCommentConfig(t)
	srv := panelWithConfig(t, path, nil)
	fp := panelFingerprint(t, srv)

	orig := readPanelFile(t, path)
	if err := os.WriteFile(path, []byte(orig+"# 别人刚加的注释\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	external := readPanelFile(t, path)

	rec := postJSON(t, srv, "/api/config", testToken,
		saveBody(fp, `"remote.host":"new.example.com"`))
	if rec.Code != 409 {
		t.Fatalf("status = %d, want 409 (body %s)", rec.Code, rec.Body.String())
	}
	if after := readPanelFile(t, path); after != external {
		t.Fatal("config was overwritten without confirmation")
	}

	forced := postJSON(t, srv, "/api/config", testToken,
		`{"force":true,"edits":{"remote.host":"new.example.com"}}`)
	if forced.Code != 200 {
		t.Fatalf("forced status = %d, want 200 (body %s)", forced.Code, forced.Body.String())
	}
	got := readPanelFile(t, path)
	if !strings.Contains(got, "new.example.com") || !strings.Contains(got, "# 别人刚加的注释") {
		t.Fatalf("forced save lost content:\n%s", got)
	}
}

// TestConfigSavePermissionDenied proves a missing write privilege is an explicit
// 403 with a readable message and never a silent failure or a corrupt file.
//
// It models the documented deployment risk from ADR-0006: `/etc/ftpup/ftpup.toml`
// often belongs to the service account or root, so a desktop-user panel can read
// the file but not create a sibling temp file to replace it. The operator must
// see a fixed, readable reason — never the raw OS error or the file's path — and
// the original file must stay byte-for-byte unchanged.
func TestConfigSavePermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses directory permissions")
	}
	dir := testutil.TempDir(t)
	watch := filepath.ToSlash(filepath.Join(dir, "inbox"))
	path := filepath.Join(dir, "ftpup.toml")
	body := "[watch]\ndir = \"" + watch + "\"\n[remote]\nhost = \"h\"\nuser = \"u\"\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	before := readPanelFile(t, path)

	srv := panelWithConfig(t, path, nil)
	fp := panelFingerprint(t, srv)
	rec := postJSON(t, srv, "/api/config", testToken, saveBody(fp, `"remote.host":"x"`))
	if rec.Code != 403 {
		t.Fatalf("status = %d, want 403 (body %s)", rec.Code, rec.Body.String())
	}
	errBody := decode[errorBody](t, rec)
	if errBody.Error == "" {
		t.Fatal("403 must carry a readable reason")
	}
	for _, leak := range []string{dir, path, "permission denied", "operation not permitted"} {
		if strings.Contains(errBody.Error, leak) {
			t.Fatalf("403 message leaked %q: %s", leak, errBody.Error)
		}
	}
	if after := readPanelFile(t, path); after != before {
		t.Fatalf("file changed despite the failed save\n---before---\n%s\n---after---\n%s", before, after)
	}
}

// TestConfigSaveReadErrorIs500NotForbidden pins the failure classification the
// review called out: a read/IO failure (the file is missing here, the panel can
// never read it) is a 500 with a fixed message, not the 403 "no write
// privilege" and never the raw OS error carrying the path.
func TestConfigSaveReadErrorIs500NotForbidden(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "missing.toml")
	srv := panelWithConfig(t, path, nil)

	rec := postJSON(t, srv, "/api/config", testToken,
		`{"force":true,"edits":{"remote.host":"x"}}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	body := decode[errorBody](t, rec)
	if body.Error != "save config failed" {
		t.Fatalf("error = %q, want the fixed %q", body.Error, "save config failed")
	}
	for _, leak := range []string{dir, path, "no such file", "permission denied"} {
		if strings.Contains(body.Error, leak) {
			t.Fatalf("500 message leaked %q: %s", leak, body.Error)
		}
	}
}

// TestConfigValidateOnlyReadErrorIs500WithoutPath covers the immediate-feedback
// path's failure classification: only a *validation* failure may come back as a
// readable 200; a read/IO failure is a fixed 500 that never leaks the path.
func TestConfigValidateOnlyReadErrorIs500WithoutPath(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "missing.toml")
	srv := panelWithConfig(t, path, nil)

	rec := postJSON(t, srv, "/api/config", testToken,
		`{"validate_only":true,"edits":{"remote.host":"x"}}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	body := decode[errorBody](t, rec)
	if body.Error != "load config failed" {
		t.Fatalf("error = %q, want the fixed %q", body.Error, "load config failed")
	}
	for _, leak := range []string{dir, path, "no such file", "permission denied"} {
		if strings.Contains(body.Error, leak) {
			t.Fatalf("500 message leaked %q: %s", leak, body.Error)
		}
	}
}

// TestConfigSaveReadPermissionIs500NotForbidden pins the other half of the
// classification: a file the panel may not *read* (permission denied on open)
// must not be reported as "no write privilege". It is a server-side 500 with a
// fixed message, never the raw OS error or the path.
func TestConfigSaveReadPermissionIs500NotForbidden(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses file permissions")
	}
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(path, []byte("[remote]\n"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	srv := panelWithConfig(t, path, nil)

	// force skips the pre-save fingerprint read so the failure happens in the
	// read inside ApplyEdits, isolating the read-vs-write distinction.
	rec := postJSON(t, srv, "/api/config", testToken,
		`{"force":true,"edits":{"remote.host":"x"}}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	body := decode[errorBody](t, rec)
	if body.Error != "save config failed" {
		t.Fatalf("error = %q, want the fixed %q", body.Error, "save config failed")
	}
	for _, leak := range []string{dir, path, "permission denied"} {
		if strings.Contains(body.Error, leak) {
			t.Fatalf("500 message leaked %q: %s", leak, body.Error)
		}
	}
}

// TestConfigSaveRequiresTokenAndOrigin keeps the write endpoint behind the same
// security as the rest of the panel.
func TestConfigSaveRequiresTokenAndOrigin(t *testing.T) {
	path := writeCommentConfig(t)
	srv := panelWithConfig(t, path, nil)

	noToken := postJSON(t, srv, "/api/config", "", saveBody("x", `"remote.host":"y"`))
	if noToken.Code != 401 {
		t.Fatalf("missing token status = %d, want 401", noToken.Code)
	}
	foreign := do(t, srv.Handler(), http.MethodPost, "http://127.0.0.1/api/config", testToken, "127.0.0.1", "http://evil.example.com")
	if foreign.Code != 403 {
		t.Fatalf("foreign origin status = %d, want 403", foreign.Code)
	}
}

// TestConfigSaveNeverWritesSecretValue proves the panel can rename the password
// environment variable (an ordinary editable item) while a configured password
// value never reaches the file or the response.
func TestConfigSaveNeverWritesSecretValue(t *testing.T) {
	path := writeCommentConfig(t)
	const sentinel = "s3cr3t-do-not-write"
	t.Setenv("FTPUP_TEST_PANEL_PASSWORD", sentinel)

	srv := panelWithConfig(t, path, nil)
	fp := panelFingerprint(t, srv)
	rec := postJSON(t, srv, "/api/config", testToken,
		saveBody(fp, `"remote.password_env":"FTPUP_NEW_PASSWORD_VAR"`))
	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), sentinel) {
		t.Fatal("response leaked the secret value")
	}
	got := readPanelFile(t, path)
	if strings.Contains(got, sentinel) {
		t.Fatal("file leaked the secret value")
	}
	if !strings.Contains(got, "FTPUP_NEW_PASSWORD_VAR") {
		t.Fatalf("password environment variable not renamed:\n%s", got)
	}
}

// TestConfigValidateOnlyDoesNotWrite covers the panel's immediate-feedback path:
// it runs the full rule set but never touches the file, valid or not.
func TestConfigValidateOnlyDoesNotWrite(t *testing.T) {
	path := writeCommentConfig(t)
	srv := panelWithConfig(t, path, nil)
	before := readPanelFile(t, path)

	bad := postJSON(t, srv, "/api/config", testToken,
		`{"validate_only":true,"edits":{"remote.host":""}}`)
	if bad.Code != 200 {
		t.Fatalf("validate-only status = %d, want 200", bad.Code)
	}
	badBody := decode[configSaveBody](t, bad)
	if badBody.OK {
		t.Fatal("invalid edit reported ok")
	}
	if !strings.Contains(badBody.Message, "remote.host") {
		t.Fatalf("reason = %q, want it to mention remote.host", badBody.Message)
	}

	good := postJSON(t, srv, "/api/config", testToken,
		`{"validate_only":true,"edits":{"remote.host":"ok.example.com"}}`)
	if good.Code != 200 {
		t.Fatalf("validate-only status = %d, want 200", good.Code)
	}
	if body := decode[configSaveBody](t, good); !body.OK {
		t.Fatalf("valid edit reported not ok: %+v", body)
	}
	if readPanelFile(t, path) != before {
		t.Fatal("validate-only wrote the file")
	}
}

// TestConfigEndpointReportsSoftWarningsAndStillSaves covers the warning
// classification: a machine fact (a watch dir that does not exist) is surfaced
// but never blocks a save.
func TestConfigEndpointReportsSoftWarningsAndStillSaves(t *testing.T) {
	path := writeCommentConfig(t) // the watch root is never created
	srv := panelWithConfig(t, path, nil)

	body := decode[configBody](t, get(t, srv, "/api/config"))
	if len(body.Warnings) == 0 {
		t.Fatal("expected a soft warning for the missing watch root")
	}
	if body.Warnings[0].Message == "" {
		t.Fatal("warning without a message")
	}

	rec := postJSON(t, srv, "/api/config", testToken,
		saveBody(body.Fingerprint, `"remote.host":"still.example.com"`))
	if rec.Code != 200 {
		t.Fatalf("save with a soft warning status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestConfigSaveMissingConfigPath reports the same 503 as GET when the panel has
// no config file wired at all.
func TestConfigSaveMissingConfigPath(t *testing.T) {
	srv := panelWith(t, nil)
	rec := postJSON(t, srv, "/api/config", testToken, `{"force":true,"edits":{"remote.host":"x"}}`)
	if rec.Code != 503 {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}
