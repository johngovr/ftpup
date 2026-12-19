package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/testutil"
	"github.com/johngovr/ftpup/internal/uploader"
)

// writeReloadConfig writes a minimal but valid ftpup.toml rooted at dir, so a
// test can edit individual fields on disk and drive a reload.
func writeReloadConfig(t *testing.T, path, dir, basePath string, concurrency, batchSize int, deleteEnabled bool) {
	t.Helper()
	body := fmt.Sprintf(`[general]
state_db = %q
log_file = %q

[watch]
dir = %q
stability_seconds = 1
scan_interval_seconds = 1

[remote]
host = "example.com"
user = "backup"
base_path = %q
retries = 1
retry_backoff = ["0s"]
concurrency = %d

[delete]
enabled = %t

[report]
batch_size = %d

[ui]
listen = "127.0.0.1:7000"

[notify]
min_interval = "10s"
`,
		filepath.Join(dir, "ftpup.state.db"),
		filepath.Join(dir, "ftpup.log"),
		filepath.Join(dir, "inbox"),
		basePath, concurrency, deleteEnabled, batchSize)
	if err := os.MkdirAll(filepath.Join(dir, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// loadRunConfig loads a config file the way cmd/ftpup run does: it resolves the
// valid watch roots and re-derives failed_dir, so the in-memory config matches
// what a real daemon starts with.
func loadRunConfig(t *testing.T, path string) *config.Config {
	t.Helper()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load run config: %v", err)
	}
	roots, _, err := cfg.ResolveWatchRoots()
	if err != nil {
		t.Fatalf("resolve watch roots: %v", err)
	}
	cfg.ApplyWatchRoots(roots)
	return cfg
}

func containsKey(keys []string, want string) bool {
	for _, k := range keys {
		if k == want {
			return true
		}
	}
	return false
}

// TestReloadAppliesHotChangesAndReportsRestartRequired locks the external
// contract of a config reload: hot fields change observable behavior, a
// daemon-restart field is reported for a restart rather than applied, and agent
// or no-op fields are neither (the daemon does not drive them).
func TestReloadAppliesHotChangesAndReportsRestartRequired(t *testing.T) {
	dir := testutil.TempDir(t)
	cfgPath := filepath.Join(dir, "ftpup.toml")
	writeReloadConfig(t, cfgPath, dir, "/upload", 1, 50, false)

	cfg := loadRunConfig(t, cfgPath)
	fs := uploader.NewFakeFS()
	a, _, _ := newTestApp(t, cfg, fs)
	a.SetConfigPath(cfgPath)

	local := filepath.Join(dir, "inbox", "a.txt")
	writeFile(t, local, "hello")
	if got := a.remotePath(local); got != "/upload/a.txt" {
		t.Fatalf("remote path before reload = %s, want /upload/a.txt", got)
	}

	// Edit two hot fields, one daemon-restart field and two agent fields.
	writeReloadConfig(t, cfgPath, dir, "/archive", 2, 100, true)

	res, err := a.Reload()
	if err != nil {
		t.Fatalf("Reload: %v", err)
	}
	for _, key := range []string{"remote.base_path", "delete.enabled", "report.batch_size"} {
		if !containsKey(res.Applied, key) {
			t.Errorf("applied = %v, want %s", res.Applied, key)
		}
	}
	if !containsKey(res.RestartRequired, "remote.concurrency") {
		t.Errorf("restart_required = %v, want remote.concurrency", res.RestartRequired)
	}
	if containsKey(res.Applied, "remote.concurrency") {
		t.Errorf("remote.concurrency is daemon-restart, but was applied: %v", res.Applied)
	}
	// Agent and no-op fields are not the daemon's to apply or restart.
	for _, key := range []string{"ui.listen", "notify.min_interval"} {
		if containsKey(res.Applied, key) || containsKey(res.RestartRequired, key) {
			t.Errorf("%s must not appear in a daemon reload result", key)
		}
	}

	// The replaced config drives the next upload under the new base path.
	target, _ := fs.Factory()()
	r := a.process(context.Background(), target, local)
	if r.item.RemotePath != "/archive/a.txt" {
		t.Fatalf("remote path after reload = %s, want /archive/a.txt", r.item.RemotePath)
	}
	if _, ok := fs.Get("/archive/a.txt"); !ok {
		t.Fatalf("uploaded files = %v, want /archive/a.txt", fs.Files)
	}
	if !a.config().Delete.Enabled || a.config().Report.BatchSize != 100 {
		t.Fatalf("in-memory config not replaced: delete=%t batch=%d",
			a.config().Delete.Enabled, a.config().Report.BatchSize)
	}
}

// TestReloadFailureKeepsConfig proves a read or validation failure is reported
// as an error and leaves the running config exactly as it was.
func TestReloadFailureKeepsConfig(t *testing.T) {
	dir := testutil.TempDir(t)
	cfgPath := filepath.Join(dir, "ftpup.toml")
	writeReloadConfig(t, cfgPath, dir, "/upload", 1, 50, false)

	cfg := loadRunConfig(t, cfgPath)
	a, _, _ := newTestApp(t, cfg, uploader.NewFakeFS())
	a.SetConfigPath(cfgPath)
	local := filepath.Join(dir, "inbox", "a.txt")
	writeFile(t, local, "hello")
	before := a.remotePath(local)

	// A syntactically valid file with an unknown field fails validation.
	if err := os.WriteFile(cfgPath, []byte("[remote]\nbogus = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := a.Reload()
	if err == nil {
		t.Fatal("Reload accepted an invalid config")
	}
	if len(res.Applied) != 0 || len(res.RestartRequired) != 0 {
		t.Fatalf("failed reload reported changes: %+v", res)
	}
	if got := a.remotePath(local); got != before {
		t.Fatalf("config changed on a failed reload: %s -> %s", before, got)
	}
	if a.config().Remote.BasePath != "/upload" {
		t.Fatalf("in-memory base_path = %s, want /upload", a.config().Remote.BasePath)
	}

	// A missing file is also a failure that leaves the config untouched.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Reload(); err == nil {
		t.Fatal("Reload accepted a missing config file")
	}
	if got := a.remotePath(local); got != before {
		t.Fatalf("config changed on a failed reload: %s -> %s", before, got)
	}
}

// TestReloadWithoutConfigPathFails keeps a reload from silently doing nothing
// when the daemon never recorded where its config lives.
func TestReloadWithoutConfigPathFails(t *testing.T) {
	dir := testutil.TempDir(t)
	cfg := testConfig(t, filepath.Join(dir, "inbox"), filepath.Join(dir, "failed"))
	a, _, _ := newTestApp(t, cfg, uploader.NewFakeFS())

	if _, err := a.Reload(); err == nil {
		t.Fatal("Reload without a config path must fail")
	}
}
