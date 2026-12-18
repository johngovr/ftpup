package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/johngovr/ftpup/internal/state"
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

func TestValidateCommandFlattenHint(t *testing.T) {
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "update")
	if err := os.MkdirAll(filepath.Join(watch, "tsub1"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := writeValidateConfig(t, dir, watch)

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()

	code := realMain([]string{"validate", "-config", cfgPath})
	w.Close()
	out, _ := io.ReadAll(r)

	if code != exitOK {
		t.Fatalf("validate exit = %d, want %d", code, exitOK)
	}
	if !strings.Contains(string(out), "preserve_relative_path=false") {
		t.Fatalf("validate output missing flatten hint: %q", string(out))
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

func writeHistoryConfig(t *testing.T, dbPath string) (string, string) {
	t.Helper()
	dir := testutil.TempDir(t)
	watch := filepath.Join(dir, "inbox")
	if err := os.MkdirAll(watch, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[general]\n" +
		"timezone = \"UTC\"\n" +
		"state_db = \"" + filepath.ToSlash(dbPath) + "\"\n\n" +
		"[watch]\ndir = \"" + filepath.ToSlash(watch) + "\"\n\n" +
		"[remote]\nhost = \"example.com\"\nuser = \"backup\"\n"
	cfgPath := filepath.Join(dir, "ftpup.toml")
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, cfgPath
}

func seedHistory(t *testing.T, dbPath string) {
	t.Helper()
	store, err := state.Load(dbPath, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	now := time.Now().In(time.UTC)
	records := []state.ReportItem{
		{
			Path: "/in/Report.csv", FileName: "Report.csv", Size: 1024, Status: state.StatusOK,
			RemotePath: "/up/Report.csv", StartedAt: now.Add(-2 * time.Hour),
			FinishedAt: now.Add(-2*time.Hour + time.Second),
		},
		{
			Path: "/in/other.txt", FileName: "other.txt", Size: 2048, Status: state.StatusFailed,
			StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Hour + 2*time.Second),
			Error: "boom", Attempts: 2,
		},
		{
			Path: "/in/old.csv", FileName: "old.csv", Size: 4096, Status: state.StatusOverwritten,
			StartedAt: now.Add(-48 * time.Hour), FinishedAt: now.Add(-48*time.Hour + time.Second),
		},
	}
	for _, it := range records {
		if err := store.RecordResult(it, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHistoryCommandFuzzyAndNoMatch(t *testing.T) {
	dir := testutil.TempDir(t)
	dbPath := filepath.Join(dir, "state.db")
	_, cfgPath := writeHistoryConfig(t, dbPath)
	seedHistory(t, dbPath)

	var buf bytes.Buffer
	if code := cmdHistory([]string{"-config", cfgPath, "-file", "report"}, &buf); code != exitOK {
		t.Fatalf("history exit = %d, want %d", code, exitOK)
	}
	out := buf.String()
	if !strings.Contains(out, "Report.csv") || strings.Contains(out, "other.txt") {
		t.Fatalf("fuzzy output = %q", out)
	}

	buf.Reset()
	if code := cmdHistory([]string{"-config", cfgPath, "-file", "nothing-matches"}, &buf); code != exitOK {
		t.Fatalf("no-match exit = %d, want %d", code, exitOK)
	}
	if !strings.Contains(buf.String(), "无记录") {
		t.Fatalf("no-match output = %q", buf.String())
	}
}

func TestHistoryCommandFiltersAndJSON(t *testing.T) {
	dir := testutil.TempDir(t)
	dbPath := filepath.Join(dir, "state.db")
	_, cfgPath := writeHistoryConfig(t, dbPath)
	seedHistory(t, dbPath)

	var buf bytes.Buffer
	if code := cmdHistory([]string{"-config", cfgPath, "-status", "failed"}, &buf); code != exitOK {
		t.Fatalf("status filter exit = %d", code)
	}
	if strings.Contains(buf.String(), "Report.csv") || !strings.Contains(buf.String(), "other.txt") {
		t.Fatalf("status filter output = %q", buf.String())
	}

	buf.Reset()
	if code := cmdHistory([]string{"-config", cfgPath, "-limit", "1", "-json"}, &buf); code != exitOK {
		t.Fatalf("json exit = %d", code)
	}
	var rows []historyJSONRow
	if err := json.Unmarshal(buf.Bytes(), &rows); err != nil {
		t.Fatalf("json output: %v\n%s", err, buf.String())
	}
	if len(rows) != 1 || rows[0].FileName != "other.txt" || rows[0].Error != "boom" {
		t.Fatalf("json rows = %+v", rows)
	}

	buf.Reset()
	if code := cmdHistory([]string{"-config", cfgPath, "-days", "1"}, &buf); code != exitOK {
		t.Fatalf("days exit = %d", code)
	}
	if strings.Contains(buf.String(), "old.csv") {
		t.Fatalf("days=1 included an old record: %q", buf.String())
	}
}

func TestHistoryCommandMissingDBAndOverrides(t *testing.T) {
	dir := testutil.TempDir(t)
	missing := filepath.Join(dir, "missing.db")
	_, cfgPath := writeHistoryConfig(t, missing)

	var buf bytes.Buffer
	if code := cmdHistory([]string{"-config", cfgPath}, &buf); code != exitConfig {
		t.Fatalf("missing db exit = %d, want %d", code, exitConfig)
	}

	dbPath := filepath.Join(dir, "real.db")
	_, cfgPath = writeHistoryConfig(t, dbPath)
	seedHistory(t, dbPath)
	buf.Reset()
	if code := cmdHistory([]string{"-config", cfgPath, "-db", dbPath, "-file", "old"}, &buf); code != exitOK {
		t.Fatalf("-db override exit = %d", code)
	}
	if !strings.Contains(buf.String(), "old.csv") {
		t.Fatalf("-db override output = %q", buf.String())
	}

	if code := cmdHistory([]string{"-config", cfgPath, "-since", "not-a-time"}, &buf); code != exitConfig {
		t.Fatalf("bad -since exit = %d, want %d", code, exitConfig)
	}
}

func TestStatsCommand(t *testing.T) {
	dir := testutil.TempDir(t)
	dbPath := filepath.Join(dir, "state.db")
	_, cfgPath := writeHistoryConfig(t, dbPath)
	seedHistory(t, dbPath)

	now := time.Now().In(time.UTC)
	since := now.AddDate(0, 0, -3).Format("2006-01-02")
	until := now.AddDate(0, 0, 1).Format("2006-01-02")

	var buf bytes.Buffer
	if code := cmdStats([]string{"-config", cfgPath, "-since", since, "-until", until, "-json"}, &buf); code != exitOK {
		t.Fatalf("stats exit = %d", code)
	}
	var doc statsJSON
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("stats json: %v\n%s", err, buf.String())
	}
	if doc.Totals.Files != 3 || doc.Totals.Bytes != 5120 {
		t.Fatalf("totals = %+v", doc.Totals)
	}
	if doc.Totals.Failed != 1 || doc.Totals.Skipped != 0 {
		t.Fatalf("totals counts = %+v", doc.Totals)
	}
	if len(doc.Days) != 2 {
		t.Fatalf("days = %+v", doc.Days)
	}
	if doc.Peak == nil || doc.Peak.Bytes != 4096 {
		t.Fatalf("peak = %+v", doc.Peak)
	}

	buf.Reset()
	if code := cmdStats([]string{"-config", cfgPath, "-since", since, "-until", until}, &buf); code != exitOK {
		t.Fatalf("stats table exit = %d", code)
	}
	out := buf.String()
	if !strings.Contains(out, "合计: 文件 3 / 传输量 5.0 KB") || !strings.Contains(out, "峰值日") {
		t.Fatalf("stats table output = %q", out)
	}

	buf.Reset()
	if code := cmdStats([]string{"-config", cfgPath, "-since", since, "-until", until, "-csv"}, &buf); code != exitOK {
		t.Fatalf("stats csv exit = %d", code)
	}
	if !strings.Contains(buf.String(), "TOTAL,3,5120,2,1,0") {
		t.Fatalf("stats csv output = %q", buf.String())
	}
}

func TestStatsEmptyWindowAndBadRange(t *testing.T) {
	dir := testutil.TempDir(t)
	dbPath := filepath.Join(dir, "state.db")
	_, cfgPath := writeHistoryConfig(t, dbPath)
	seedHistory(t, dbPath)

	var buf bytes.Buffer
	if code := cmdStats([]string{"-config", cfgPath, "-since", "2020-01-01", "-until", "2020-01-03"}, &buf); code != exitOK {
		t.Fatalf("empty stats exit = %d", code)
	}
	out := buf.String()
	if !strings.Contains(out, "无记录") || !strings.Contains(out, "合计: 文件 0 / 传输量 0 B") {
		t.Fatalf("empty stats output = %q", out)
	}

	if code := cmdStats([]string{"-config", cfgPath, "-since", "2024-01-02", "-until", "2024-01-01"}, &buf); code != exitConfig {
		t.Fatalf("bad range exit = %d, want %d", code, exitConfig)
	}
}

func TestAgentUnsupportedOnOtherPlatforms(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
		t.Skip("the desktop agent is supported on this platform")
	}
	if code := realMain([]string{"agent"}); code != exitConfig {
		t.Fatalf("agent exit = %d, want %d", code, exitConfig)
	}
	if code := realMain([]string{"agent", "install"}); code != exitConfig {
		t.Fatalf("agent install exit = %d, want %d", code, exitConfig)
	}
	if code := realMain([]string{"panel"}); code != exitConfig {
		t.Fatalf("panel exit = %d, want %d", code, exitConfig)
	}
}

func TestAgentInstallUninstallLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd user unit is Linux specific")
	}
	dir := testutil.TempDir(t)
	_, cfgPath := writeHistoryConfig(t, filepath.Join(dir, "state.db"))

	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "systemctl.log")
	script := "#!/bin/sh\necho \"$@\" >> \"$FAKE_SYSTEMCTL_LOG\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	configHome := filepath.Join(dir, "config")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_SYSTEMCTL_LOG", logPath)
	t.Setenv("XDG_CONFIG_HOME", configHome)

	if code := cmdAgentInstall([]string{"-config", cfgPath}); code != exitOK {
		t.Fatalf("agent install exit = %d, want %d", code, exitOK)
	}
	unitPath := filepath.Join(configHome, "systemd", "user", "ftpup-agent.service")
	body, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatalf("read unit: %v", err)
	}
	unit := string(body)
	for _, want := range []string{
		"[Unit]",
		"After=graphical-session.target",
		"ExecStart=",
		" agent -config ",
		"Restart=on-failure",
		"WantedBy=graphical-session.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
	if !strings.Contains(unit, filepath.ToSlash(cfgPath)) {
		t.Fatalf("unit does not reference config %q:\n%s", cfgPath, unit)
	}

	if code := cmdAgentUninstall(nil); code != exitOK {
		t.Fatalf("agent uninstall exit = %d, want %d", code, exitOK)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("unit still exists after uninstall, err=%v", err)
	}
	calls, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logged := string(calls)
	for _, want := range []string{
		"--user daemon-reload",
		"--user enable --now ftpup-agent.service",
		"--user disable --now ftpup-agent.service",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("systemctl log missing %q:\n%s", want, logged)
		}
	}
}

func TestAgentAndPanelRequireConfig(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("the desktop agent is unsupported on this platform")
	}
	// An explicit config path that does not exist makes these commands fail
	// with the config exit code before doing any platform work.
	missing := filepath.Join(testutil.TempDir(t), "does-not-exist.toml")
	for _, args := range [][]string{
		{"agent", "-config", missing},
		{"agent", "install", "-config", missing},
		{"panel", "-config", missing},
	} {
		if code := realMain(args); code != exitConfig {
			t.Fatalf("%v exit = %d, want %d", args, code, exitConfig)
		}
	}
}

func TestNotifyCommandRemoved(t *testing.T) {
	if code := realMain([]string{"notify"}); code != exitConfig {
		t.Fatalf("removed notify command exit = %d, want %d", code, exitConfig)
	}
}

func TestUIConfigExitCodes(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("the desktop agent is unsupported on this platform")
	}
	_, cfgPath := writeHistoryConfig(t, filepath.Join(testutil.TempDir(t), "state.db"))
	base, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	write := func(extra string) {
		t.Helper()
		if err := os.WriteFile(cfgPath, append(append([]byte(nil), base...), []byte(extra)...), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A non-loopback panel address is an illegal value: exit code 2.
	write("\n[ui]\nlisten = \"0.0.0.0:0\"\n")
	if code := realMain([]string{"validate", "-config", cfgPath}); code != exitConfig {
		t.Fatalf("non-loopback ui.listen exit = %d, want %d", code, exitConfig)
	}

	// Unknown [ui] fields are rejected the same way as anywhere else.
	write("\n[ui]\nbogus = 1\n")
	if code := realMain([]string{"validate", "-config", cfgPath}); code != exitConfig {
		t.Fatalf("unknown ui field exit = %d, want %d", code, exitConfig)
	}

	// A disabled panel fails clearly instead of spawning an agent that would
	// never publish a panel address.
	write("\n[ui]\nenabled = false\n")
	if code := cmdPanel([]string{"-config", cfgPath}); code != exitFailure {
		t.Fatalf("disabled panel exit = %d, want %d", code, exitFailure)
	}
}
