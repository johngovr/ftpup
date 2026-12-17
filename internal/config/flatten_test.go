package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johngovr/ftpup/internal/testutil"
)

func TestFlattenHint(t *testing.T) {
	root := testutil.TempDir(t)
	sub := filepath.Join(root, "tsub1")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := Defaults()
	cfg.Remote.BasePath = "tobearch"
	cfg.Watch.Recursive = true

	// Default: preserve off + subdirectory scanned -> advisory hint.
	got := cfg.FlattenHint([]string{root})
	if !strings.Contains(got, "tsub1") || !strings.Contains(got, "preserve_relative_path=true") {
		t.Fatalf("hint = %q", got)
	}
	if !strings.Contains(got, "tobearch") {
		t.Fatalf("hint missing base path: %q", got)
	}

	// Mirroring on -> no hint.
	cfg.Remote.PreserveRelativePath = true
	if got := cfg.FlattenHint([]string{root}); got != "" {
		t.Fatalf("hint with preserve on = %q", got)
	}

	// Non-recursive scanning never descends -> no hint.
	cfg.Remote.PreserveRelativePath = false
	cfg.Watch.Recursive = false
	if got := cfg.FlattenHint([]string{root}); got != "" {
		t.Fatalf("hint with recursive off = %q", got)
	}

	// No subdirectories -> no hint.
	cfg.Watch.Recursive = true
	flat := testutil.TempDir(t)
	if got := cfg.FlattenHint([]string{flat}); got != "" {
		t.Fatalf("hint without subdir = %q", got)
	}

	// Hidden subdirectories are ignored by the scanner -> no hint.
	hidden := testutil.TempDir(t)
	if err := os.MkdirAll(filepath.Join(hidden, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := cfg.FlattenHint([]string{hidden}); got != "" {
		t.Fatalf("hint with hidden subdir = %q", got)
	}

	// The failed-dir subtree is excluded by the scanner too.
	failedRoot := testutil.TempDir(t)
	failed := filepath.Join(failedRoot, "ftpup-failed")
	if err := os.MkdirAll(failed, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg.Remote.FailedDir = failed
	if got := cfg.FlattenHint([]string{failedRoot}); got != "" {
		t.Fatalf("hint with only failed dir = %q", got)
	}
}
