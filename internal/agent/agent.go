package agent

import (
	"context"
	"sync"
	"time"

	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/service"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/tray"
	"github.com/johngovr/ftpup/internal/web"
)

// Options wires an Agent. Store is the writable connection used for
// notification bookkeeping; Query is the read-only connection handed to the
// panel.
type Options struct {
	Store       *state.Store
	Query       *state.Store
	Display     notify.Displayer
	Log         Logger
	MinInterval time.Duration
	Listen      string
	Token       string
	Version     string
	Location    *time.Location
	// ConfigPath is the ftpup.toml the panel's 「配置」page reads and edits.
	ConfigPath string

	// NotificationsOnly turns the panel and tray off ([ui].enabled = false), so
	// the agent only delivers notifications. The zero value keeps the panel on,
	// matching earlier agents.
	NotificationsOnly bool
	// Tray shows the system tray icon and menu ([ui].tray). When no tray host
	// is available the agent keeps running without one.
	Tray bool
	// AutoOpen opens the panel in the default browser once it is listening
	// ([ui].open_browser).
	AutoOpen bool
	// LogDir is revealed by the tray's "open log directory" item.
	LogDir string

	// Control forwards functional-control commands to the daemon's local
	// control channel. When nil the panel reports control unavailable and the
	// tray's pause/resume items stay disabled.
	Control web.ControlClient

	// Service performs process-level control (start/stop) of the daemon
	// service. When nil the panel reports process control unavailable and
	// greys its service buttons out.
	Service service.Controller

	// OpenURL opens a URL in the desktop's default browser. It is a seam for
	// tests and defaults to web.OpenBrowser.
	OpenURL func(url string) error
	// OpenPath reveals a local path in the desktop's file manager. It defaults
	// to web.OpenPath.
	OpenPath func(path string) error
	// Runtime returns the running agent's panel address. It defaults to
	// web.LiveRuntime.
	Runtime func() *web.RuntimeInfo
}

// trayRunner is the subset of tray.Tray the agent drives: pump the platform
// message loop and remove the icon. It is an interface so the agent's degrade
// and shutdown paths can be tested with a fake tray.
type trayRunner interface {
	Run() error
	Close()
}

// newTray builds the platform tray. It is a variable so the agent's degrade
// path can be tested without a real desktop.
var newTray = func(actions tray.Actions, log tray.Logger) (trayRunner, error) {
	return tray.New(actions, log)
}

// Agent runs the desktop notification poller together with the read-only panel
// and, when available, the system tray. A panel or tray failure is logged and
// never stops notification delivery.
type Agent struct {
	opts   Options
	poller *Poller
	panel  *web.Server
	log    Logger
}

// New builds an agent, its panel and its tray actions.
func New(opts Options) (*Agent, error) {
	if opts.OpenURL == nil {
		opts.OpenURL = web.OpenBrowser
	}
	if opts.OpenPath == nil {
		opts.OpenPath = web.OpenPath
	}
	if opts.Runtime == nil {
		opts.Runtime = web.LiveRuntime
	}

	webOpts := web.Options{
		Store:      opts.Query,
		Location:   opts.Location,
		Token:      opts.Token,
		Version:    opts.Version,
		Listen:     opts.Listen,
		Log:        opts.Log,
		Control:    opts.Control,
		Service:    opts.Service,
		ConfigPath: opts.ConfigPath,
	}
	if opts.AutoOpen {
		webOpts.OnReady = func(url string) {
			if err := opts.OpenURL(url); err != nil {
				opts.Log.Warnf("open panel: %v", err)
			}
		}
	}
	var panel *web.Server
	if !opts.NotificationsOnly {
		p, err := web.New(webOpts)
		if err != nil {
			return nil, err
		}
		panel = p
	}
	return &Agent{
		opts:   opts,
		poller: NewPoller(opts.Store, opts.Display, opts.Log, opts.MinInterval),
		panel:  panel,
		log:    opts.Log,
	}, nil
}

// Run serves the panel, polls notifications and pumps the tray menu until ctx
// is cancelled. The tray's "quit" item cancels the same context the signals do,
// so stopping from the tray runs the normal shutdown path: the icon is removed,
// the runtime file is cleaned up and the single-instance lock is released.
func (a *Agent) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var wg sync.WaitGroup
	if a.panel != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := a.panel.Serve(ctx); err != nil {
				a.log.Errorf("panel stopped: %v", err)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := a.poller.Run(ctx); err != nil {
			a.log.Errorf("notification poller stopped: %v", err)
		}
	}()

	// The tray owns the platform message loop. Create and run it on this
	// goroutine (the process' main goroutine, which the zero-cgo systray
	// backend pins to its OS thread), and run the panel and poller above in
	// background goroutines so a tray never blocks them.
	if tr := a.startTray(cancel); tr != nil {
		go func() {
			<-ctx.Done()
			tr.Close()
		}()
		err := tr.Run()
		// Run returns once Close removes the icon; closing again guarantees
		// removal even if the message loop exited by itself.
		tr.Close()
		// If the message loop returned on its own (not via Close), the panel
		// and poller would otherwise wait on a context that never gets
		// cancelled. cancel is idempotent, so this is safe in both cases.
		cancel()
		if err != nil {
			a.log.Errorf("tray stopped: %v", err)
		}
	} else {
		<-ctx.Done()
	}
	wg.Wait()
	return nil
}

// actions builds the tray menu actions. quit stops the agent; Pause and Resume
// are wired to the control channel when one is configured, and stay disabled
// placeholders otherwise.
func (a *Agent) actions(quit func()) tray.Actions {
	act := tray.Actions{
		OpenPanel: a.openPanel,
		OpenLogs:  a.openLogs,
		Quit:      quit,
	}
	if a.opts.Control != nil {
		act.Pause = func() { a.control(control.Pause) }
		act.Resume = func() { a.control(control.Resume) }
	}
	return act
}

// controlTimeout bounds a tray-triggered control command.
const controlTimeout = 5 * time.Second

// control forwards one functional-control command and logs the outcome. A
// channel failure is only logged; it never stops the agent.
func (a *Agent) control(cmd control.Command) {
	ctx, cancel := context.WithTimeout(context.Background(), controlTimeout)
	defer cancel()
	resp, err := a.opts.Control.Do(ctx, cmd)
	switch {
	case err != nil:
		a.log.Warnf("control %s: %v", cmd, err)
	case !resp.OK:
		a.log.Warnf("control %s: %s", cmd, resp.Message)
	default:
		a.log.Infof("control %s: %s", cmd, resp.Message)
	}
}

// startTray shows the tray icon, or returns nil when the tray is disabled or
// the platform has no usable tray host.
func (a *Agent) startTray(quit func()) trayRunner {
	if !a.opts.Tray {
		return nil
	}
	tr, err := newTray(a.actions(quit), a.log)
	if err != nil {
		a.log.Warnf("tray unavailable; continuing without it: %v", err)
		return nil
	}
	return tr
}

// openPanel opens the running agent's panel in the default browser.
func (a *Agent) openPanel() {
	info := a.opts.Runtime()
	if info == nil {
		a.log.Warnf("open panel: no running agent address")
		return
	}
	if err := a.opts.OpenURL(info.URL()); err != nil {
		a.log.Warnf("open panel: %v", err)
	}
}

// openLogs reveals the log directory in the desktop's file manager.
func (a *Agent) openLogs() {
	if a.opts.LogDir == "" {
		a.log.Warnf("open log directory: no log directory configured")
		return
	}
	if err := a.opts.OpenPath(a.opts.LogDir); err != nil {
		a.log.Warnf("open log directory: %v", err)
	}
}
