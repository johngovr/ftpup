package service

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// MainFunc is the daemon body. It must return when ctx is cancelled.
type MainFunc func(ctx context.Context) error

// Name is the service name used on Windows.
const Name = "ftpup"

// DisplayName is the Windows service display name.
const DisplayName = "FTP Uploader"

// Run runs the daemon, either under the Windows service control manager or as
// a console process with signal handling.
func Run(name string, main MainFunc) error {
	return runPlatform(name, main)
}

// Install registers the Windows service. It returns an error on other
// platforms.
func Install(name, displayName, configPath, account string) error {
	return installPlatform(name, displayName, configPath, account)
}

// Uninstall removes the Windows service. It returns an error on other
// platforms.
func Uninstall(name string) error {
	return uninstallPlatform(name)
}

func runWithSignals(main MainFunc) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return main(ctx)
}
