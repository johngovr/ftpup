//go:build !windows && !linux

package web

// OpenBrowser is unavailable on this platform.
func OpenBrowser(string) error { return ErrUnsupported }

// OpenPath is unavailable on this platform.
func OpenPath(string) error { return ErrUnsupported }
