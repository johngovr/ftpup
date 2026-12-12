package service

import (
	"context"
	"fmt"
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

	// The first signal triggers graceful shutdown via ctx; a second one
	// force-exits so a stuck shutdown never ignores Ctrl+C.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sig)
	go func() {
		<-sig // first signal: graceful shutdown is already running via ctx
		<-sig // second signal: force exit
		fmt.Fprintln(os.Stderr, "ftpup: second interrupt, forcing exit")
		os.Exit(1)
	}()

	return main(ctx)
}
