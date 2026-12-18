package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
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
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "config error: %v\n", err)
		return exitConfig
	}
	if !cfg.UI.Enabled {
		fmt.Fprintln(os.Stderr, "panel: the desktop panel is disabled (ui.enabled = false)")
		return exitFailure
	}

	info, err := resolveAgent(cfgPath, panelStartTimeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "panel: %v\n", err)
		return exitFailure
	}
	url := info.URL()
	if err := web.OpenBrowser(url); err != nil {
		fmt.Fprintf(os.Stderr, "panel: %v\n", err)
		fmt.Println(url)
		return exitFailure
	}
	fmt.Printf("panel opened at %s\n", panelAddr(info))
	return exitOK
}

// panelAddr is the panel's listening URL for the console, without the per-session
// token. It derives from RuntimeInfo.URL so the bound host and IPv6 bracketing
// have a single source.
func panelAddr(info *web.RuntimeInfo) string {
	url := info.URL()
	if i := strings.IndexByte(url, '?'); i >= 0 {
		url = url[:i]
	}
	return url
}

// resolveAgent returns the running agent's address, launching a new agent when
// none is alive. A stale runtime file (dead pid) is discarded first.
func resolveAgent(cfgPath string, timeout time.Duration) (*web.RuntimeInfo, error) {
	if info := web.LiveRuntime(); info != nil {
		return info, nil
	}
	_ = web.RemoveRuntime()
	if err := startAgentDetached(cfgPath); err != nil {
		return nil, fmt.Errorf("start agent: %w", err)
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		time.Sleep(150 * time.Millisecond)
		if info := web.LiveRuntime(); info != nil {
			return info, nil
		}
	}
	return nil, errors.New("agent did not publish a panel address in time")
}
