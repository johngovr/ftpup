//go:build windows

package web

import (
	"fmt"
	"os/exec"
)

// OpenBrowser opens url with the user's default browser. rundll32 shells the
// URL out through the registered protocol handler without a console window.
func OpenBrowser(url string) error {
	if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start(); err != nil {
		return fmt.Errorf("open default browser: %w", err)
	}
	return nil
}

// OpenPath reveals path (a file or directory) in Explorer.
func OpenPath(path string) error {
	if err := exec.Command("explorer.exe", path).Start(); err != nil {
		return fmt.Errorf("explorer: %w", err)
	}
	return nil
}
