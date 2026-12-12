package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/johngovr/ftpup/internal/testutil"
)

func writeRegularFile(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestResolveConfigPathExplicit(t *testing.T) {
	dir := testutil.TempDir(t)
	p := filepath.Join(dir, "custom.toml")
	writeRegularFile(t, p)

	got, source, err := resolveConfigPath(p,
		func() (string, error) { return "", nil },
		func() (string, error) { return "", nil })
	if err != nil {
		t.Fatalf("resolveConfigPath: %v", err)
	}
	if got != p {
		t.Fatalf("path = %s, want %s", got, p)
	}
	if source != SourceFlag {
		t.Fatalf("source = %s, want %s", source, SourceFlag)
	}
}

func TestResolveConfigPathExplicitMissing(t *testing.T) {
	_, _, err := resolveConfigPath(filepath.Join(testutil.TempDir(t), "missing.toml"),
		func() (string, error) { return "", nil },
		func() (string, error) { return "", nil })
	if err == nil {
		t.Fatal("expected an error for a missing explicit config")
	}
}

func TestResolveConfigPathExplicitIsDirectory(t *testing.T) {
	dir := testutil.TempDir(t)
	_, _, err := resolveConfigPath(dir,
		func() (string, error) { return "", nil },
		func() (string, error) { return "", nil })
	if err == nil {
		t.Fatal("expected an error when the explicit path is a directory")
	}
}

func TestResolveConfigPathDiscovery(t *testing.T) {
	cwd := testutil.TempDir(t)
	exeDir := testutil.TempDir(t)
	exe := filepath.Join(exeDir, "ftpup")

	cwdFn := func() (string, error) { return cwd, nil }
	exeFn := func() (string, error) { return exe, nil }

	// Only the executable directory has the file.
	writeRegularFile(t, filepath.Join(exeDir, DefaultConfigName))
	got, source, err := resolveConfigPath("", cwdFn, exeFn)
	if err != nil {
		t.Fatalf("exe discovery: %v", err)
	}
	if source != SourceExe || got != filepath.Join(exeDir, DefaultConfigName) {
		t.Fatalf("got %s via %s", got, source)
	}

	// The working directory wins when both exist.
	writeRegularFile(t, filepath.Join(cwd, DefaultConfigName))
	got, source, err = resolveConfigPath("", cwdFn, exeFn)
	if err != nil {
		t.Fatalf("cwd discovery: %v", err)
	}
	if source != SourceCWD || got != filepath.Join(cwd, DefaultConfigName) {
		t.Fatalf("got %s via %s", got, source)
	}
}

func TestResolveConfigPathDiscoveryDedupesSameDir(t *testing.T) {
	cwd := testutil.TempDir(t)
	writeRegularFile(t, filepath.Join(cwd, DefaultConfigName))

	got, source, err := resolveConfigPath("",
		func() (string, error) { return cwd, nil },
		func() (string, error) { return filepath.Join(cwd, "ftpup"), nil })
	if err != nil {
		t.Fatalf("resolveConfigPath: %v", err)
	}
	if source != SourceCWD || got != filepath.Join(cwd, DefaultConfigName) {
		t.Fatalf("got %s via %s", got, source)
	}
}

func TestResolveConfigPathNotFound(t *testing.T) {
	_, _, err := resolveConfigPath("",
		func() (string, error) { return testutil.TempDir(t), nil },
		func() (string, error) { return filepath.Join(testutil.TempDir(t), "ftpup"), nil })
	if err == nil {
		t.Fatal("expected an error when no default config exists")
	}
}

func TestResolveWatchRootsPrecedence(t *testing.T) {
	base := testutil.TempDir(t)
	d1 := mkdir(t, base, "dirs1")
	d2 := mkdir(t, base, "dirs2")
	fallback := mkdir(t, base, "fallback")
	missing := filepath.Join(base, "missing")
	notDir := filepath.Join(base, "notdir")
	writeRegularFile(t, notDir)

	t.Run("valid dirs win over dir", func(t *testing.T) {
		c := &Config{Watch: Watch{Dir: fallback, Dirs: []string{d1, d2}}}
		roots, issues, err := c.ResolveWatchRoots()
		if err != nil {
			t.Fatalf("ResolveWatchRoots: %v", err)
		}
		if len(issues) != 0 {
			t.Fatalf("issues = %v", issues)
		}
		if len(roots) != 2 || roots[0] != d1 || roots[1] != d2 {
			t.Fatalf("roots = %v", roots)
		}
	})

	t.Run("partial invalid dirs keep the valid subset", func(t *testing.T) {
		c := &Config{Watch: Watch{Dir: fallback, Dirs: []string{d1, "", missing, notDir, d2, d1}}}
		roots, issues, err := c.ResolveWatchRoots()
		if err != nil {
			t.Fatalf("ResolveWatchRoots: %v", err)
		}
		if len(roots) != 2 || roots[0] != d1 || roots[1] != d2 {
			t.Fatalf("roots = %v", roots)
		}
		// empty, missing, notdir, duplicate
		if len(issues) != 4 {
			t.Fatalf("issues = %v", issues)
		}
	})

	t.Run("all invalid dirs fall back to dir", func(t *testing.T) {
		c := &Config{Watch: Watch{Dir: fallback, Dirs: []string{"", missing, notDir}}}
		roots, issues, err := c.ResolveWatchRoots()
		if err != nil {
			t.Fatalf("ResolveWatchRoots: %v", err)
		}
		if len(roots) != 1 || roots[0] != fallback {
			t.Fatalf("roots = %v", roots)
		}
		if len(issues) != 3 {
			t.Fatalf("issues = %v", issues)
		}
	})

	t.Run("no valid root errors", func(t *testing.T) {
		c := &Config{Watch: Watch{Dir: missing, Dirs: []string{missing, notDir}}}
		roots, _, err := c.ResolveWatchRoots()
		if err == nil {
			t.Fatalf("expected an error, got roots %v", roots)
		}
	})
}

func TestApplyWatchRootsRecomputesFailedDir(t *testing.T) {
	base := testutil.TempDir(t)
	root := mkdir(t, base, "inbox")

	c := &Config{Watch: Watch{Dir: filepath.Join(base, "other")}}
	c.ApplyWatchRoots([]string{root})
	if len(c.Watch.Dirs) != 1 || c.Watch.Dirs[0] != root {
		t.Fatalf("dirs = %v", c.Watch.Dirs)
	}
	if c.Watch.Dir != root {
		t.Fatalf("dir = %s", c.Watch.Dir)
	}
	want := filepath.Join(base, "ftpup-failed")
	if c.Remote.FailedDir != want {
		t.Fatalf("failed dir = %s, want %s", c.Remote.FailedDir, want)
	}

	explicit := &Config{Remote: Remote{FailedDir: "/custom/failed"}, failedDirExplicit: true}
	explicit.ApplyWatchRoots([]string{root})
	if explicit.Remote.FailedDir != "/custom/failed" {
		t.Fatalf("explicit failed dir overwritten: %s", explicit.Remote.FailedDir)
	}
}

func mkdir(t *testing.T, base, name string) string {
	t.Helper()
	p := filepath.Join(base, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}
