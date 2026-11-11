//go:build !windows

package service

import "fmt"

func runPlatform(_ string, main MainFunc) error {
	return runWithSignals(main)
}

func installPlatform(_, _, _, _ string) error {
	return fmt.Errorf("service install is only supported on Windows; use deploy/ftpup.service on Linux")
}

func uninstallPlatform(_ string) error {
	return fmt.Errorf("service uninstall is only supported on Windows")
}
