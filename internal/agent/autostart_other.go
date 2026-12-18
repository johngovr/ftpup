//go:build !windows && !linux

package agent

import "errors"

// errUnsupported is returned on platforms without a desktop agent.
var errUnsupported = errors.New("desktop agent is only supported on Windows and Linux")

// InstallAutostart is unsupported on this platform.
func InstallAutostart(string) error { return errUnsupported }

// UninstallAutostart is unsupported on this platform.
func UninstallAutostart() error { return errUnsupported }

// AcquireSingleInstance is a no-op on unsupported platforms.
func AcquireSingleInstance() (func(), bool, error) { return func() {}, true, nil }
