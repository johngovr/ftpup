//go:build !windows && !linux

package control

import (
	"context"
	"errors"
	"net"
)

// ErrUnsupported is returned on platforms without a local control channel.
var ErrUnsupported = errors.New("the control channel is only supported on Windows and Linux")

func listenPlatform() (net.Listener, error) { return nil, ErrUnsupported }

func dialPlatform(context.Context) (net.Conn, error) { return nil, ErrUnsupported }
