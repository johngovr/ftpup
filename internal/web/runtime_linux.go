//go:build linux

package web

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// RuntimePath returns the per-user runtime file location. It follows the XDG
// runtime directory when set and falls back to a uid-scoped file in the
// temporary directory, mirroring the single-instance lock.
func RuntimePath() (string, error) {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "ftpup-agent.json"), nil
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("ftpup-agent-%d.json", os.Getuid())), nil
}

// ProcessAlive reports whether pid refers to a live process. EPERM still means
// the process exists (it just belongs to someone else).
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
