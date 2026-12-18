package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/web"
)

// panelStartTimeout bounds how long `ftpup panel` waits for a freshly launched
// agent to publish its runtime file.
const panelStartTimeout = 15 * time.Second

// cmdPanel opens the read-only panel in the default browser, starting the
// agent first when none is running.
func cmdPanel(args []string) int {
	fs := flag.NewFlagSet("panel", flag.ContinueOnError)
	cfgFlag := fs.String("config", "", "path to config file (default: auto-discover ftpup.toml)")
	if err := fs.Parse(args); err != nil {
		return exitConfig
	}
	if !notify.Supported() {
		fmt.Fprintln(os.Stderr, "panel: the desktop panel is not supported on this platform")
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

	info, err := resolveAgent(cfgPath, panelStartTimeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "panel: %v\n", err)
		return exitFailure
	}
	url := panelURL(info.Port, info.Token)
	if err := web.OpenBrowser(url); err != nil {
		fmt.Fprintf(os.Stderr, "panel: %v\n", err)
		fmt.Println(url)
		return exitFailure
	}
	fmt.Printf("panel opened at http://127.0.0.1:%d/\n", info.Port)
	return exitOK
}

// resolveAgent returns the running agent's address, launching a new agent when
// none is alive. A stale runtime file (dead pid) is discarded first.
func resolveAgent(cfgPath string, timeout time.Duration) (*web.RuntimeInfo, error) {
	if info := liveAgent(); info != nil {
		return info, nil
	}
	_ = web.RemoveRuntime()
	if err := startAgentDetached(cfgPath); err != nil {
		return nil, fmt.Errorf("start agent: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(150 * time.Millisecond)
		if info := liveAgent(); info != nil {
			return info, nil
		}
	}
	return nil, errors.New("agent did not publish a panel address in time")
}

func liveAgent() *web.RuntimeInfo {
	info, err := web.LoadRuntime()
	if err != nil || info.Token == "" || !web.ProcessAlive(info.PID) {
		return nil
	}
	return info
}

func panelURL(port int, token string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token)
}
