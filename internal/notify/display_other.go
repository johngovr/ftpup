//go:build !windows && !linux

package notify

import (
	"context"
	"errors"

	"github.com/johngovr/ftpup/internal/state"
)

// ErrUnsupported is returned on platforms without desktop notifications.
var ErrUnsupported = errors.New("desktop notifications are only supported on Windows and Linux")

// Supported reports whether this platform can display desktop notifications.
func Supported() bool { return false }

// CheckEnvironment reports that notifications are unsupported here.
func CheckEnvironment() error { return ErrUnsupported }

type unsupportedDisplayer struct{}

// NewDisplayer returns a displayer that always fails on this platform.
func NewDisplayer() Displayer { return unsupportedDisplayer{} }

func (unsupportedDisplayer) Display(context.Context, state.Notification) error {
	return ErrUnsupported
}
