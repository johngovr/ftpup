//go:build linux

package notify

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/testutil"
)

func TestNotifySendArgs(t *testing.T) {
	d := NewDisplayer().(notifySendDisplayer)
	info := d.Args(state.Notification{
		Severity: state.SeverityInfo,
		Title:    "上传完成: a.txt",
		Body:     "大小: 1 B\n状态: ok",
	})
	wantInfo := []string{
		"--app-name=ftpup",
		"--urgency=normal",
		"--icon=dialog-information",
		"--",
		"上传完成: a.txt",
		"大小: 1 B\n状态: ok",
	}
	if !reflect.DeepEqual(info, wantInfo) {
		t.Fatalf("info args = %q, want %q", info, wantInfo)
	}

	fail := d.Args(state.Notification{
		Severity: state.SeverityError,
		Title:    "上传失败: b.txt",
		Body:     "boom",
	})
	if fail[len(fail)-2] != "上传失败: b.txt" || fail[len(fail)-1] != "boom" {
		t.Fatalf("failure args = %q", fail)
	}
	foundUrgency, foundIcon := false, false
	for _, a := range fail {
		if a == "--urgency=critical" {
			foundUrgency = true
		}
		if a == "--icon=dialog-error" {
			foundIcon = true
		}
	}
	if !foundUrgency || !foundIcon {
		t.Fatalf("failure args missing critical/error markers: %q", fail)
	}
}

func TestIsServiceUnavailable(t *testing.T) {
	cases := []struct {
		msg  string
		want bool
	}{
		{"Cannot autolaunch D-Bus without X11 $DISPLAY", true},
		{"Could not connect: No such file or directory", true},
		{"Failed to connect to socket /run/user/1000/bus", true},
		{"GDBus.Error:org.freedesktop.DBus.Error.ServiceUnknown: The name org.freedesktop.Notifications was not provided by any .service files", true},
		{"GDBus.Error:org.freedesktop.DBus.Error.NameHasNoOwner: Name \"org.freedesktop.Notifications\" does not exist", true},
		{"notify-send: invalid option -- 'x'", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isServiceUnavailable(tc.msg); got != tc.want {
			t.Errorf("isServiceUnavailable(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

func TestDisplayUnavailableWithoutBus(t *testing.T) {
	if _, err := exec.LookPath("notify-send"); err != nil {
		t.Skip("notify-send not installed")
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(testutil.TempDir(t), "missing-bus"))
	err := NewDisplayer().Display(context.Background(), state.Notification{
		Severity: state.SeverityInfo, Title: "t", Body: "b",
	})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Display error = %v, want ErrUnavailable", err)
	}
}

func TestCheckEnvironment(t *testing.T) {
	dir := testutil.TempDir(t)
	fakeNotify := filepath.Join(dir, "notify-send")
	if err := os.WriteFile(fakeNotify, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Missing notify-send.
	t.Setenv("PATH", testutil.TempDir(t))
	if err := CheckEnvironment(); err == nil || !strings.Contains(err.Error(), "notify-send") {
		t.Fatalf("missing notify-send error = %v", err)
	}

	// notify-send present but no session bus.
	t.Setenv("PATH", dir)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", "")
	if err := CheckEnvironment(); err == nil || !strings.Contains(err.Error(), "session bus") {
		t.Fatalf("missing session bus error = %v", err)
	}

	// A bus socket under XDG_RUNTIME_DIR is enough.
	runtimeDir := testutil.TempDir(t)
	busPath := filepath.Join(runtimeDir, "bus")
	if err := os.WriteFile(busPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", runtimeDir)
	if err := CheckEnvironment(); err != nil {
		t.Fatalf("CheckEnvironment with runtime bus: %v", err)
	}

	// Explicit bus address is enough too.
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	if err := CheckEnvironment(); err != nil {
		t.Fatalf("CheckEnvironment with explicit bus: %v", err)
	}
}

func TestRenderNotifyUnit(t *testing.T) {
	unit := renderNotifyUnit(`/opt/my app/ftpup`, `/etc/ftpup/my "quoted" 100%.toml`)
	for _, want := range []string{
		"PartOf=graphical-session.target",
		"After=graphical-session.target",
		"Type=simple",
		`ExecStart="/opt/my app/ftpup" notify -config "/etc/ftpup/my \"quoted\" 100%%.toml"`,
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
	unitPath := filepath.Join(unitDir, notifyUnitName)
	body, err := os.ReadFile(unitPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `ExecStart="/usr/local/bin/ftpup" notify -config "`+cfg+`"`) {
		t.Fatalf("unit content = %s", body)
	}
	wantCalls := []string{"daemon-reload", "enable --now " + notifyUnitName}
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
	wantCalls = []string{"disable --now " + notifyUnitName, "daemon-reload"}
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
