package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/johngovr/ftpup/internal/testutil"
)

func writeValidateConfig(t *testing.T, dir, watch string) string {
	t.Helper()
	body := `[watch]
dir = "` + filepath.ToSlash(watch) + `"

[remote]
host = "example.com"
user = "backup"
`
	p := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestValidateCommandOK(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(watch, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeValidateConfig(t, dir, watch)

	if code := realMain([]string{"validate", "-config", cfgPath}); code != exitOK {
		t.Fatalf("validate exit = %d, want %d", code, exitOK)
	}
}

func TestValidateCommandMissingConfig(t *testing.T) {
	dir := testutil.TempDir(t)
	missing := filepath.Join(dir, "missing.toml")
	if code := realMain([]string{"validate", "-config", missing}); code != exitConfig {
		t.Fatalf("validate exit = %d, want %d", code, exitConfig)
	}
}

func TestValidateCommandNoValidRoot(t *testing.T) {
	dir := testutil.TempDir(t)
	cfgPath := writeValidateConfig(t, dir, filepath.Join(dir, "does-not-exist"))
	if code := realMain([]string{"validate", "-config", cfgPath}); code != exitConfig {
		t.Fatalf("validate exit = %d, want %d", code, exitConfig)
	}
}

func TestValidateCommandEnv(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(watch, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeValidateConfig(t, dir, watch)

	t.Setenv("FTPUP_FTP_PASSWORD", "")
	if code := realMain([]string{"validate", "-config", cfgPath, "-env"}); code != exitEnv {
		t.Fatalf("validate -env exit = %d, want %d", code, exitEnv)
	}

	t.Setenv("FTPUP_FTP_PASSWORD", "secret")
	if code := realMain([]string{"validate", "-config", cfgPath, "-env"}); code != exitOK {
		t.Fatalf("validate -env exit = %d, want %d", code, exitOK)
	}
}

func TestValidateDiscoversDefaultConfig(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(watch, 0o755); err != nil {
		t.Fatal(err)
	}
	writeValidateConfig(t, dir, watch)

	t.Chdir(dir)
	if code := realMain([]string{"validate"}); code != exitOK {
		t.Fatalf("validate exit = %d, want %d", code, exitOK)
	}
}
