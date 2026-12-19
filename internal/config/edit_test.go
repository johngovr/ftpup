package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johngovr/ftpup/internal/testutil"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// validEditable returns a comment-rich but loadable config and the watch root
// it points at, so point edits can be exercised against real comments.
func validEditable(t *testing.T) (string, string) {
	t.Helper()
	root := testutil.TempDir(t)
	body := "# 顶层说明：请勿删除注释\n" +
		"[watch]\n" +
		"dir       = \"" + filepath.ToSlash(root) + "\"   # 监控目录\n" +
		"recursive = true                                # 递归子目录\n" +
		"\n" +
		"[remote]\n" +
		"host      = \"old.example.com\"  # 远端主机\n" +
		"user      = \"backup\"\n" +
		"base_path = \"/upload\"  # 基路径\n"
	return writeConfig(t, body), root
}

// TestApplyEditsPreservesComments is the core comment-preserving contract: only
// the changed values move, every comment and untouched line stays byte-identical.
func TestApplyEditsPreservesComments(t *testing.T) {
	path, _ := validEditable(t)
	before := readFile(t, path)

	if err := ApplyEdits(path, map[string]string{
		"remote.host":     "new.example.com",
		"watch.recursive": "false",
	}); err != nil {
		t.Fatalf("ApplyEdits: %v", err)
	}

	got := readFile(t, path)
	for _, want := range []string{
		"# 顶层说明：请勿删除注释",
		"# 监控目录",
		"# 递归子目录",
		"# 远端主机",
		"# 基路径",
		`host      = "new.example.com"  # 远端主机`,
		"recursive = false                                # 递归子目录",
		`base_path = "/upload"  # 基路径`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("edited file missing %q\n---\n%s", want, got)
		}
	}
	if strings.Contains(got, "old.example.com") {
		t.Error("old value was not replaced")
	}
	// Exactly the two edited lines change; the file keeps its line count.
	if strings.Count(before, "\n") != strings.Count(got, "\n") {
		t.Errorf("line count changed: before %d after %d", strings.Count(before, "\n"), strings.Count(got, "\n"))
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("edited config must load: %v", err)
	}
	if cfg.Remote.Host != "new.example.com" || cfg.Watch.Recursive {
		t.Fatalf("edited values not applied: host=%q recursive=%v", cfg.Remote.Host, cfg.Watch.Recursive)
	}
}

// TestApplyEditsAppendsMissingKeyAndSection covers the two structural cases:
// a key that only exists commented out must gain an active line, and a section
// that does not exist at all must be created.
func TestApplyEditsAppendsMissingKeyAndSection(t *testing.T) {
	root := testutil.TempDir(t)
	body := "[watch]\n" +
		"dir = \"" + filepath.ToSlash(root) + "\"\n" +
		"# dirs = [\"/old\"] # 注释掉的旧值\n" +
		"\n" +
		"[remote]\n" +
		"host = \"h\"\n" +
		"user = \"u\"\n" +
		"base_path = \"/\"\n"
	path := writeConfig(t, body)

	if err := ApplyEdits(path, map[string]string{
		"watch.dirs":      root + ", " + filepath.Join(root, "two"),
		"smtp.host":       "mail.example.com",
		"smtp.to":         "ops@example.com",
		"report.delivery": "email",
	}); err != nil {
		t.Fatalf("ApplyEdits: %v", err)
	}

	got := readFile(t, path)
	if !strings.Contains(got, "# dirs = [\"/old\"] # 注释掉的旧值") {
		t.Errorf("commented original must survive:\n%s", got)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("edited config must load: %v", err)
	}
	if len(cfg.Watch.Dirs) != 2 || cfg.Watch.Dirs[0] != root {
		t.Fatalf("watch.dirs not appended: %v", cfg.Watch.Dirs)
	}
	if cfg.SMTP.Host != "mail.example.com" || len(cfg.SMTP.To) != 1 {
		t.Fatalf("smtp section not created: %+v", cfg.SMTP)
	}
	if cfg.Report.Delivery != "email" {
		t.Fatalf("report.delivery = %q", cfg.Report.Delivery)
	}
}

// TestApplyEditsValidationFailureKeepsFile proves a rejected edit is atomic:
// the original bytes survive a syntax/range/enum failure.
func TestApplyEditsValidationFailureKeepsFile(t *testing.T) {
	cases := []struct {
		name  string
		edits map[string]string
	}{
		{"bad enum", map[string]string{"remote.protocol": "gopher"}},
		{"bad int", map[string]string{"remote.port": "not-a-number"}},
		{"range", map[string]string{"remote.concurrency": "0"}},
		{"required", map[string]string{"remote.host": ""}},
		{"unknown key", map[string]string{"remote.bogus": "x"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path, _ := validEditable(t)
			before := readFile(t, path)
			err := ApplyEdits(path, tc.edits)
			if err == nil {
				t.Fatalf("ApplyEdits accepted %v", tc.edits)
			}
			if !IsValidationError(err) {
				t.Fatalf("error %v is not a validation error", err)
			}
			if after := readFile(t, path); after != before {
				t.Fatalf("file changed on a rejected edit:\n---before---\n%s\n---after---\n%s", before, after)
			}
		})
	}
}

// TestValidateEditsDoesNotWrite proves the immediate-validation path is
// side-effect free while still applying the full rule set.
func TestValidateEditsDoesNotWrite(t *testing.T) {
	path, _ := validEditable(t)
	before := readFile(t, path)

	warnings, err := ValidateEdits(path, map[string]string{"remote.host": "ok.example.com"})
	if err != nil {
		t.Fatalf("ValidateEdits valid edit: %v", err)
	}
	if warnings == nil {
		t.Fatal("warnings must be a non-nil slice")
	}
	if readFile(t, path) != before {
		t.Fatal("ValidateEdits wrote the file")
	}

	if _, err := ValidateEdits(path, map[string]string{"remote.host": ""}); err == nil || !IsValidationError(err) {
		t.Fatalf("ValidateEdits invalid edit error = %v, want validation error", err)
	}
	if readFile(t, path) != before {
		t.Fatal("ValidateEdits wrote the file on a rejected edit")
	}
}

// TestValidateEditsReadOnlyDirStillValidates pins the key property of the
// immediate-validation path: it validates entirely in memory, so a config
// directory the operator cannot write (the documented /etc/ftpup case) still
// yields the soft warnings instead of failing at a temp-file create, and leaves
// no temp file behind.
func TestValidateEditsReadOnlyDirStillValidates(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses directory permissions")
	}
	dir := testutil.TempDir(t)
	missing := filepath.Join(dir, "no-such-inbox")
	body := "[watch]\ndir = \"" + filepath.ToSlash(missing) + "\"\n" +
		"[remote]\nhost = \"h\"\nuser = \"u\"\nbase_path = \"/\"\n"
	path := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, path)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	warnings, err := ValidateEdits(path, map[string]string{"remote.host": "ok.example.com"})
	if err != nil {
		t.Fatalf("ValidateEdits in a read-only dir: %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("expected the missing watch root to be reported as a soft warning")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "ftpup.toml" {
			t.Fatalf("ValidateEdits left a file behind: %s", e.Name())
		}
	}
	if readFile(t, path) != before {
		t.Fatal("ValidateEdits wrote the file")
	}
}

// TestFingerprintTracksContent pins the external-change detector.
func TestFingerprintTracksContent(t *testing.T) {
	path, _ := validEditable(t)
	a, err := Fingerprint(path)
	if err != nil {
		t.Fatalf("Fingerprint: %v", err)
	}
	b, _ := Fingerprint(path)
	if a == "" || a != b {
		t.Fatalf("fingerprint unstable: %q vs %q", a, b)
	}
	orig := readFile(t, path)
	if err := os.WriteFile(path, []byte(orig+"# external\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _ := Fingerprint(path)
	if c == a {
		t.Fatal("fingerprint did not change with content")
	}
}

// TestWarningsReportMachineFacts covers the soft-warning source: a missing watch
// root and a missing archive parent are reported, but are not errors.
func TestWarningsReportMachineFacts(t *testing.T) {
	root := testutil.TempDir(t)
	missing := filepath.Join(root, "no-such-inbox")
	body := "[watch]\n" +
		"dir = \"" + filepath.ToSlash(missing) + "\"\n" +
		"[remote]\n" +
		"host = \"h\"\n" +
		"user = \"u\"\n" +
		"base_path = \"/\"\n" +
		"failed_dir = \"" + filepath.ToSlash(filepath.Join(root, "ghost", "failed")) + "\"\n"
	path := writeConfig(t, body)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	warnings := cfg.Warnings()
	if len(warnings) == 0 {
		t.Fatal("expected soft warnings for a missing watch root and archive parent")
	}
	keys := map[string]bool{}
	for _, w := range warnings {
		keys[w.Key] = true
		if w.Message == "" {
			t.Error("warning without a message")
		}
	}
	if !keys["watch.dir"] {
		t.Errorf("missing watch.dir warning: %+v", warnings)
	}
	if !keys["remote.failed_dir"] {
		t.Errorf("missing remote.failed_dir warning: %+v", warnings)
	}
}
