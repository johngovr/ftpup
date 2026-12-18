//go:build linux

package web

import (
	"fmt"
	"os/exec"
)

// OpenBrowser opens url with the desktop's default browser. Linux uses
// xdg-open, which delegates to the session's configured handler.
func OpenBrowser(url string) error { return xdgOpen(url) }

// OpenPath reveals path (a file or directory) in the desktop's file manager.
func OpenPath(path string) error { return xdgOpen(path) }

func xdgOpen(target string) error {
	if _, err := exec.LookPath("xdg-open"); err != nil {
		return fmt.Errorf("xdg-open not found: %w", err)
	}
	if err := exec.Command("xdg-open", target).Start(); err != nil {
		return fmt.Errorf("xdg-open: %w", err)
	}
	return nil
}
