//go:build !windows && !linux

package tray

func newPlatformBackend() (backend, error) { return nil, ErrUnsupported }
