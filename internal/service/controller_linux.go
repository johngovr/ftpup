//go:build linux

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ServiceUnit is the system systemd unit of the daemon on Linux. Process-level
// control targets the system instance, matching deploy/ftpup.service.
const ServiceUnit = Name + ".service"

// systemctlTimeout bounds a single systemctl invocation so a polkit prompt or a
// stuck manager cannot hang the panel.
const systemctlTimeout = 10 * time.Second

// linuxController drives the daemon service through the system systemd
// instance. systemctl start/stop requires root or a working polkit
// authentication agent, so the panel greys its buttons out when neither is
// available.
type linuxController struct{}

func newController() Controller { return linuxController{} }

const (
	// linuxNoSystemctlReason is reported when the host is not running systemd.
	linuxNoSystemctlReason = "本机没有 systemctl（非 systemd 环境），无法进行进程级控制"
	// linuxNeedsPrivilegeReason explains why the panel's process-control
	// buttons are greyed out.
	linuxNeedsPrivilegeReason = "需要管理员权限：请以 root 运行 ftpup agent，或在桌面会话中通过 polkit 授权"
)

func (linuxController) Status(ctx context.Context) Status {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return Status{State: StateUnknown, Controllable: false, Reason: linuxNoSystemctlReason}
	}

	st := Status{State: StateUnknown, Controllable: linuxControllable()}
	if !st.Controllable {
		st.Reason = linuxNeedsPrivilegeReason
	}

	out, err := runSystemctl(ctx, "show", ServiceUnit, "-p", "LoadState", "-p", "ActiveState")
	if err != nil {
		if st.Reason == "" {
			st.Reason = fmt.Sprintf("无法查询 %s：%v", ServiceUnit, err)
		}
		return st
	}
	st.State = parseUnitState(out)
	if st.State == StateUnknown && st.Reason == "" {
		st.Reason = fmt.Sprintf("服务未安装（%s）", ServiceUnit)
	}
	return st
}

func (linuxController) Start(ctx context.Context) error {
	if !linuxControllable() {
		return fmt.Errorf("start %s: %s", ServiceUnit, linuxNeedsPrivilegeReason)
	}
	if _, err := runSystemctl(ctx, "start", ServiceUnit); err != nil {
		return fmt.Errorf("start %s: %w", ServiceUnit, err)
	}
	return nil
}

func (linuxController) Stop(ctx context.Context) error {
	if !linuxControllable() {
		return fmt.Errorf("stop %s: %s", ServiceUnit, linuxNeedsPrivilegeReason)
	}
	if _, err := runSystemctl(ctx, "stop", ServiceUnit); err != nil {
		return fmt.Errorf("stop %s: %w", ServiceUnit, err)
	}
	return nil
}

// linuxControllable reports whether this process can plausibly start or stop
// the system service: either it is root, or it runs in a graphical session
// whose polkit agent can prompt for authorization. A headless process has no
// agent, so its elevated action would fail; the panel greys it out instead.
func linuxControllable() bool {
	if os.Geteuid() == 0 {
		return true
	}
	return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
}

// parseUnitState reads the LoadState/ActiveState properties printed by
// `systemctl show` and folds them into running/stopped/unknown.
func parseUnitState(show string) State {
	props := make(map[string]string)
	for _, line := range strings.Split(show, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			props[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	if props["LoadState"] == "not-found" {
		return StateUnknown
	}
	switch props["ActiveState"] {
	case "active", "activating", "reloading":
		return StateRunning
	case "inactive", "deactivating", "failed":
		return StateStopped
	default:
		return StateUnknown
	}
}

// runSystemctl runs systemctl with the given arguments and returns its stdout.
// A non-zero exit is turned into an error carrying the trimmed stderr.
func runSystemctl(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, systemctlTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "systemctl", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), errors.New(msg)
	}
	return stdout.String(), nil
}
