package web

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/testutil"
)

// writePanelConfig writes a minimal, valid ftpup.toml into a fresh temp dir and
// returns its path. The panel loads it fresh on every /api/config request.
func writePanelConfig(t *testing.T) string {
	t.Helper()
	dir := testutil.TempDir(t)
	watch := filepath.ToSlash(filepath.Join(dir, "inbox"))
	body := "[watch]\ndir = \"" + watch + "\"\n\n" +
		"[remote]\nhost = \"example.com\"\nuser = \"backup\"\n" +
		"password_env = \"FTPUP_TEST_PANEL_PASSWORD\"\n"
	path := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// panelWithConfig builds a panel over a config file and applies any extra
// options (usually a control client).
func panelWithConfig(t *testing.T, cfgPath string, apply func(*Options)) *Server {
	t.Helper()
	return panelWith(t, func(o *Options) {
		o.ConfigPath = cfgPath
		if apply != nil {
			apply(o)
		}
	})
}

type configBody struct {
	Sections    []config.Section `json:"sections"`
	Fingerprint string           `json:"fingerprint"`
	Warnings    []config.Warning `json:"warnings"`
	Secrets     struct {
		Available bool              `json:"available"`
		Reason    string            `json:"reason"`
		Fields    map[string]string `json:"fields"`
	} `json:"secrets"`
}

func (b configBody) section(name string) *config.Section {
	for i := range b.Sections {
		if b.Sections[i].Name == name {
			return &b.Sections[i]
		}
	}
	return nil
}

func (b configBody) field(key string) *config.Field {
	for _, s := range b.Sections {
		for i := range s.Fields {
			if s.Fields[i].Key == key {
				return &s.Fields[i]
			}
		}
	}
	return nil
}

// TestConfigEndpointReturnsSchemaAndValues covers the read-only contract: the
// panel exposes general / watch / remote with each field's current value,
// default and effective tier.
func TestConfigEndpointReturnsSchemaAndValues(t *testing.T) {
	path := writePanelConfig(t)
	srv := panelWithConfig(t, path, nil)

	rec := get(t, srv, "/api/config")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	body := decode[configBody](t, rec)
	for _, name := range []string{"general", "watch", "remote", "delete", "report", "history", "notify", "ui", "control", "smtp"} {
		if body.section(name) == nil {
			t.Fatalf("section %q missing", name)
		}
	}
	if got := body.field("remote.host"); got == nil || got.Value != "example.com" {
		t.Fatalf("remote.host = %+v, want value example.com", got)
	}
	if got := body.field("remote.port"); got == nil || got.Value != "21" || got.Default != "0" {
		t.Fatalf("remote.port = %+v, want current 21 (ftp default) default 0", got)
	}
	// host_key_check / passive have no runtime effect and must be flagged.
	for _, key := range []string{"remote.host_key_check", "remote.passive"} {
		f := body.field(key)
		if f == nil || !f.NoOp() {
			t.Fatalf("%s = %+v, want tier no-op", key, f)
		}
	}
}

// TestConfigEndpointRendersDeliveryAndInterfaceSections covers the group-2
// tables end to end: every section renders with its fields, and each field
// carries the effective tier the spec assigns. It reads the panel exactly like a
// browser would, so a missing section or a drifted tier is a failure.
func TestConfigEndpointRendersDeliveryAndInterfaceSections(t *testing.T) {
	path := writePanelConfig(t)
	srv := panelWithConfig(t, path, nil)
	body := decode[configBody](t, get(t, srv, "/api/config"))

	// Every section the schema knows reaches the page with at least one field.
	for _, name := range []string{"delete", "report", "history", "notify", "ui", "control", "smtp"} {
		sec := body.section(name)
		if sec == nil {
			t.Fatalf("section %q missing", name)
		}
		if len(sec.Fields) == 0 {
			t.Fatalf("section %q rendered with no fields", name)
		}
	}

	cases := []struct {
		key   string
		tier  config.Tier
		value string
	}{
		{"delete.enabled", config.TierHot, "true"},
		{"delete.after_upload", config.TierHot, "5m0s"},
		{"report.delivery", config.TierDaemonRestart, "log"},
		{"report.batch_size", config.TierHot, "50"},
		{"history.retention_days", config.TierHot, "0"},
		{"notify.min_interval", config.TierAgentRestart, "5s"},
		{"notify.events", config.TierHot, "file, batch"},
		{"ui.enabled", config.TierAgentRestart, "true"},
		{"ui.listen", config.TierAgentRestart, "127.0.0.1:0"},
		{"ui.tray", config.TierAgentRestart, "true"},
		{"control.enabled", config.TierDaemonRestart, "true"},
		{"smtp.port", config.TierDaemonRestart, "587"},
		{"smtp.mode", config.TierDaemonRestart, "starttls"},
		{"smtp.subject_prefix", config.TierDaemonRestart, "[ftpup]"},
	}
	for _, tc := range cases {
		f := body.field(tc.key)
		if f == nil {
			t.Errorf("field %s missing", tc.key)
			continue
		}
		if f.Tier != tc.tier {
			t.Errorf("%s: tier = %q, want %q", tc.key, f.Tier, tc.tier)
		}
		if f.Value != tc.value {
			t.Errorf("%s: value = %q, want %q", tc.key, f.Value, tc.value)
		}
	}
}

// TestConfigEndpointSecretFieldsAreEditableVariableNames pins the secret-field
// contract: the *_password_env fields are ordinary daemon-restart items whose
// value is the variable name, marked secret so the page shows only the
// set/unset fact rather than a password.
func TestConfigEndpointSecretFieldsAreEditableVariableNames(t *testing.T) {
	path := writePanelConfig(t)
	srv := panelWithConfig(t, path, nil)
	body := decode[configBody](t, get(t, srv, "/api/config"))

	cases := map[string]string{
		"remote.password_env":       "FTPUP_TEST_PANEL_PASSWORD",
		"remote.key_passphrase_env": "FTPUP_SFTP_KEY_PASSPHRASE",
		"smtp.password_env":         "FTPUP_SMTP_PASSWORD",
	}
	for key, wantName := range cases {
		f := body.field(key)
		if f == nil {
			t.Errorf("field %s missing", key)
			continue
		}
		if !f.Secret {
			t.Errorf("%s: Secret = false, want true", key)
		}
		if f.Tier != config.TierDaemonRestart {
			t.Errorf("%s: tier = %q, want %q", key, f.Tier, config.TierDaemonRestart)
		}
		if f.Value != wantName {
			t.Errorf("%s: value = %q, want the variable name %q", key, f.Value, wantName)
		}
	}
}

// TestConfigEndpointNeverExposesSecrets proves a configured secret value never
// reaches the browser: even when the variable is set, only its presence is
// reported.
func TestConfigEndpointNeverExposesSecrets(t *testing.T) {
	path := writePanelConfig(t)
	const sentinel = "s3cr3t-do-not-leak"
	t.Setenv("FTPUP_TEST_PANEL_PASSWORD", sentinel)

	fake := &fakeControl{resp: control.Response{
		OK:      true,
		Message: "secrets",
		Data:    control.SecretStatus{Fields: map[string]bool{"remote.password_env": true, "remote.key_passphrase_env": false, "smtp.password_env": true}},
	}}
	srv := panelWithConfig(t, path, func(o *Options) { o.Control = fake })

	rec := get(t, srv, "/api/config")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), sentinel) {
		t.Fatal("response leaked the secret value")
	}
	body := decode[configBody](t, rec)
	if !body.Secrets.Available {
		t.Fatalf("secrets unavailable: %+v", body.Secrets)
	}
	if got := body.Secrets.Fields["remote.password_env"]; got != "set" {
		t.Fatalf("password_env status = %q, want set", got)
	}
	if got := body.Secrets.Fields["remote.key_passphrase_env"]; got != "unset" {
		t.Fatalf("key_passphrase_env status = %q, want unset", got)
	}
	if got := body.Secrets.Fields["smtp.password_env"]; got != "set" {
		t.Fatalf("smtp.password_env status = %q, want set", got)
	}
}

// TestConfigEndpointSecretStatusUnknownWithoutDaemon keeps a stopped daemon from
// turning the config page into an error: the page still renders, but the secret
// fact is reported as unknown.
func TestConfigEndpointSecretStatusUnknownWithoutDaemon(t *testing.T) {
	path := writePanelConfig(t)
	fake := &fakeControl{err: context.DeadlineExceeded}
	srv := panelWithConfig(t, path, func(o *Options) { o.Control = fake })

	rec := get(t, srv, "/api/config")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := decode[configBody](t, rec)
	if body.Secrets.Available {
		t.Fatal("secrets must report unavailable when the daemon is down")
	}
	if body.Secrets.Reason == "" {
		t.Fatal("unavailable secrets must carry a reason")
	}
	if body.section("remote") == nil {
		t.Fatal("config sections must still render without the daemon")
	}
}

// TestConfigEndpointSecretStatusUnavailableWithoutControlChannel covers
// control.enabled = false: the page renders and reports the reason.
func TestConfigEndpointSecretStatusUnavailableWithoutControlChannel(t *testing.T) {
	path := writePanelConfig(t)
	srv := panelWithConfig(t, path, nil)
	body := decode[configBody](t, get(t, srv, "/api/config"))
	if body.Secrets.Available || body.Secrets.Reason == "" {
		t.Fatalf("secrets = %+v, want unavailable with a reason", body.Secrets)
	}
}

func TestConfigEndpointRequiresToken(t *testing.T) {
	path := writePanelConfig(t)
	srv := panelWithConfig(t, path, nil)
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/config", "", "127.0.0.1", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// TestConfigEndpointRejectsForeignOrigin pins the same-origin requirement for the
// new endpoint: a request that carries an Origin from another site is refused even
// with a valid token.
func TestConfigEndpointRejectsForeignOrigin(t *testing.T) {
	path := writePanelConfig(t)
	srv := panelWithConfig(t, path, nil)
	rec := do(t, srv.Handler(), http.MethodGet, "http://127.0.0.1/api/config", testToken, "127.0.0.1", "http://evil.example.com")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestConfigEndpointMissingConfigPath(t *testing.T) {
	srv := panelWith(t, nil)
	rec := get(t, srv, "/api/config")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestConfigEndpointLoadFailureOnlyLogs(t *testing.T) {
	dir := testutil.TempDir(t)
	path := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(path, []byte("[remote]\nprotocol = \"gopher\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := panelWithConfig(t, path, nil)
	rec := get(t, srv, "/api/config")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
