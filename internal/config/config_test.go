package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/testutil"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	dir := testutil.TempDir(t)
	p := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func inject(body, anchor, extra string) string {
	return strings.Replace(body, anchor, anchor+"\n"+extra, 1)
}

const minimal = `
[watch]
dir = "%WATCH%"

[remote]
host = "example.com"
user = "backup"

[smtp]
host = "mail.example.com"
to = ["ops@example.com"]
`

func TestLoadDefaultsAndPaths(t *testing.T) {
	watch := testutil.TempDir(t)
	body := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(watch))
	body += `
`
	p := writeConfig(t, body)
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Remote.Protocol != "ftp" || cfg.Remote.Port != 21 {
		t.Fatalf("protocol/port = %s/%d", cfg.Remote.Protocol, cfg.Remote.Port)
	}
	if cfg.Watch.Stability() != 15*time.Second {
		t.Fatalf("stability = %v", cfg.Watch.Stability())
	}
	if cfg.Delete.AfterUpload.D() != 5*time.Minute {
		t.Fatalf("after_upload = %v", cfg.Delete.AfterUpload.D())
	}
	if !cfg.Delete.Enabled {
		t.Fatal("delete.enabled defaults to true")
	}
	if len(cfg.Remote.RetryBackoffDurations) != 3 || cfg.Remote.RetryBackoffDurations[2] != 2*time.Minute {
		t.Fatalf("backoff = %v", cfg.Remote.RetryBackoffDurations)
	}
	if cfg.General.LogFile != filepath.Join(filepath.Dir(p), "logs", "ftpup.log") {
		t.Fatalf("log file not resolved: %s", cfg.General.LogFile)
	}
	if cfg.General.StateDB != filepath.Join(filepath.Dir(p), "ftpup.state.db") {
		t.Fatalf("state db not resolved: %s", cfg.General.StateDB)
	}
	if cfg.Report.Delivery != "log" {
		t.Fatalf("report delivery = %q, want log", cfg.Report.Delivery)
	}
	wantFailed := filepath.Join(filepath.Dir(watch), "ftpup-failed")
	if cfg.Remote.FailedDir != wantFailed {
		t.Fatalf("failed dir = %s, want %s", cfg.Remote.FailedDir, wantFailed)
	}
}

func TestReportDelivery(t *testing.T) {
	watch := filepath.ToSlash(testutil.TempDir(t))
	base := strings.ReplaceAll(`[watch]
dir = "%WATCH%"

[remote]
host = "example.com"
user = "backup"
`, "%WATCH%", watch)

	t.Run("log default needs no smtp", func(t *testing.T) {
		cfg, err := Load(writeConfig(t, base))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Report.Delivery != "log" {
			t.Fatalf("delivery = %q", cfg.Report.Delivery)
		}
	})

	t.Run("log explicit needs no smtp", func(t *testing.T) {
		body := base + "\n[report]\ndelivery = \"log\"\n"
		if _, err := Load(writeConfig(t, body)); err != nil {
			t.Fatalf("Load: %v", err)
		}
	})

	t.Run("email requires smtp", func(t *testing.T) {
		body := base + "\n[report]\ndelivery = \"email\"\n"
		_, err := Load(writeConfig(t, body))
		if err == nil || !strings.Contains(err.Error(), "smtp.host is required") {
			t.Fatalf("want smtp.host error, got %v", err)
		}
	})

	t.Run("bad delivery", func(t *testing.T) {
		body := base + "\n[report]\ndelivery = \"post\"\n"
		_, err := Load(writeConfig(t, body))
		if err == nil || !strings.Contains(err.Error(), "report.delivery") {
			t.Fatalf("want report.delivery error, got %v", err)
		}
	})
}

func TestLoadUnknownField(t *testing.T) {
	body := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	body = strings.Replace(body, `user = "backup"`, "user = \"backup\"\nbogus = 1", 1)
	p := writeConfig(t, body)
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), "unknown config field") {
		t.Fatalf("expected unknown field error, got %v", err)
	}
}

func TestOpportunisticTLSOption(t *testing.T) {
	body := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	body = inject(body, `host = "example.com"`, "protocol = \"ftp\"\ntls = \"explicit-if-available\"")
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Remote.OpportunisticTLS() || !cfg.Remote.UsesTLS() || cfg.Remote.RequiresTLS() {
		t.Fatalf("unexpected TLS flags: %+v", cfg.Remote)
	}
	if cfg.RemoteURL() != "ftp+tls-if-available://backup@example.com:21/" {
		t.Fatalf("remote url = %s", cfg.RemoteURL())
	}
}

func TestLoadValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing watch", strings.ReplaceAll(minimal, `dir = "%WATCH%"`, ""), "watch.dir"},
		{"bad protocol", inject(minimal, `host = "example.com"`, `protocol = "gopher"`), "remote.protocol"},
		{"bad retries", inject(minimal, `host = "example.com"`, `retries = 5`), "retry_backoff"},
		{"opportunistic tls on ftps", inject(minimal, `host = "example.com"`, "protocol = \"ftps\"\ntls = \"explicit-if-available\""), "explicit-if-available"},
		{"bad log level", strings.ReplaceAll(minimal, "%WATCH%", "x") + "\n[general]\nlog_level = \"trace\"\n", "log_level"},
		{"bad retention", strings.ReplaceAll(minimal, "%WATCH%", "x") + "\n[history]\nretention_days = -1\n", "history.retention_days"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestResolveSecrets(t *testing.T) {
	body := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FTPUP_FTP_PASSWORD", "")
	_, err = cfg.ResolveSecrets()
	if err == nil || !strings.Contains(err.Error(), "FTPUP_FTP_PASSWORD") {
		t.Fatalf("expected missing FTP password error, got %v", err)
	}

	t.Setenv("FTPUP_FTP_PASSWORD", "secret")
	secrets, err := cfg.ResolveSecrets()
	if err != nil {
		t.Fatal(err)
	}
	if secrets.FTPPassword.Reveal() != "secret" {
		t.Fatalf("password = %q", secrets.FTPPassword.Reveal())
	}
	if got := fmt.Sprintf("%v", secrets); strings.Contains(got, "secret") {
		t.Fatalf("secrets leaked when formatted: %v", got)
	}
	for _, s := range []string{"%s", "%q", "%+v", "%#v"} {
		if got := fmt.Sprintf(s, secrets.FTPPassword); strings.Contains(got, "secret") {
			t.Fatalf("secret leaked via verb %s: %s", s, got)
		}
	}
	if cfg.RemoteURL() != "ftp://backup@example.com:21/" {
		t.Fatalf("remote url = %s", cfg.RemoteURL())
	}
}

func TestWatchMultipleDirs(t *testing.T) {
	d1 := testutil.TempDir(t)
	d2 := testutil.TempDir(t)
	body := `
[watch]
dirs = ["` + filepath.ToSlash(d1) + `", "` + filepath.ToSlash(d2) + `"]

[remote]
host = "example.com"
user = "backup"
`
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	roots := cfg.Watch.Roots()
	if len(roots) != 2 {
		t.Fatalf("roots = %v", roots)
	}
	if roots[0] != filepath.Clean(d1) || roots[1] != filepath.Clean(d2) {
		t.Fatalf("roots = %v, want [%s %s]", roots, d1, d2)
	}
	// The single-root shorthand still resolves to a one-element list.
	if got := cfg.Watch.Dirs; len(got) != 2 {
		t.Fatalf("normalized dirs = %v", got)
	}
}

func TestWatchDirAndDirsCoexist(t *testing.T) {
	d1 := testutil.TempDir(t)
	d2 := testutil.TempDir(t)
	body := `
[watch]
dir = "` + filepath.ToSlash(d2) + `"
dirs = ["` + filepath.ToSlash(d1) + `"]

[remote]
host = "example.com"
user = "backup"
`
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// dirs and dir are both preserved for runtime resolution instead of being
	// rejected as mutually exclusive.
	if len(cfg.Watch.Dirs) != 1 || cfg.Watch.Dirs[0] != filepath.Clean(d1) {
		t.Fatalf("dirs = %v", cfg.Watch.Dirs)
	}
	if cfg.Watch.Dir != filepath.Clean(d2) {
		t.Fatalf("dir = %s", cfg.Watch.Dir)
	}
}

func TestWatchIncludeExtensionsNormalized(t *testing.T) {
	body := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	body = strings.Replace(body, `dir =`, `include_extensions = ["CSV", ".XML", "csv"]
dir =`, 1)
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := cfg.Watch.IncludeExtensions
	want := []string{".csv", ".xml"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("include_extensions = %v, want %v", got, want)
	}
}

func TestWatchAndRemoteValidationErrors(t *testing.T) {
	base := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	cases := []struct {
		name string
		body string
		want string
	}{
		{"negative min age", strings.Replace(base, "dir =", "min_age_seconds = -1\ndir =", 1), "min_age_seconds"},
		{"bad extension", strings.Replace(base, "dir =", `include_extensions = ["."]`+"\ndir =", 1), "include_extensions"},
		{"negative verify retries", inject(base, `host = "example.com"`, "verify_retries = -1"), "verify_retries"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestExampleConfigLoads(t *testing.T) {
	example := filepath.Join(testutil.ProjectRoot(t), "ftpup.toml.example")
	cfg, err := Load(example)
	if err != nil {
		t.Fatalf("example config: %v", err)
	}
	if len(cfg.Watch.Roots()) != 1 {
		t.Fatalf("example roots = %v", cfg.Watch.Roots())
	}
	if cfg.Remote.Port != 21 {
		t.Fatalf("example remote port = %d", cfg.Remote.Port)
	}
}

func TestNotifyConfig(t *testing.T) {
	watch := testutil.TempDir(t)
	base := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(watch))

	cfg, err := Load(writeConfig(t, base))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Notify.Enabled {
		t.Fatal("notify.enabled defaults to true")
	}
	if len(cfg.Notify.Events) != 2 || cfg.Notify.Events[0] != "file" || cfg.Notify.Events[1] != "batch" {
		t.Fatalf("notify.events defaults = %v", cfg.Notify.Events)
	}
	if cfg.Notify.IncludeSkipped {
		t.Fatal("notify.include_skipped defaults to false")
	}
	if cfg.Notify.MinInterval.D() != 5*time.Second {
		t.Fatalf("notify.min_interval default = %v", cfg.Notify.MinInterval.D())
	}
	if !cfg.Notify.WantsEvent("file") || !cfg.Notify.WantsEvent("batch") || cfg.Notify.WantsEvent("other") {
		t.Fatalf("WantsEvent mismatch for defaults")
	}

	body := base + "\n[notify]\nevents = [\"Batch\", \"file\", \"file\", \"\"]\ninclude_skipped = true\nmin_interval = \"2s\"\n"
	cfg, err = Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load notify overrides: %v", err)
	}
	if len(cfg.Notify.Events) != 2 || cfg.Notify.Events[0] != "batch" || cfg.Notify.Events[1] != "file" {
		t.Fatalf("normalized events = %v", cfg.Notify.Events)
	}
	if !cfg.Notify.IncludeSkipped || cfg.Notify.MinInterval.D() != 2*time.Second {
		t.Fatalf("notify settings = %+v", cfg.Notify)
	}

	cfg, err = Load(writeConfig(t, base+"\n[notify]\nenabled = false\n"))
	if err != nil {
		t.Fatalf("Load disabled: %v", err)
	}
	if cfg.Notify.WantsEvent("file") || cfg.Notify.WantsEvent("batch") {
		t.Fatal("disabled notify must not want events")
	}

	if _, err := Load(writeConfig(t, base+"\n[notify]\nevents = [\"other\"]\n")); err == nil {
		t.Fatal("expected invalid notify.events error")
	}
	if _, err := Load(writeConfig(t, base+"\n[notify]\nmin_interval = \"0s\"\n")); err == nil {
		t.Fatal("expected invalid notify.min_interval error")
	}
}

func TestUIConfigDefaults(t *testing.T) {
	base := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	cfg, err := Load(writeConfig(t, base))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.UI.Enabled {
		t.Fatal("ui.enabled defaults to true")
	}
	if cfg.UI.Listen != DefaultUIListen {
		t.Fatalf("ui.listen default = %q, want %q", cfg.UI.Listen, DefaultUIListen)
	}
	if !cfg.UI.OpenBrowser {
		t.Fatal("ui.open_browser defaults to true")
	}
	if !cfg.UI.Tray {
		t.Fatal("ui.tray defaults to true")
	}
}

func TestUIConfigOverrides(t *testing.T) {
	base := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	body := base + "\n[ui]\nenabled = false\nlisten = \" 127.0.0.1:8080 \"\nopen_browser = false\ntray = false\n"
	cfg, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.UI.Enabled {
		t.Fatal("ui.enabled override not applied")
	}
	if cfg.UI.Listen != "127.0.0.1:8080" {
		t.Fatalf("ui.listen = %q", cfg.UI.Listen)
	}
	if cfg.UI.OpenBrowser || cfg.UI.Tray {
		t.Fatalf("ui overrides not applied: %+v", cfg.UI)
	}
}

func TestControlConfigDefaultsAndOverrides(t *testing.T) {
	base := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))

	cfg, err := Load(writeConfig(t, base))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.Control.Enabled {
		t.Fatal("control.enabled defaults to true")
	}

	off := base + "\n[control]\nenabled = false\n"
	cfg, err = Load(writeConfig(t, off))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Control.Enabled {
		t.Fatal("control.enabled override not applied")
	}

	if _, err := Load(writeConfig(t, base+"\n[control]\nbogus = 1\n")); err == nil ||
		!strings.Contains(err.Error(), "unknown config field") {
		t.Fatalf("unknown control field must be rejected, got %v", err)
	}
}

// TestLoopbackListenHelpers pins the shared loopback vocabulary: the panel and
// the config loader must agree on what counts as a loopback bind address.
func TestLoopbackListenHelpers(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "127.5.6.7", "::1"} {
		if !IsLoopbackHost(host) {
			t.Errorf("IsLoopbackHost(%q) = false, want true", host)
		}
	}
	for _, host := range []string{"", "0.0.0.0", "192.168.1.1", "example.com", "::"} {
		if IsLoopbackHost(host) {
			t.Errorf("IsLoopbackHost(%q) = true, want false", host)
		}
	}
	if err := ValidateLoopbackListen("127.0.0.1:0"); err != nil {
		t.Errorf("ValidateLoopbackListen(loopback) = %v, want nil", err)
	}
	if err := ValidateLoopbackListen("0.0.0.0:0"); err == nil {
		t.Error("ValidateLoopbackListen(non-loopback) = nil, want error")
	}
	if err := ValidateLoopbackListen("nope"); err == nil {
		t.Error("ValidateLoopbackListen(malformed) = nil, want error")
	}
}

func TestUIConfigValidationErrors(t *testing.T) {
	base := strings.ReplaceAll(minimal, "%WATCH%", filepath.ToSlash(testutil.TempDir(t)))
	cases := []struct {
		name string
		body string
		want string
	}{
		{"unknown field", base + "\n[ui]\nbogus = 1\n", "unknown config field"},
		{"non-loopback listen", base + "\n[ui]\nlisten = \"0.0.0.0:0\"\n", "ui.listen"},
		{"malformed listen", base + "\n[ui]\nlisten = \"nope\"\n", "ui.listen"},
		{"empty host listen", base + "\n[ui]\nlisten = \":8080\"\n", "ui.listen"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tc.body))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}
