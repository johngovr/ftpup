//go:build windows

package uploader

import (
	"net"
	"syscall"
	"testing"
)

// TestConnDeadWindowsErrno pins the type-level detection of the Windows socket
// errnos named in ticket 04, independent of the (English) error text.
func TestConnDeadWindowsErrno(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.WSAECONNABORTED, syscall.WSAECONNRESET} {
		if !isConnDeadErrno(errno) {
			t.Errorf("isConnDeadErrno(%v) = false, want true", errno)
		}
		if !connDead(&net.OpError{Op: "read", Net: "tcp", Err: errno}) {
			t.Errorf("connDead(wrapped %v) = false, want true", errno)
		}
	}
	if isConnDeadErrno(syscall.Errno(0)) {
		t.Error("isConnDeadErrno(0) = true, want false")
	}
}
