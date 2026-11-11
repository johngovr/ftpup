// Package testutil provides test helpers that keep all generated files inside
// the project directory.
package testutil

import (
	"os"
	"path/filepath"
	"testing"
)

// ProjectRoot walks up from the current working directory until it finds go.mod.
func ProjectRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate project root from %s", dir)
		}
		dir = parent
	}
}

// TempDir creates a temporary directory under <project>/.tmp so tests never
// write outside the repository. It is removed when the test finishes.
func TempDir(t *testing.T) string {
	t.Helper()
	base := filepath.Join(ProjectRoot(t), ".tmp")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatalf("create .tmp: %v", err)
	}
	dir, err := os.MkdirTemp(base, "test-")
	if err != nil {
		t.Fatalf("create temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
