//go:build !windows && !linux

package notify

// InstallAutostart is unsupported on this platform.
func InstallAutostart(string) error { return ErrUnsupported }

// UninstallAutostart is unsupported on this platform.
func UninstallAutostart() error { return ErrUnsupported }

// AcquireSingleInstance is a no-op on unsupported platforms.
func AcquireSingleInstance() (func(), bool, error) { return func() {}, true, nil }
