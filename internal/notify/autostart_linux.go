//go:build linux

package notify

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const notifyUnitName = "ftpup-notify.service"

// systemctlRunner runs `systemctl --user <args>` and returns its diagnostics.
// It is a variable so tests can fake it.
var systemctlRunner = func(args ...string) error {
	full := append([]string{"--user"}, args...)
	out, err := exec.Command("systemctl", full...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("systemctl %s: %w: %s", strings.Join(full, " "), err, msg)
		}
		return fmt.Errorf("systemctl %s: %w", strings.Join(full, " "), err)
	}
	return nil
}

// InstallAutostart writes a systemd user unit for the agent and enables it for
// the current user. The unit starts with the graphical session and restarts
// the agent on failure.
func InstallAutostart(configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	unitDir, err := userUnitDir()
	if err != nil {
		return err
	}
	if err := installAutostartIn(unitDir, exe, configPath, systemctlRunner); err != nil {
		return err
	}
	return nil
}

func installAutostartIn(unitDir, exe, configPath string, run func(args ...string) error) error {
	absConfig, err := filepath.Abs(configPath)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return fmt.Errorf("create systemd user unit directory: %w", err)
	}
	unitPath := filepath.Join(unitDir, notifyUnitName)
	content := renderNotifyUnit(exe, absConfig)
	if err := os.WriteFile(unitPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write notify unit: %w", err)
	}
	if err := run("daemon-reload"); err != nil {
		return err
	}
	if err := run("enable", "--now", notifyUnitName); err != nil {
		return err
	}
	return nil
}

// UninstallAutostart stops and disables the user unit and removes its file.
// Missing units are not an error.
func UninstallAutostart() error {
	unitDir, err := userUnitDir()
	if err != nil {
		return err
	}
	return uninstallAutostartFrom(unitDir, systemctlRunner)
}

func uninstallAutostartFrom(unitDir string, run func(args ...string) error) error {
	unitPath := filepath.Join(unitDir, notifyUnitName)
	// Best effort: the unit may already be stopped/disabled, or there may be no
	// user systemd manager in this environment.
	_ = run("disable", "--now", notifyUnitName)
	if err := os.Remove(unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove notify unit: %w", err)
	}
	_ = run("daemon-reload")
	return nil
}

func userUnitDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(dir, "systemd", "user"), nil
}

func renderNotifyUnit(exe, configPath string) string {
	execStart := quoteUnitArg(exe) + " notify -config " + quoteUnitArg(configPath)
	return "[Unit]\n" +
		"Description=ftpup desktop notification agent\n" +
		"PartOf=graphical-session.target\n" +
		"After=graphical-session.target\n" +
		"\n" +
		"[Service]\n" +
		"Type=simple\n" +
		"ExecStart=" + execStart + "\n" +
		"Restart=on-failure\n" +
		"RestartSec=5s\n" +
		"\n" +
		"[Install]\n" +
		"WantedBy=graphical-session.target\n"
}

// quoteUnitArg quotes one ExecStart argument using systemd unit syntax and
// escapes specifier expansion.
func quoteUnitArg(s string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace(s)
	return `"` + escaped + `"`
}

// AcquireSingleInstance takes an exclusive flock on a per-user runtime file.
// The kernel releases the lock on process exit, so a crash cannot leave a
// stale lock behind.
func AcquireSingleInstance() (func(), bool, error) {
	path := lockPath()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open notify lock: %w", err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lock notify instance: %w", err)
	}
	_ = f.Truncate(0)
	_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	release := func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
	}
	return release, true, nil
}

func lockPath() string {
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		return filepath.Join(runtimeDir, "ftpup-notify.lock")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("ftpup-notify-%d.lock", os.Getuid()))
}
