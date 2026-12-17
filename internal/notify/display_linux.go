//go:build linux

package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/johngovr/ftpup/internal/state"
)

// Supported reports whether this platform can display desktop notifications.
func Supported() bool { return true }

// CheckEnvironment verifies the tools and session bus the Linux displayer
// needs. Missing pieces fail fast with an actionable message instead of
// silently dropping events.
func CheckEnvironment() error {
	if _, err := exec.LookPath("notify-send"); err != nil {
		return fmt.Errorf("notify-send not found (install libnotify-bin): %w", err)
	}
	if bus := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); bus != "" {
		return nil
	}
	runtimeDir := os.Getenv("XDG_RUNTIME_DIR")
	if runtimeDir == "" {
		return errors.New("no session bus: DBUS_SESSION_BUS_ADDRESS and XDG_RUNTIME_DIR are unset")
	}
	busPath := filepath.Join(runtimeDir, "bus")
	if _, err := os.Stat(busPath); err != nil {
		return fmt.Errorf("no session bus: %s not accessible: %w", busPath, err)
	}
	return nil
}

type notifySendDisplayer struct{}

// NewDisplayer returns the libnotify (notify-send) displayer.
func NewDisplayer() Displayer { return notifySendDisplayer{} }

// Args builds the notify-send invocation for one event. It is separate from
// Display so tests can assert on the exact arguments.
func (notifySendDisplayer) Args(n state.Notification) []string {
	urgency := "normal"
	icon := "dialog-information"
	if n.Severity == state.SeverityError {
		urgency = "critical"
		icon = "dialog-error"
	}
	return []string{
		"--app-name=ftpup",
		"--urgency=" + urgency,
		"--icon=" + icon,
		"--",
		n.Title,
		n.Body,
	}
}

// Display shows the notification with notify-send. The notification manager
// decides placement (GNOME shows banners at the top center).
func (d notifySendDisplayer) Display(ctx context.Context, n state.Notification) error {
	cmd := exec.CommandContext(ctx, "notify-send", d.Args(n)...)
	cmd.Env = notifyEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if isServiceUnavailable(msg) {
		if msg != "" {
			return fmt.Errorf("%w: %s", ErrUnavailable, msg)
		}
		return fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if msg != "" {
		return fmt.Errorf("notify-send: %w: %s", err, msg)
	}
	return fmt.Errorf("notify-send: %w", err)
}

func notifyEnv() []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+2)
	hasBus := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "LC_ALL=") {
			continue
		}
		if strings.HasPrefix(kv, "DBUS_SESSION_BUS_ADDRESS=") {
			if len(kv) == len("DBUS_SESSION_BUS_ADDRESS=") {
				continue
			}
			hasBus = true
		}
		out = append(out, kv)
	}
	// Force stable English diagnostics so isServiceUnavailable does not
	// depend on the desktop locale.
	out = append(out, "LC_ALL=C")
	if !hasBus {
		if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
			busPath := filepath.Join(runtimeDir, "bus")
			if _, err := os.Stat(busPath); err == nil {
				out = append(out, "DBUS_SESSION_BUS_ADDRESS=unix:path="+busPath)
			}
		}
	}
	return out
}

func isServiceUnavailable(msg string) bool {
	if msg == "" {
		return false
	}
	lower := strings.ToLower(msg)
	for _, needle := range []string{
		"cannot autolaunch",
		"could not connect",
		"failed to connect",
		"serviceunknown",
		"not provided by any .service files",
		"no such name",
		"namehasnoowner",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
