//go:build windows

package web

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// RuntimePath returns the per-user runtime file location under the user's
// application data directory.
func RuntimePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ftpup", "ftpup-agent.json"), nil
}

// ProcessAlive reports whether pid refers to a live process.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}
