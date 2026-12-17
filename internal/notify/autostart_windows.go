//go:build windows

package notify

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath   = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName = "ftpup-notify"
)

// InstallAutostart registers the agent under the current user's Run key so it
// starts at login.
func InstallAutostart(configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open run key: %w", err)
	}
	defer k.Close()

	cmd := fmt.Sprintf("\"%s\" notify -config \"%s\"", exe, configPath)
	if err := k.SetStringValue(runValueName, cmd); err != nil {
		return fmt.Errorf("write run value: %w", err)
	}
	return nil
}

// UninstallAutostart removes the Run key entry. A missing entry is not an
// error.
func UninstallAutostart() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return nil
		}
		return fmt.Errorf("open run key: %w", err)
	}
	defer k.Close()

	if err := k.DeleteValue(runValueName); err != nil && err != registry.ErrNotExist {
		return fmt.Errorf("delete run value: %w", err)
	}
	return nil
}

// AcquireSingleInstance takes an exclusive lock on a per-user lock file. The
// OS releases the lock when the process exits, so a crash cannot leave a stale
// lock behind.
func AcquireSingleInstance() (func(), bool, error) {
	path := filepath.Join(os.TempDir(), "ftpup-notify.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, fmt.Errorf("open notify lock: %w", err)
	}
	ol := new(windows.Overlapped)
	if err := windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol); err != nil {
		_ = f.Close()
		if err == windows.ERROR_LOCK_VIOLATION {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("lock notify instance: %w", err)
	}
	release := func() {
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
		_ = f.Close()
	}
	return release, true, nil
}
