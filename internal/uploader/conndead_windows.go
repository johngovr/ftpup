//go:build windows

package uploader

import (
	"errors"
	"syscall"
)

// isConnDeadErrno recognises Windows socket errnos that mean the connection
// cannot be reused, independent of the localized error text.
func isConnDeadErrno(err error) bool {
	return errors.Is(err, syscall.WSAECONNABORTED) ||
		errors.Is(err, syscall.WSAECONNRESET)
}
