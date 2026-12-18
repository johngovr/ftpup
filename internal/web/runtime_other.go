//go:build !windows && !linux

package web

import "errors"

// ErrUnsupported is returned on platforms without a desktop agent.
var ErrUnsupported = errors.New("desktop panel is only supported on Windows and Linux")

// RuntimePath is unavailable on this platform.
func RuntimePath() (string, error) { return "", ErrUnsupported }

// ProcessAlive always reports false on this platform.
func ProcessAlive(int) bool { return false }
