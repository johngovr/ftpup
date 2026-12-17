//go:build windows

package notify

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/johngovr/ftpup/internal/state"
)

// Supported reports whether this platform can display desktop notifications.
func Supported() bool { return true }

// CheckEnvironment verifies the prerequisites for Windows toast notifications.
// PowerShell ships with every supported Windows version, so there is nothing
// to check up front.
func CheckEnvironment() error { return nil }

// toastAppID is a shell AppUserModelID registered on Windows 10/11. Using a
// registered id lets an unpackaged process raise toasts without installing a
// shortcut of its own.
const toastAppID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

const toastScript = `$ErrorActionPreference = 'Stop'
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
$template = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$texts = $template.GetElementsByTagName('text')
$texts.Item(0).AppendChild($template.CreateTextNode($env:FTPUP_TOAST_TITLE)) | Out-Null
$texts.Item(1).AppendChild($template.CreateTextNode($env:FTPUP_TOAST_BODY)) | Out-Null
$toast = [Windows.UI.Notifications.ToastNotification]::new($template)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($env:FTPUP_TOAST_APPID).Show($toast)
`

type powershellDisplayer struct{}

// NewDisplayer returns the Windows toast displayer.
func NewDisplayer() Displayer { return powershellDisplayer{} }

func (powershellDisplayer) Display(ctx context.Context, n state.Notification) error {
	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", toastScript)
	cmd.Env = append(os.Environ(),
		"FTPUP_TOAST_TITLE="+n.Title,
		"FTPUP_TOAST_BODY="+n.Body,
		"FTPUP_TOAST_APPID="+toastAppID,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("powershell toast: %w: %s", err, msg)
		}
		return fmt.Errorf("powershell toast: %w", err)
	}
	return nil
}
