//go:build !windows

package uploader

import (
	"net"
	"syscall"
	"testing"
)

// TestConnDeadUnixErrno pins the type-level detection of the Unix errnos
// equivalent to the Windows socket errors covered by ticket 04.
func TestConnDeadUnixErrno(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE} {
		if !isConnDeadErrno(errno) {
			t.Errorf("isConnDeadErrno(%v) = false, want true", errno)
		}
		if !connDead(&net.OpError{Op: "write", Net: "tcp", Err: errno}) {
			t.Errorf("connDead(wrapped %v) = false, want true", errno)
		}
	}
	if isConnDeadErrno(syscall.Errno(0)) {
		t.Error("isConnDeadErrno(0) = true, want false")
	}
}
