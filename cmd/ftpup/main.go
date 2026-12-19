package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sync"

	"github.com/johngovr/ftpup/internal/app"
	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/control"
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
	case "validate", "check":
		return cmdValidate(args[1:])
	case "agent":
		return cmdAgent(args[1:])
	case "panel":
		return cmdPanel(args[1:])
	case "history":
		return cmdHistory(args[1:], os.Stdout)
	case "stats":
		return cmdStats(args[1:], os.Stdout)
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
  ftpup validate  [-config path] [-env]   validate config and watch directories
  ftpup agent     [-config path]           run the desktop agent (notifications + panel + tray)
  ftpup agent install|uninstall            register/remove the agent's login autostart
  ftpup panel     [-config path]           open the desktop panel in a browser
  ftpup history   [-config path] [-db path] [-file text] [-days N] [-status s] [-limit N] [-json|-csv]
  ftpup stats     [-config path] [-db path] [-days N] [-since t] [-until t] [-json|-csv]
  ftpup version                     print version

When -config is omitted, ftpup looks for ftpup.toml in the current directory,
then next to the executable.

`)
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	if err := fs.Parse(args); err != nil {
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
	log.Infof("ftpup %s starting (config %s, %s)", version, cfgPath, source)

	roots, ignored, err := cfg.ResolveWatchRoots()
	if err != nil {
		log.Errorf("config error: %v", err)
		for _, it := range ignored {
			log.Errorf("  ignored watch root %q: %s", it.Value, it.Reason)
		}
		return exitConfig
	}
	for _, it := range ignored {
		log.Warnf("ignoring watch root %q: %s", it.Value, it.Reason)
	}
	cfg.ApplyWatchRoots(roots)
	for _, root := range roots {
		log.Infof("watching %s -> %s", root, cfg.RemoteURL())
	}
	if hint := cfg.FlattenHint(roots); hint != "" {
		log.Warnf("%s", hint)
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

	var mail app.Mailer
	switch cfg.Report.Delivery {
	case "email":
		mail = mailer.New(cfg.SMTP, secrets.SMTPPassword.Reveal())
	default: // "log"
		mail = mailer.NewLogMailer(log)
	}
	a := app.New(cfg, store, uploader.NewFactory(cfg.Remote, secrets, log), mail, log)
	a.SetConfigPath(cfgPath)
	err = service.Run(service.Name, func(ctx context.Context) error {
		if !cfg.Control.Enabled {
			return a.Run(ctx)
		}
		// Run the local control channel alongside the daemon. It stops with
		// the daemon and never affects uploads, deletes or batch delivery: a
		// control failure is logged and reported to the caller only.
		cctx, cancel := context.WithCancel(ctx)
		defer cancel()
		srv := control.NewServer(a, log)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := srv.Serve(cctx); err != nil {
				log.Errorf("control channel stopped: %v", err)
			}
		}()

		runErr := a.Run(ctx)
		cancel()
		wg.Wait()
		return runErr
	})
	if err != nil {
		log.Errorf("run: %v", err)
		return exitFailure
	}
	return exitOK
}

func cmdValidate(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	checkEnv := fs.Bool("env", false, "also verify required environment variables")
	if err := fs.Parse(args); err != nil {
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

	roots, ignored, err := cfg.ResolveWatchRoots()
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		for _, it := range ignored {
			fmt.Fprintf(os.Stderr, "  ignored watch root %q: %s\n", it.Value, it.Reason)
		}
		return exitConfig
	}

	fmt.Printf("config: %s (via %s)\n", cfgPath, source)
	fmt.Printf("watch roots:\n")
	for _, root := range roots {
		fmt.Printf("  - %s\n", root)
	}
	for _, it := range ignored {
		fmt.Printf("  ignored: %q (%s)\n", it.Value, it.Reason)
	}
	if hint := cfg.FlattenHint(roots); hint != "" {
		fmt.Printf("warning: %s\n", hint)
	}
	fmt.Printf("remote: %s\n", cfg.RemoteURL())
	if cfg.Remote.OpportunisticTLS() {
		fmt.Printf("remote encryption: explicit TLS if available (plaintext fallback)\n")
	} else if cfg.Remote.RequiresTLS() {
		fmt.Printf("remote encryption: required (%s)\n", cfg.Remote.TLS)
	} else if cfg.Remote.Protocol == "ftp" {
		fmt.Printf("remote encryption: none (plaintext FTP)\n")
	}
	fmt.Printf("report delivery: %s\n", cfg.Report.Delivery)

	if *checkEnv {
		if _, err := cfg.ResolveSecrets(); err != nil {
			fmt.Fprintf(os.Stderr, "environment error: %v\n", err)
			return exitEnv
		}
		fmt.Println("environment: ok")
	}
	fmt.Println("config: OK")
	return exitOK
}

func cmdInstall(args []string) int {
	fs := flag.NewFlagSet("install", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	account := fs.String("account", "", "Windows account to run the service as")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	abs, _, err := config.ResolveConfigPath(*cfgFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	// Install only validates the config syntax; watch directories are checked
	// at service startup so the service can be installed before data mounts.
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
