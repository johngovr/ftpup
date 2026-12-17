package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RootIssue describes a configured watch root that was ignored.
type RootIssue struct {
	Value  string
	Reason string
}

// ResolveWatchRoots returns the watch directories that exist and are
// directories. watch.dirs wins over watch.dir: invalid entries are reported and
// skipped, and watch.dir is only used when watch.dirs yields no valid entry.
// Empty and duplicate entries never reach this point when the config came from
// Load (normalize drops them); the checks remain for hand-built configs.
//
// This performs filesystem checks, so it is meant for startup and the validate
// command; Load deliberately stays syntactic and portable.
func (c *Config) ResolveWatchRoots() ([]string, []RootIssue, error) {
	var issues []RootIssue
	var valid []string
	seen := make(map[string]bool)

	for _, raw := range c.Watch.Dirs {
		value := strings.TrimSpace(raw)
		if value == "" {
			issues = append(issues, RootIssue{Value: raw, Reason: "empty"})
			continue
		}
		abs, err := filepath.Abs(value)
		if err != nil {
			issues = append(issues, RootIssue{Value: raw, Reason: err.Error()})
			continue
		}
		key := rootKey(abs)
		if seen[key] {
			issues = append(issues, RootIssue{Value: raw, Reason: "duplicate"})
			continue
		}
		seen[key] = true
		if reason := checkRoot(abs); reason != "" {
			issues = append(issues, RootIssue{Value: raw, Reason: reason})
			continue
		}
		valid = append(valid, abs)
	}
	if len(valid) > 0 {
		return valid, issues, nil
	}

	if raw := strings.TrimSpace(c.Watch.Dir); raw != "" {
		if abs, err := filepath.Abs(raw); err != nil {
			issues = append(issues, RootIssue{Value: raw, Reason: err.Error()})
		} else if reason := checkRoot(abs); reason == "" {
			return []string{abs}, issues, nil
		} else {
			issues = append(issues, RootIssue{Value: raw, Reason: reason})
		}
	}

	return nil, issues, fmt.Errorf("no valid watch directory: at least one of watch.dirs or watch.dir must exist and be a directory")
}

// ApplyWatchRoots records the resolved roots on the config. When failed_dir was
// not configured explicitly, it is re-derived from the first valid root so a
// fallback from watch.dirs to watch.dir still points at the right sibling.
func (c *Config) ApplyWatchRoots(roots []string) {
	c.Watch.Dirs = append([]string(nil), roots...)
	if len(roots) == 0 {
		return
	}
	c.Watch.Dir = roots[0]
	if !c.failedDirExplicit {
		c.Remote.FailedDir = filepath.Join(filepath.Dir(roots[0]), "ftpup-failed")
	}
}

func checkRoot(abs string) string {
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return "does not exist"
		}
		return err.Error()
	}
	if !fi.IsDir() {
		return "not a directory"
	}
	return ""
}

func rootKey(abs string) string {
	if filepath.Separator == '\\' {
		return strings.ToLower(abs)
	}
	return abs
}

// FlattenHint reports a configuration that drops local subdirectories on
// upload: preserve_relative_path is off while recursive scanning descends into
// at least one subdirectory, so those files land next to base_path by name
// alone. It returns "" when the hint does not apply. The layout is opt-in, so
// this is advisory only.
func (c *Config) FlattenHint(roots []string) string {
	if c.Remote.PreserveRelativePath || !c.Watch.Recursive {
		return ""
	}
	for _, root := range roots {
		sub, ok := firstSubdir(root, c.Remote.FailedDir)
		if !ok {
			continue
		}
		return fmt.Sprintf(
			"remote.preserve_relative_path=false: files under %s will be uploaded to %s/<file> without their subdirectory; set remote.preserve_relative_path=true to keep the local layout",
			sub, strings.TrimRight(c.Remote.BasePath, "/"))
	}
	return ""
}

// firstSubdir returns the first subdirectory of root the scanner would descend
// into; hidden directories and the failed-dir subtree are skipped because the
// scanner ignores them too.
func firstSubdir(root, failedDir string) (string, bool) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", false
	}
	failedAbs, failedErr := filepath.Abs(failedDir)
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		full := filepath.Join(root, e.Name())
		if failedErr == nil && sameDir(failedAbs, full) {
			continue
		}
		return full, true
	}
	return "", false
}

func sameDir(a, b string) bool {
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}
