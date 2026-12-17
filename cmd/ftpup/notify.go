package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/logging"
	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/state"
)

func cmdNotify(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return cmdNotifyInstall(args[1:])
		case "uninstall":
			return cmdNotifyUninstall(args[1:])
		}
	}

	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "notify: desktop notifications are not supported on this platform")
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

	log, err := logging.NewNotify(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logging: %v\n", err)
		return exitInit
	}
	defer log.Close()
	log.Infof("ftpup %s notify starting (config %s, %s)", version, cfgPath, source)

	if err := notify.CheckEnvironment(); err != nil {
		log.Errorf("notify environment: %v", err)
		fmt.Fprintf(os.Stderr, "notify: %v\n", err)
		return exitInit
	}

	store, err := state.Load(cfg.General.StateDB, cfg.General.Location)
	if err != nil {
		log.Errorf("load state: %v", err)
		return exitInit
	}
	defer func() {
		if err := store.Close(); err != nil {
			log.Errorf("close state: %v", err)
		}
	}()

	release, ok, err := notify.AcquireSingleInstance()
	if err != nil {
		log.Errorf("single instance: %v", err)
		return exitInit
	}
	if !ok {
		log.Infof("another notify agent is already running; exiting")
		return exitOK
	}
	defer release()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	agent := notify.NewAgent(store, notify.NewDisplayer(), log, cfg.Notify.MinInterval.D())
	if err := agent.Run(ctx); err != nil {
		log.Errorf("notify agent: %v", err)
		return exitFailure
	}
	return exitOK
}

func cmdNotifyInstall(args []string) int {
	fs := flag.NewFlagSet("notify install", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "notify install: desktop notifications are not supported on this platform")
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
	if err := notify.InstallAutostart(cfgPath); err != nil {
		fmt.Fprintf(os.Stderr, "install notify agent: %v\n", err)
		return exitFailure
	}
	fmt.Printf("notify agent installed (config %s)\n", cfgPath)
	return exitOK
}

func cmdNotifyUninstall(args []string) int {
	fs := flag.NewFlagSet("notify uninstall", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "notify uninstall: desktop notifications are not supported on this platform")
		return exitConfig
	}
	if err := notify.UninstallAutostart(); err != nil {
		fmt.Fprintf(os.Stderr, "uninstall notify agent: %v\n", err)
		return exitFailure
	}
	fmt.Println("notify agent autostart removed")
	return exitOK
}
