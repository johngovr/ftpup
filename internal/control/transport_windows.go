//go:build windows

package control

import (
	"context"
	"fmt"
	"net"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// pipeName is the daemon's control pipe. Windows names pipes per machine, so
// the access control list is what isolates the channel to one user.
const pipeName = `\\.\pipe\ftpup-control`

func listenPlatform() (net.Listener, error) {
	sddl, err := currentUserSDDL()
	if err != nil {
		return nil, err
	}
	ln, err := winio.ListenPipe(pipeName, &winio.PipeConfig{SecurityDescriptor: sddl})
	if err != nil {
		return nil, fmt.Errorf("control: listen named pipe: %w", err)
	}
	return ln, nil
}

func dialPlatform(ctx context.Context) (net.Conn, error) {
	return winio.DialPipeContext(ctx, pipeName)
}

// currentUserSDDL builds a security descriptor that grants full access to the
// current user only, so no other account can drive the daemon.
func currentUserSDDL() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("control: current user token: %w", err)
	}
	return "D:P(A;;GA;;;" + user.User.Sid.String() + ")", nil
}
