//go:build linux

package control

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// socketName is the daemon's control socket under the XDG runtime directory.
const socketName = "ftpup-agent.sock"

// SocketPath returns the per-user control socket path. It follows the XDG
// runtime directory when set and falls back to a uid-scoped socket in the
// temporary directory, mirroring the panel's runtime file.
func SocketPath() (string, error) {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, socketName), nil
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("ftpup-agent-%d.sock", os.Getuid())), nil
}

func listenPlatform() (net.Listener, error) {
	path, err := SocketPath()
	if err != nil {
		return nil, err
	}
	// A socket left by a crashed daemon would make Listen fail; remove it
	// before binding a fresh one.
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("control: remove stale socket: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("control: listen unix socket: %w", err)
	}
	// The socket must be reachable only by its owner, so another local user
	// cannot drive the daemon.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("control: set socket permissions: %w", err)
	}
	return ln, nil
}

func dialPlatform(ctx context.Context) (net.Conn, error) {
	path, err := SocketPath()
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	return d.DialContext(ctx, "unix", path)
}
