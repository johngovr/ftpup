package agent

import (
	"context"
	"sync"
	"time"

	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/state"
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
}

// Agent runs the desktop notification poller together with the read-only
// panel. A panel failure is logged and never stops notification delivery.
type Agent struct {
	poller *Poller
	panel  *web.Server
	log    Logger
}

// New builds an agent and its panel.
func New(opts Options) (*Agent, error) {
	panel, err := web.New(web.Options{
		Store:    opts.Query,
		Location: opts.Location,
		Token:    opts.Token,
		Version:  opts.Version,
		Listen:   opts.Listen,
		Log:      opts.Log,
	})
	if err != nil {
		return nil, err
	}
	return &Agent{
		poller: NewPoller(opts.Store, opts.Display, opts.Log, opts.MinInterval),
		panel:  panel,
		log:    opts.Log,
	}, nil
}

// Run serves the panel and polls notifications until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := a.panel.Serve(ctx); err != nil {
			a.log.Errorf("panel stopped: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := a.poller.Run(ctx); err != nil {
			a.log.Errorf("notification poller stopped: %v", err)
		}
	}()
	wg.Wait()
	return nil
}
