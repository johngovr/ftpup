package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/johngovr/ftpup/internal/agent"
	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/logging"
	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/service"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/web"
)

// cmdAgent runs the desktop agent: it polls notification events, displays them
// and serves the read-only panel on the loopback interface.
func cmdAgent(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return cmdAgentInstall(args[1:])
		case "uninstall":
			return cmdAgentUninstall(args[1:])
		}
	}

	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "agent: the desktop agent is not supported on this platform")
		return exitConfig
	}

	cfgPath, source, err := config.ResolveConfigPath(*cfgFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}

	log, err := logging.NewAgent(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logging: %v\n", err)
		return exitInit
	}
	defer log.Close()
	log.Infof("ftpup %s agent starting (config %s, %s)", version, cfgPath, source)

	if err := notify.CheckEnvironment(); err != nil {
		log.Errorf("agent environment: %v", err)
		fmt.Fprintf(os.Stderr, "agent: %v\n", err)
		return exitInit
	}

	pollStore, err := state.Load(cfg.General.StateDB, cfg.General.Location)
	if err != nil {
		log.Errorf("load state: %v", err)
		return exitInit
	}
	defer func() {
		if err := pollStore.Close(); err != nil {
			log.Errorf("close state: %v", err)
		}
	}()
	queryStore, err := state.OpenReadOnly(cfg.General.StateDB, cfg.General.Location)
	if err != nil {
		log.Errorf("open state read-only: %v", err)
		return exitInit
	}
	defer func() {
		if err := queryStore.Close(); err != nil {
			log.Errorf("close query state: %v", err)
		}
	}()

	release, ok, err := agent.AcquireSingleInstance()
	if err != nil {
		log.Errorf("single instance: %v", err)
		return exitInit
	}
	if !ok {
		log.Infof("another agent is already running; exiting")
		return exitOK
	}
	defer release()

	token, err := web.NewToken()
	if err != nil {
		log.Errorf("panel token: %v", err)
		return exitInit
	}

	// Wire the control client only when the daemon is configured to listen;
	// otherwise the panel reports control unavailable and greys its buttons.
	var ctrl web.ControlClient
	if cfg.Control.Enabled {
		ctrl = control.NewClient()
	}

	a, err := agent.New(agent.Options{
		Store:             pollStore,
		Query:             queryStore,
		Display:           notify.NewDisplayer(),
		Log:               log,
		MinInterval:       cfg.Notify.MinInterval.D(),
		Listen:            cfg.UI.Listen,
		Token:             token,
		Version:           version,
		Location:          cfg.General.Location,
		NotificationsOnly: !cfg.UI.Enabled,
		Tray:              cfg.UI.Enabled && cfg.UI.Tray,
		AutoOpen:          cfg.UI.Enabled && cfg.UI.OpenBrowser,
		LogDir:            filepath.Dir(cfg.General.LogFile),
		ConfigPath:        cfgPath,
		Control:           ctrl,
		Service:           service.NewController(),
	})
	if err != nil {
		log.Errorf("start agent: %v", err)
		return exitInit
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := a.Run(ctx); err != nil {
		log.Errorf("agent: %v", err)
		return exitFailure
	}
	return exitOK
}

func cmdAgentInstall(args []string) int {
	fs := flag.NewFlagSet("agent install", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "agent install: the desktop agent is not supported on this platform")
		return exitConfig
	}
	cfgPath, _, err := config.ResolveConfigPath(*cfgFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	if _, err := config.Load(cfgPath); err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	if err := agent.InstallAutostart(cfgPath); err != nil {
		fmt.Fprintf(os.Stderr, "install agent autostart: %v\n", err)
		return exitFailure
	}
	fmt.Printf("agent autostart installed (config %s)\n", cfgPath)
	return exitOK
}

func cmdAgentUninstall(args []string) int {
	fs := flag.NewFlagSet("agent uninstall", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "agent uninstall: the desktop agent is not supported on this platform")
		return exitConfig
	}
	if err := agent.UninstallAutostart(); err != nil {
		fmt.Fprintf(os.Stderr, "uninstall agent autostart: %v\n", err)
		return exitFailure
	}
	fmt.Println("agent autostart removed")
	return exitOK
}
