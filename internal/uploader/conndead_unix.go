//go:build !windows

package uploader

import (
	"errors"
	"syscall"
)

// isConnDeadErrno recognises Unix errnos that mean the connection cannot be
// reused, independent of the localized error text.
func isConnDeadErrno(err error) bool {
	return errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNREFUSED)
}
