//go:build linux

package web

import (
	"fmt"
	"os/exec"
)

// OpenBrowser opens url with the desktop's default browser. Linux uses
// xdg-open, which delegates to the session's configured handler.
func OpenBrowser(url string) error {
	if _, err := exec.LookPath("xdg-open"); err != nil {
		return fmt.Errorf("xdg-open not found: %w", err)
	}
	if err := exec.Command("xdg-open", url).Start(); err != nil {
		return fmt.Errorf("xdg-open: %w", err)
	}
	return nil
}
