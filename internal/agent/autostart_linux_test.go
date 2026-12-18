//go:build linux

package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/johngovr/ftpup/internal/testutil"
)

func TestRenderUnit(t *testing.T) {
	unit := renderUnit(`/opt/my app/ftpup`, `/etc/ftpup/my "quoted" 100%.toml`)
	for _, want := range []string{
		"PartOf=graphical-session.target",
		"After=graphical-session.target",
		"Type=simple",
		`ExecStart="/opt/my app/ftpup" agent -config "/etc/ftpup/my \"quoted\" 100%%.toml"`,
		"Restart=on-failure",
		"RestartSec=5s",
		"WantedBy=graphical-session.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}
}

func TestInstallAndUninstallLinuxAutostart(t *testing.T) {
	unitDir := filepath.Join(testutil.TempDir(t), "systemd", "user")
	var calls []string
	run := func(args ...string) error {
		calls = append(calls, strings.Join(args, " "))
		return nil
	}
	cfg := filepath.Join(testutil.TempDir(t), "ftpup.toml")
	if err := installAutostartIn(unitDir, "/usr/local/bin/ftpup", cfg, run); err != nil {
		t.Fatalf("install: %v", err)
	}
	unitPath := filepath.Join(unitDir, unitName)
	body, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `ExecStart="/usr/local/bin/ftpup" agent -config "`+cfg+`"`) {
		t.Fatalf("unit content = %s", body)
	}
	if unitName != "ftpup-agent.service" {
		t.Fatalf("unit name = %s, want ftpup-agent.service", unitName)
	}
	wantCalls := []string{"daemon-reload", "enable --now " + unitName}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("systemctl calls = %q, want %q", calls, wantCalls)
	}

	calls = nil
	if err := uninstallAutostartFrom(unitDir, run); err != nil {
		t.Fatalf("uninstall: %v", err)
	}
	if _, err := os.Stat(unitPath); !os.IsNotExist(err) {
		t.Fatalf("unit file still exists after uninstall, err=%v", err)
	}
	wantCalls = []string{"disable --now " + unitName, "daemon-reload"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("uninstall systemctl calls = %q, want %q", calls, wantCalls)
	}
	if err := uninstallAutostartFrom(unitDir, run); err != nil {
		t.Fatalf("second uninstall should be idempotent: %v", err)
	}
}

func TestSingleInstanceLinux(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", testutil.TempDir(t))

	release, ok, err := AcquireSingleInstance()
	if err != nil || !ok {
		t.Fatalf("first acquire: ok=%v err=%v", ok, err)
	}
	release2, ok2, err := AcquireSingleInstance()
	if err != nil {
		t.Fatalf("second acquire error: %v", err)
	}
	if ok2 {
		release2()
		t.Fatal("second acquire should fail while the first lock is held")
	}
	release()

	release3, ok3, err := AcquireSingleInstance()
	if err != nil || !ok3 {
		t.Fatalf("acquire after release: ok=%v err=%v", ok3, err)
	}
	release3()
}
