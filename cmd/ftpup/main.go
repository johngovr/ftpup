package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/johngovr/ftpup/internal/app"
	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/logging"
	"github.com/johngovr/ftpup/internal/mailer"
	"github.com/johngovr/ftpup/internal/service"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/uploader"
)

var (
	version   = "dev"
	commit    = "none"
	buildTime = "unknown"
)

const (
	exitOK      = 0
	exitFailure = 1
	exitConfig  = 2
	exitEnv     = 3
	exitInit    = 4
)

func main() {
	os.Exit(realMain(os.Args[1:]))
}

func realMain(args []string) int {
	if len(args) == 0 {
		usage()
		return exitConfig
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "install":
		return cmdInstall(args[1:])
	case "uninstall":
		return cmdUninstall(args[1:])
	case "version":
		fmt.Printf("ftpup %s (commit %s, built %s)\n", version, commit, buildTime)
		return exitOK
	case "-h", "--help", "help":
		usage()
		return exitOK
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
		usage()
		return exitConfig
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `ftpup - directory watcher / FTP uploader

Usage:
  ftpup run       [-config path]    run the daemon
  ftpup install   [-config path] [-account user]   install Windows service
  ftpup uninstall                   remove Windows service
  ftpup version                     print version

`)
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgPath := fs.String("config", "ftpup.toml", "path to config file")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	secrets, err := cfg.ResolveSecrets()
	if err != nil {
		fmt.Fprintf(os.Stderr, "environment error: %v\n", err)
		var envErr *config.EnvError
		if errors.As(err, &envErr) {
			return exitEnv
		}
		return exitEnv
	}

	log, err := logging.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logging: %v\n", err)
		return exitInit
	}
	defer log.Close()
	log.Redact(secrets.FTPPassword, secrets.SFTPPassword, secrets.SFTPKeyPassphrase, secrets.SMTPPassword)
	log.Infof("ftpup %s starting (config %s)", version, *cfgPath)
	log.Infof("watching %s -> %s", cfg.Watch.Dir, cfg.RemoteURL())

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

	var mail app.Mailer
	switch cfg.Report.Delivery {
	case "email":
		mail = mailer.New(cfg.SMTP, secrets.SMTPPassword)
	default: // "log"
		mail = mailer.NewLogMailer(log)
	}
	a := app.New(cfg, store, uploader.NewFactory(cfg.Remote, secrets), mail, log)
	err = service.Run(service.Name, func(ctx context.Context) error {
		return a.Run(ctx)
	})
	if err != nil {
		log.Errorf("run: %v", err)
		return exitFailure
	}
	return exitOK
}

func cmdInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	cfgPath := fs.String("config", "ftpup.toml", "path to config file")
	account := fs.String("account", "", "Windows account to run the service as")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	abs, err := filepath.Abs(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	if _, err := config.Load(abs); err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	if err := service.Install(service.Name, service.DisplayName, abs, *account); err != nil {
		fmt.Fprintf(os.Stderr, "install failed: %v\n", err)
		return exitFailure
	}
	fmt.Printf("service %q installed (config %s)\n", service.Name, abs)
	return exitOK
}

func cmdUninstall(args []string) int {
	fs := flag.NewFlagSet("uninstall", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if err := service.Uninstall(service.Name); err != nil {
		fmt.Fprintf(os.Stderr, "uninstall failed: %v\n", err)
		return exitFailure
	}
	fmt.Printf("service %q removed\n", service.Name)
	return exitOK
}
