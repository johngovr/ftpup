package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/control"
	"github.com/johngovr/ftpup/internal/mailer"
	"github.com/johngovr/ftpup/internal/notify"
	"github.com/johngovr/ftpup/internal/scanner"
	"github.com/johngovr/ftpup/internal/state"
	"github.com/johngovr/ftpup/internal/uploader"
)

// Logger is the subset of logging.Logger used by the app.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// Mailer sends batch summaries.
type Mailer interface {
	Send(batch mailer.Batch) error
}

// Clock allows deterministic time in tests.
type Clock interface {
	Now() time.Time
}

type realClock struct{ loc *time.Location }

func (c realClock) Now() time.Time {
	t := time.Now()
	if c.loc != nil {
		return t.In(c.loc)
	}
	return t
}

const (
	deleteTick = 10 * time.Second
	// idleTick is the report idle-flush poll interval. It bounds how late an
	// idle flush can fire and how often the "report idle wait" debug line
	// repeats while a batch is pending.
	idleTick      = 120 * time.Second
	mailRetryTick = 5 * time.Second
	historyTick   = 24 * time.Hour
	maxMailTries  = 5
	shutdownGrace = 30 * time.Second
)

var mailBackoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

// App wires the scanner, upload workers, delayed deletion and batch e-mail.
type App struct {
	// cfg is the running configuration. It is swapped atomically by Reload, so
	// worker goroutines (and the control channel's SecretStatus) can read it
	// concurrently without a data race; a Config is never mutated after it is
	// published. Always read it via config().
	cfg atomic.Pointer[config.Config]
	// configPath is the file the daemon started with, set once before Run via
	// SetConfigPath. Reload rereads exactly this file so the relative-path
	// semantics Load derives from the file's directory are preserved.
	configPath string

	store   *state.Store
	factory uploader.Factory
	mail    Mailer
	log     Logger
	clock   Clock
	scan    *scanner.Scanner

	// control carries functional-control commands from other goroutines into
	// the Run loop, which owns the accept/pause decision. It is buffered so a
	// caller never blocks on a full queue.
	control chan command

	mu            sync.Mutex
	warnings      []string
	lastDeleteTry map[string]time.Time
	running       bool
	paused        bool

	// The fields below back the status snapshot the control channel serves.
	// They are all in-memory only and never touch the state database.
	//
	// active tracks the files a worker is uploading right now.
	active map[string]bool
	// queues points at the Run loop's waiting channels so a status query can
	// report queue depth without disturbing the loop; it is nil while Run is
	// not live.
	queues *runQueues
	// connected and reconnects describe the remote connection's health.
	connected  bool
	reconnects int
}

// runQueues names the Run loop's waiting queues so the status snapshot can read
// their depth. Reading len of a live channel from another goroutine is safe.
type runQueues struct {
	eligible chan string
	jobs     chan string
}

// command is a functional-control instruction delivered to the Run loop.
type command int

const (
	commandPause command = iota
	commandResume
	commandRetryNow
	commandFlushNow
)

func New(cfg *config.Config, store *state.Store, factory uploader.Factory, mail Mailer, log Logger) *App {
	a := &App{
		store:         store,
		factory:       factory,
		mail:          mail,
		log:           log,
		clock:         realClock{loc: cfg.General.Location},
		lastDeleteTry: make(map[string]time.Time),
		control:       make(chan command, 8),
		active:        make(map[string]bool),
	}
	a.cfg.Store(cfg)
	a.scan = scanner.New(scanner.Config{
		Dirs:              cfg.Watch.Roots(),
		Recursive:         cfg.Watch.Recursive,
		Depth:             cfg.Watch.Depth,
		IgnorePatterns:    cfg.Watch.IgnorePatterns,
		IncludeExtensions: cfg.Watch.IncludeExtensions,
		Stability:         cfg.Watch.Stability(),
		MinAge:            cfg.Watch.MinAge(),
		ScanInterval:      cfg.Watch.ScanInterval(),
		IncludeExisting:   cfg.Watch.IncludeExisting,
		IgnoreZeroByte:    cfg.Watch.IgnoreZeroByte,
		FailedDir:         cfg.Remote.FailedDir,
		UseFSNotify:       true,
	}, nil, log)
	a.log.Debugf("startup summary roots=%d recursive=%t concurrency=%d delete=%t delete_after=%s retries=%d retry_backoff=%d log_level=%s",
		len(cfg.Watch.Roots()), cfg.Watch.Recursive, cfg.Remote.Concurrency, cfg.Delete.Enabled,
		cfg.Delete.AfterUpload.D(), cfg.Remote.Retries, len(cfg.Remote.RetryBackoffDurations), cfg.General.LogLevel)
	a.log.Debugf("startup paths state_db=%s failed_dir=%s report_batch=%d report_idle=%s",
		cfg.General.StateDB, cfg.Remote.FailedDir, cfg.Report.BatchSize, cfg.Report.IdleFlush.D())
	return a
}

// SetClock replaces the clock (tests only).
func (a *App) SetClock(c Clock) { a.clock = c }

// config returns the current in-memory configuration. Reload swaps it
// atomically, so a reader always observes a whole, validated Config.
func (a *App) config() *config.Config { return a.cfg.Load() }

// SetConfigPath records the config file the daemon started with so Reload can
// reread exactly that file. It is called once, before Run, by the run command.
func (a *App) SetConfigPath(path string) { a.configPath = path }

// Reload rereads the config file the daemon started with, validates it and
// replaces the in-memory configuration. It deliberately does not rebuild the
// objects snapshotted at construction — scanner, connection factory, logger,
// mailer and control server — so fields those objects baked in (watch.*, remote
// connection settings, remote.concurrency, report.delivery, smtp.*, general.*,
// control.enabled) are reported as needing a restart instead of being applied.
//
// A read or validation failure returns an error and leaves the running config
// untouched. The result lists, by dotted config key, the fields that applied
// immediately (hot) and those that need a daemon restart (daemon-restart); agent
// and no-op fields are neither, since the daemon does not drive them. The panel
// presents the agent-restart and no-op tiers itself from the config schema, so
// the wire payload stays a faithful report of what the daemon actually did.
//
// watch.* is daemon-restart, but Reload replaces the whole in-memory config
// while the scanner keeps the roots it was built with. Path mapping
// (remotePathIn / archiveRelative) reads a.config().Watch.Roots() live, so it
// immediately sees the new roots while scanning still uses the old ones: a
// watch.* change is half-applied until the daemon restarts. That is the
// documented "replace the config, do not rebuild the snapshotted objects"
// semantics, not a bug, and the panel marks watch.* daemon-restart.
func (a *App) Reload() (control.ReloadResult, error) {
	if a.configPath == "" {
		return control.ReloadResult{}, errors.New("config path is not set; cannot reload")
	}
	newCfg, err := config.Load(a.configPath)
	if err != nil {
		return control.ReloadResult{}, fmt.Errorf("reload %s: %w", a.configPath, err)
	}

	// watch.* is a daemon-restart field and the scanner is not rebuilt, so a
	// missing watch root is a soft warning here, matching the config module's
	// "warn, don't fail" stance for filesystem facts. Resolved roots are still
	// applied so hot fields that derive a remote path keep the startup layout.
	roots, ignored, rerr := newCfg.ResolveWatchRoots()
	for _, it := range ignored {
		a.log.Warnf("reload: ignoring watch root %q: %s", it.Value, it.Reason)
	}
	if rerr != nil {
		a.log.Warnf("reload: %v; keeping configured watch roots", rerr)
	} else {
		newCfg.ApplyWatchRoots(roots)
	}

	old := a.config()
	res := reloadDiff(old, newCfg)
	a.cfg.Store(newCfg)
	a.log.Infof("config reloaded from %s: applied=%v restart_required=%v",
		a.configPath, res.Applied, res.RestartRequired)
	return res, nil
}

// reloadDiff classifies the fields whose displayed value changed between two
// configurations by their schema tier. It walks config.Describe, the schema's
// single source of truth, instead of a hand-written field list, so the result
// cannot drift from the tiers the panel shows.
func reloadDiff(old, new *config.Config) control.ReloadResult {
	oldValues := make(map[string]string)
	for _, sec := range config.Describe(old) {
		for _, f := range sec.Fields {
			oldValues[f.Key] = f.Value
		}
	}
	res := control.ReloadResult{Applied: []string{}, RestartRequired: []string{}}
	for _, sec := range config.Describe(new) {
		for _, f := range sec.Fields {
			if f.Value == oldValues[f.Key] {
				continue
			}
			switch f.Tier {
			case config.TierHot:
				res.Applied = append(res.Applied, f.Key)
			case config.TierDaemonRestart:
				res.RestartRequired = append(res.RestartRequired, f.Key)
			}
		}
	}
	return res
}

// Scanner exposes the scanner for tests and rearming.
func (a *App) Scanner() *scanner.Scanner { return a.scan }

// Pause stops the daemon from accepting new uploads. Uploads already in flight
// finish; nothing is aborted mid-transfer, so a pause leaves no half-written
// upload or orphan temporary file behind. It matches the SIGTERM shutdown
// semantics for in-flight work.
func (a *App) Pause() error { return a.enqueue(commandPause) }

// Resume restarts accepting new uploads after a Pause.
func (a *App) Resume() error { return a.enqueue(commandResume) }

// RetryNow asks the daemon to scan for eligible files immediately instead of
// waiting for the next scan interval.
func (a *App) RetryNow() error { return a.enqueue(commandRetryNow) }

// FlushNow sends the pending report batch immediately, like an early idle
// flush. It never drops pending results.
func (a *App) FlushNow() error { return a.enqueue(commandFlushNow) }

// Paused reports whether the daemon is currently accepting new uploads.
func (a *App) Paused() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.paused
}

func (a *App) setPaused(v bool) {
	a.mu.Lock()
	a.paused = v
	a.mu.Unlock()
}

// Snapshot returns the daemon's live runtime state for the control channel's
// status command: in-flight uploads, queue depth and connection health. It
// reads in-memory counters only, so querying it cannot affect uploads, deletes
// or batch delivery.
func (a *App) Snapshot() control.Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()

	snap := control.Snapshot{
		Paused:     a.paused,
		InFlight:   len(a.active),
		Files:      make([]string, 0, len(a.active)),
		Connected:  a.connected,
		Reconnects: a.reconnects,
	}
	for p := range a.active {
		snap.Files = append(snap.Files, p)
	}
	sort.Strings(snap.Files)
	if a.queues != nil {
		snap.Queued = len(a.queues.eligible) + len(a.queues.jobs)
	}
	return snap
}

// SecretStatus reports whether each secret-bearing environment variable the
// daemon reads is set. It reads the process environment only, so querying it
// never touches the state database, uploads, deletes or batch delivery, and it
// never reveals a secret value.
func (a *App) SecretStatus() control.SecretStatus {
	fields := make(map[string]bool)
	for _, v := range a.config().SecretVariables() {
		fields[v.Field] = os.Getenv(v.Name) != ""
	}
	return control.SecretStatus{Fields: fields}
}

// beginUpload and endUpload track files a worker is transferring so the status
// snapshot can name them.
func (a *App) beginUpload(p string) {
	a.mu.Lock()
	a.active[p] = true
	a.mu.Unlock()
}

func (a *App) endUpload(p string) {
	a.mu.Lock()
	delete(a.active, p)
	a.mu.Unlock()
}

// noteConnected and noteConnectionDrop record the remote connection's health as
// transfers complete: a drop is counted and marks the daemon disconnected until
// the next transfer succeeds.
func (a *App) noteConnected() {
	a.mu.Lock()
	a.connected = true
	a.mu.Unlock()
}

func (a *App) noteConnectionDrop() {
	a.mu.Lock()
	a.connected = false
	a.reconnects++
	a.mu.Unlock()
}

// handleCommand applies one functional-control command. It runs on the Run
// loop, so it can safely call flush, which touches the loop's report state.
func (a *App) handleCommand(cmd command, flush func()) {
	switch cmd {
	case commandPause:
		if !a.Paused() {
			a.setPaused(true)
			a.log.Infof("transfers paused; in-flight uploads will finish")
		}
	case commandResume:
		if a.Paused() {
			a.setPaused(false)
			a.log.Infof("transfers resumed")
		}
	case commandRetryNow:
		a.log.Debugf("control retry-now: scanning immediately")
		a.scan.ScanNow()
	case commandFlushNow:
		a.log.Debugf("control flush-now: flushing the pending report")
		flush()
	}
}

// enqueue hands a control command to the Run loop. It reports an error when
// the daemon is not running rather than pretending the command was applied.
func (a *App) enqueue(cmd command) error {
	a.mu.Lock()
	running := a.running
	a.mu.Unlock()
	if !running {
		return errors.New("daemon is not running")
	}
	select {
	case a.control <- cmd:
		return nil
	default:
		return errors.New("control queue is full")
	}
}

type result struct {
	path       string
	item       state.ReportItem
	moveFailed bool
	aborted    bool
	reconnect  bool
}

// Run starts the daemon and blocks until ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	a.recover()

	a.mu.Lock()
	a.running = true
	a.paused = false
	a.connected = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.running = false
		a.queues = nil
		a.mu.Unlock()
	}()

	hardCtx, hardCancel := context.WithCancel(context.Background())
	defer hardCancel()

	eligible := make(chan string, 1024)
	jobs := make(chan string, 1024)
	results := make(chan result, 1024)
	a.mu.Lock()
	a.queues = &runQueues{eligible: eligible, jobs: jobs}
	a.mu.Unlock()

	var scanWG sync.WaitGroup
	scanWG.Add(1)
	go func() {
		defer scanWG.Done()
		_ = a.scan.Run(ctx, eligible)
	}()

	var workerWG sync.WaitGroup
	for i := 0; i < a.config().Remote.Concurrency; i++ {
		workerWG.Add(1)
		go a.worker(hardCtx, jobs, results, &workerWG)
	}

	mailReqs := make(chan mailer.Batch, 1)
	mailResults := make(chan error, 1)
	go a.mailWorker(mailReqs, mailResults)

	deleteTicker := time.NewTicker(deleteTick)
	defer deleteTicker.Stop()
	idleTicker := time.NewTicker(idleTick)
	defer idleTicker.Stop()
	mailTicker := time.NewTicker(mailRetryTick)
	defer mailTicker.Stop()
	historyTicker := time.NewTicker(historyTick)
	defer historyTicker.Stop()

	inflight := make(map[string]bool)
	lastActivity := a.clock.Now()
	pendingMail := false
	mailAttempts := 0
	var pendingMaxID int64
	var inFlightBatch mailer.Batch
	var mailRetryAt time.Time
	shutdown := false

	triggerMail := func() {
		if pendingMail {
			return
		}
		items, err := a.store.PendingReport()
		if err != nil {
			a.log.Errorf("load pending report: %v", err)
			return
		}
		if len(items) == 0 {
			return
		}
		// A file can appear in several runs before a batch flush; keep
		// only the newest record per path in the report.
		before := len(items)
		items = dedupePendingReport(items)
		if len(items) != before {
			a.log.Debugf("report dedupe before=%d after=%d", before, len(items))
		}
		seq, err := a.store.BatchSeq()
		if err != nil {
			a.log.Errorf("load batch seq: %v", err)
			return
		}
		deletes, err := a.store.PendingDeletes()
		if err != nil {
			a.log.Errorf("load pending deletes: %v", err)
			return
		}
		mailAttempts++
		cfg := a.config()
		batch := mailer.Batch{
			Seq:           seq + 1,
			Items:         items,
			Warnings:      a.warningSnapshot(),
			PendingDelete: len(deletes),
			RemoteURL:     cfg.RemoteURL(),
			CSV:           cfg.Report.CSVAttachment,
		}
		a.log.Debugf("report build batch seq=%d items=%d deletes=%d warnings=%d", batch.Seq, len(items), len(deletes), len(batch.Warnings))
		select {
		case mailReqs <- batch:
			pendingMail = true
			pendingMaxID = items[len(items)-1].ID
			inFlightBatch = batch
			a.log.Debugf("report queued seq=%d", batch.Seq)
		default:
			a.log.Debugf("report deferred: mail channel busy")
			mailAttempts--
		}
	}

	a.processDeletes(a.clock.Now())
	a.pruneHistory()
	cfg := a.config()
	pendingAtStart := a.pendingReportLen()
	a.log.Debugf("report pending at startup count=%d batch_size=%d", pendingAtStart, cfg.Report.BatchSize)
	if pendingAtStart >= cfg.Report.BatchSize {
		a.log.Debugf("report batch threshold reached pending=%d batch_size=%d", pendingAtStart, cfg.Report.BatchSize)
		triggerMail()
	}

	for !shutdown {
		// While paused the accept case is disabled entirely, so the scanner's
		// emit blocks in its own goroutine and no eligible file is lost: it is
		// delivered as soon as the daemon resumes.
		var eligibleCh chan string
		if !a.Paused() {
			eligibleCh = eligible
		}
		select {
		case <-ctx.Done():
			shutdown = true
		case cmd := <-a.control:
			a.handleCommand(cmd, triggerMail)
		case p := <-eligibleCh:
			if inflight[p] {
				continue
			}
			inflight[p] = true
			select {
			case jobs <- p:
			default:
				delete(inflight, p)
			}
		case r := <-results:
			delete(inflight, r.path)
			a.handleResult(r)
			lastActivity = a.clock.Now()
			cfg := a.config()
			if n := a.pendingReportLen(); n >= cfg.Report.BatchSize {
				a.log.Debugf("report batch threshold reached pending=%d batch_size=%d", n, cfg.Report.BatchSize)
				triggerMail()
			}
		case <-deleteTicker.C:
			a.processDeletes(a.clock.Now())
		case <-idleTicker.C:
			if n := a.pendingReportLen(); n > 0 {
				idle := a.clock.Now().Sub(lastActivity)
				threshold := a.config().Report.IdleFlush.D()
				if idle >= threshold {
					a.log.Debugf("report idle flush triggered after=%s threshold=%s pending=%d", idle.Round(time.Second), threshold, n)
					triggerMail()
				} else {
					a.log.Debugf("report idle wait idle=%s threshold=%s pending=%d", idle.Round(time.Second), threshold, n)
				}
			}
			a.processDeletes(a.clock.Now())
		case <-historyTicker.C:
			a.pruneHistory()
		case <-mailTicker.C:
			if !pendingMail && mailAttempts > 0 && !mailRetryAt.IsZero() &&
				!a.clock.Now().Before(mailRetryAt) {
				mailRetryAt = time.Time{}
				triggerMail()
			}
		case err := <-mailResults:
			pendingMail = false
			if err == nil {
				seq, cerr := a.store.CompleteBatch(pendingMaxID)
				if cerr != nil {
					a.log.Errorf("complete batch: %v", cerr)
				} else {
					a.clearWarnings()
					mailAttempts = 0
					pendingMaxID = 0
					mailRetryAt = time.Time{}
					a.log.Infof("batch #%d sent", seq)
					a.emitBatchNotification(seq, inFlightBatch.Items, inFlightBatch.PendingDelete)
					inFlightBatch = mailer.Batch{}
				}
			} else {
				a.log.Warnf("batch mail failed (attempt %d/%d): %v", mailAttempts, maxMailTries, err)
				if mailAttempts < maxMailTries {
					idx := mailAttempts - 1
					if idx >= len(mailBackoff) {
						idx = len(mailBackoff) - 1
					}
					if idx < 0 {
						idx = 0
					}
					mailRetryAt = a.clock.Now().Add(mailBackoff[idx])
					a.log.Debugf("report retry scheduled at=%s attempt=%d/%d", mailRetryAt.Format(time.RFC3339), mailAttempts, maxMailTries)
				} else {
					a.log.Errorf("giving up on batch mail after %d attempts; will merge into a later batch", maxMailTries)
					mailAttempts = 0
					mailRetryAt = time.Time{}
				}
			}
		}
	}

	a.shutdown(ctx, hardCancel, jobs, &scanWG, &workerWG, results, mailReqs, mailResults,
		&pendingMail, &pendingMaxID, &inFlightBatch)
	return nil
}

func (a *App) shutdown(ctx context.Context, hardCancel context.CancelFunc, jobs chan string,
	scanWG, workerWG *sync.WaitGroup, results chan result,
	mailReqs chan mailer.Batch, mailResults chan error, pendingMail *bool, pendingMaxID *int64,
	inFlightBatch *mailer.Batch) {

	// One snapshot for the whole shutdown flush so its decision and the batch
	// it builds come from the same config generation.
	cfg := a.config()
	a.log.Debugf("shutdown begin: stop accepting jobs")
	close(jobs)

	// Drain results so workers never block on a full channel while the main
	// loop is no longer reading it.
	drainStop := make(chan struct{})
	go func() {
		for {
			select {
			case <-results:
			case <-drainStop:
				return
			}
		}
	}()

	done := make(chan struct{})
	go func() { workerWG.Wait(); close(done) }()
	a.log.Debugf("shutdown: waiting for in-flight workers (grace=%s)", shutdownGrace)
	select {
	case <-done:
	case <-time.After(shutdownGrace):
		a.log.Warnf("in-flight uploads did not finish within %s; aborting", shutdownGrace)
		hardCancel()
		<-done
	}
	close(drainStop)
	scanWG.Wait()
	a.log.Debugf("shutdown: workers drained")

	if cfg.Report.FlushOnShutdown {
		if *pendingMail {
			a.log.Debugf("shutdown flush: waiting for in-flight batch")
			select {
			case err := <-mailResults:
				*pendingMail = false
				if err == nil {
					seq, cerr := a.store.CompleteBatch(*pendingMaxID)
					if cerr != nil {
						a.log.Errorf("complete batch: %v", cerr)
					} else {
						a.emitBatchNotification(seq, inFlightBatch.Items, inFlightBatch.PendingDelete)
						*inFlightBatch = mailer.Batch{}
						a.clearWarnings()
					}
				}
			case <-time.After(10 * time.Second):
			}
		}
		items, err := a.store.PendingReport()
		if err != nil {
			a.log.Errorf("load pending report: %v", err)
		} else if len(items) > 0 {
			a.log.Debugf("shutdown flush begin pending=%d", len(items))
			seq, serr := a.store.BatchSeq()
			deletes, derr := a.store.PendingDeletes()
			switch {
			case serr != nil:
				a.log.Errorf("load batch seq: %v", serr)
			case derr != nil:
				a.log.Errorf("load pending deletes: %v", derr)
			default:
				batch := mailer.Batch{
					Seq:           seq + 1,
					Items:         items,
					Warnings:      a.warningSnapshot(),
					PendingDelete: len(deletes),
					RemoteURL:     cfg.RemoteURL(),
					CSV:           cfg.Report.CSVAttachment,
				}
				if err := a.mail.Send(batch); err != nil {
					a.log.Errorf("final batch mail failed: %v", err)
				} else {
					seq, cerr := a.store.CompleteBatch(items[len(items)-1].ID)
					if cerr != nil {
						a.log.Errorf("complete batch: %v", cerr)
					} else {
						a.emitBatchNotification(seq, batch.Items, batch.PendingDelete)
						a.clearWarnings()
						a.log.Debugf("shutdown flush done items=%d", len(items))
					}
				}
			}
		}
	}
	a.log.Infof("shutdown complete")
}

func (a *App) mailWorker(reqs <-chan mailer.Batch, results chan<- error) {
	for b := range reqs {
		a.log.Debugf("report send begin seq=%d items=%d", b.Seq, len(b.Items))
		started := time.Now()
		err := a.mail.Send(b)
		a.log.Debugf("report send done seq=%d err=%v elapsed=%s", b.Seq, err, time.Since(started).Round(time.Millisecond))
		results <- err
	}
}

func (a *App) worker(ctx context.Context, jobs <-chan string, results chan<- result, wg *sync.WaitGroup) {
	defer wg.Done()
	t, err := a.factory()
	if err != nil {
		a.log.Errorf("create target: %v", err)
	}
	for {
		select {
		case <-ctx.Done():
			a.log.Debugf("worker exit on context cancel; closing target")
			if t != nil {
				_ = t.Close()
			}
			return
		case p, ok := <-jobs:
			if !ok {
				a.log.Debugf("worker exit on closed job channel; closing target")
				if t != nil {
					_ = t.Close()
				}
				return
			}
			if t == nil {
				t, err = a.factory()
				if err != nil {
					a.log.Errorf("create target: %v", err)
					results <- result{path: p, moveFailed: true}
					continue
				}
			}
			a.beginUpload(p)
			r := a.process(ctx, t, p)
			a.endUpload(p)
			if r.reconnect {
				a.noteConnectionDrop()
				if t != nil {
					a.log.Debugf("reconnect: closing target after %s", p)
					_ = t.Close()
					t = nil
				}
			} else {
				a.noteConnected()
			}
			results <- r
		}
	}
}

func (a *App) process(ctx context.Context, t uploader.Target, local string) result {
	// One snapshot for the whole upload decision so a concurrent Reload cannot
	// mix a retry count from one config with a backoff or base path from the
	// next.
	cfg := a.config()
	info, err := os.Stat(local)
	if err != nil {
		// File vanished before upload; nothing to report.
		a.log.Debugf("skip local=%s: file vanished before upload (%v)", local, err)
		return result{path: local}
	}
	start := a.clock.Now()
	remote := a.remotePathIn(cfg, local)
	a.log.Debugf("process start local=%s size=%d mtime=%s remote=%s",
		local, info.Size(), info.ModTime().Format(time.RFC3339), remote)
	var status state.Status
	var lastErr error
	attempts := 0

	for attempts <= cfg.Remote.Retries {
		if attempts > 0 {
			idx := attempts - 1
			if idx >= len(cfg.Remote.RetryBackoffDurations) {
				idx = len(cfg.Remote.RetryBackoffDurations) - 1
			}
			delay := cfg.Remote.RetryBackoffDurations[idx]
			a.log.Debugf("retry %s in %s (attempt %d/%d)", local, delay, attempts+1, cfg.Remote.Retries+1)
			if !sleepCtx(ctx, delay) {
				a.log.Debugf("retry backoff interrupted local=%s; abandon", local)
				return result{path: local, aborted: true}
			}
		}
		attempts++
		a.log.Debugf("upload attempt begin local=%s remote=%s attempt=%d/%d", local, remote, attempts, cfg.Remote.Retries+1)
		status, lastErr = a.attempt(ctx, cfg, t, local, remote, info)
		if lastErr == nil {
			break
		}
		if ctx.Err() != nil {
			a.log.Debugf("upload interrupted local=%s attempt=%d reason=%v", local, attempts, ctx.Err())
			return result{path: local, aborted: true}
		}
		a.log.Warnf("upload %s attempt %d/%d failed: %v", local, attempts, cfg.Remote.Retries+1, lastErr)
	}

	if lastErr == nil {
		a.log.Debugf("process done local=%s status=%s attempts=%d elapsed=%s",
			local, status, attempts, a.clock.Now().Sub(start).Round(time.Millisecond))
		return result{
			path: local,
			item: state.ReportItem{
				Path:       local,
				FileName:   filepath.Base(local),
				Size:       info.Size(),
				ModTime:    info.ModTime(),
				Status:     status,
				RemotePath: remote,
				Target:     cfg.RemoteURL(),
				StartedAt:  start,
				FinishedAt: a.clock.Now(),
				Attempts:   attempts,
			},
		}
	}

	a.log.Debugf("process failed local=%s attempts=%d elapsed=%s error=%v",
		local, attempts, a.clock.Now().Sub(start).Round(time.Millisecond), lastErr)
	dest, moveErr := a.moveToFailed(cfg, local)
	if moveErr != nil {
		a.log.Errorf("failed to move %s to failed dir: %v; leaving in place", local, moveErr)
		return result{path: local, moveFailed: true, reconnect: true}
	}
	a.log.Errorf("giving up on %s after %d attempts; moved to %s", local, attempts, dest)
	return result{
		path: local,
		item: state.ReportItem{
			Path:       local,
			FileName:   filepath.Base(local),
			Size:       info.Size(),
			ModTime:    info.ModTime(),
			Status:     state.StatusFailed,
			RemotePath: remote,
			Target:     cfg.RemoteURL(),
			StartedAt:  start,
			FinishedAt: a.clock.Now(),
			Attempts:   attempts,
			Error:      lastErr.Error(),
		},
		reconnect: true,
	}
}

func (a *App) attempt(ctx context.Context, cfg *config.Config, t uploader.Target, local, remote string, info os.FileInfo) (state.Status, error) {
	rf, err := t.Stat(ctx, remote)
	if err == nil {
		sameSize := rf.Size == info.Size()
		sameTime := !rf.ModTime.IsZero() &&
			absDuration(rf.ModTime.Sub(info.ModTime())) <= cfg.Remote.MTIMETolerance()
		a.log.Debugf("remote stat %s: size=%d mtime=%s (local size=%d mtime=%s dt=%s)",
			remote, rf.Size, rf.ModTime.Format(time.RFC3339), info.Size(), info.ModTime().Format(time.RFC3339),
			rf.ModTime.Sub(info.ModTime()).Round(time.Millisecond))
		if sameSize && sameTime {
			a.log.Debugf("remote %s: same size/mtime; skipped_same", remote)
			return state.StatusSkippedSame, nil
		}
		if cfg.Remote.ExistPolicy == "skip" {
			a.log.Debugf("remote %s: exists; skipped_exists", remote)
			return state.StatusSkippedExists, nil
		}
		a.log.Debugf("remote %s: differs; overwrite", remote)
		if err := a.upload(ctx, cfg, t, local, remote, info.Size()); err != nil {
			return "", err
		}
		return state.StatusOverwritten, nil
	}
	if !errors.Is(err, uploader.ErrNotExist) {
		a.log.Debugf("remote stat %s failed: %v", remote, err)
		return "", err
	}
	a.log.Debugf("remote %s: not found; upload as new", remote)
	if err := a.upload(ctx, cfg, t, local, remote, info.Size()); err != nil {
		return "", err
	}
	return state.StatusOK, nil
}

func (a *App) upload(ctx context.Context, cfg *config.Config, t uploader.Target, local, remote string, size int64) error {
	a.log.Debugf("upload begin local=%s remote=%s size=%d atomic=%t stall=%s",
		local, remote, size, cfg.Remote.AtomicUpload, cfg.Remote.StallTimeout())
	return t.Upload(ctx, local, remote, uploader.UploadOptions{
		Size:         size,
		Atomic:       cfg.Remote.AtomicUpload,
		StallTimeout: cfg.Remote.StallTimeout(),
	})
}

func (a *App) handleResult(r result) {
	if r.aborted {
		a.log.Debugf("result aborted local=%s; dropped", r.path)
		return
	}
	if r.moveFailed {
		a.log.Debugf("rearm local=%s reason=move to failed dir failed", r.path)
		a.scan.Rearm(r.path)
		return
	}
	if r.item.Path == "" {
		return
	}
	// One snapshot for the delete decision and the notification that follows,
	// so both use the same config generation.
	cfg := a.config()
	var deleteAt *time.Time
	if cfg.Delete.Enabled {
		switch r.item.Status {
		case state.StatusOK, state.StatusOverwritten, state.StatusSkippedSame:
			// Only delete when the remote copy is known to be our content.
			t := a.clock.Now()
			deleteAt = &t
		}
	}
	if deleteAt != nil {
		a.log.Debugf("schedule delete local=%s delete_at=%s after=%s",
			r.item.Path, deleteAt.Format(time.RFC3339), cfg.Delete.AfterUpload.D())
	}
	if err := a.store.RecordResult(r.item, deleteAt); err != nil {
		a.log.Errorf("record result for %s: %v", r.item.Path, err)
		a.log.Debugf("rearm local=%s reason=record result failed", r.item.Path)
		a.scan.Rearm(r.path)
	} else {
		a.emitFileNotification(cfg, r.item)
		a.log.Debugf("record result local=%s status=%s delete_scheduled=%t",
			r.item.Path, r.item.Status, deleteAt != nil)
	}
}

// emitFileNotification records a per-file notification event. Notifications are
// a side channel: a failure here never affects the upload outcome. cfg is the
// caller's snapshot so the event decision matches the rest of the operation.
func (a *App) emitFileNotification(cfg *config.Config, item state.ReportItem) {
	if !cfg.Notify.WantsEvent(state.NotificationFile) {
		return
	}
	if notify.IsSkipped(item.Status) && !cfg.Notify.IncludeSkipped {
		return
	}
	n := notify.NewFileEvent(item, a.clock.Now())
	if err := a.store.AddNotification(n); err != nil {
		a.log.Warnf("record file notification for %s: %v", item.Path, err)
	}
}

// emitBatchNotification records the summary event for a sent batch.
func (a *App) emitBatchNotification(seq int, items []state.ReportItem, pendingDelete int) {
	if !a.config().Notify.WantsEvent(state.NotificationBatch) {
		return
	}
	n := notify.NewBatchEvent(seq, items, pendingDelete, a.clock.Now())
	if err := a.store.AddNotification(n); err != nil {
		a.log.Warnf("record batch notification #%d: %v", seq, err)
	}
}

// remotePath maps a local file to its remote path using the current config. It
// is the read-only entry point; callers inside one upload decision use
// remotePathIn with their own snapshot.
func (a *App) remotePath(local string) string {
	return a.remotePathIn(a.config(), local)
}

// remotePathIn maps a local file to its remote path under one config snapshot,
// so a single decision cannot mix a preserve flag from one generation with a
// base path from another.
func (a *App) remotePathIn(cfg *config.Config, local string) string {
	if !cfg.Remote.PreserveRelativePath {
		return path.Join(cfg.Remote.BasePath, filepath.Base(local))
	}
	return path.Join(cfg.Remote.BasePath, filepath.ToSlash(a.relativeToRoot(cfg, local)))
}

// archiveRelative returns the path a failed file keeps under failed_dir. It
// mirrors the upload layout: the relative subpath is preserved only when
// preserve_relative_path is on, otherwise the file is archived by name so the
// archive matches where the upload would have landed.
func (a *App) archiveRelative(cfg *config.Config, local string) string {
	if !cfg.Remote.PreserveRelativePath {
		return filepath.Base(local)
	}
	return a.relativeToRoot(cfg, local)
}

// relativeToRoot returns local's path relative to the watch root that contains
// it. When no root contains local, it falls back to the base name so callers
// never produce escaping paths such as "../x".
func (a *App) relativeToRoot(cfg *config.Config, local string) string {
	for _, root := range cfg.Watch.Roots() {
		rel, err := filepath.Rel(root, local)
		if err != nil {
			continue
		}
		if rel == "." {
			return filepath.Base(local)
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		return rel
	}
	return filepath.Base(local)
}

func (a *App) moveToFailed(cfg *config.Config, local string) (string, error) {
	rel := a.archiveRelative(cfg, local)
	dest := filepath.Join(cfg.Remote.FailedDir, rel)
	a.log.Debugf("move to failed begin src=%s dest=%s", local, dest)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		a.log.Debugf("move to failed: mkdir %s failed: %v", filepath.Dir(dest), err)
		return "", err
	}
	if _, err := os.Stat(dest); err == nil {
		ext := filepath.Ext(dest)
		base := strings.TrimSuffix(dest, ext)
		dest = fmt.Sprintf("%s.%s%s", base, a.clock.Now().Format("20060102-150405"), ext)
		a.log.Debugf("move to failed: destination exists; rename target to %s", dest)
	}
	if err := os.Rename(local, dest); err != nil {
		a.log.Debugf("rename %s -> %s failed (%v); fallback copy", local, dest, err)
		if cerr := copyFile(local, dest); cerr != nil {
			return "", cerr
		}
		a.log.Debugf("copy fallback done %s -> %s", local, dest)
		if rerr := os.Remove(local); rerr != nil {
			return "", rerr
		}
		a.log.Debugf("remove source after copy %s", local)
	} else {
		a.log.Debugf("rename ok %s -> %s", local, dest)
	}
	a.log.Debugf("move to failed done src=%s dest=%s", local, dest)
	return dest, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

func (a *App) processDeletes(now time.Time) {
	// One snapshot for the whole delete pass so the enable switch, the age
	// threshold and the retry interval cannot come from two generations.
	cfg := a.config()
	if !cfg.Delete.Enabled {
		return
	}
	pending, err := a.store.PendingDeletes()
	if err != nil {
		a.log.Errorf("load pending deletes: %v", err)
		return
	}
	for _, pd := range pending {
		if now.Sub(pd.UploadedAt) < cfg.Delete.AfterUpload.D() {
			continue
		}
		if last, ok := a.lastDeleteTry[pd.Path]; ok &&
			now.Sub(last) < cfg.Delete.RetryInterval.D() {
			continue
		}
		if _, err := os.Stat(pd.Path); err != nil {
			if os.IsNotExist(err) {
				a.log.Debugf("delete skip local=%s: already gone; drop pending record", pd.Path)
				if derr := a.store.RemovePendingDelete(pd.Path); derr != nil {
					a.log.Errorf("remove pending delete %s: %v", pd.Path, derr)
					continue
				}
				delete(a.lastDeleteTry, pd.Path)
			}
			continue
		}
		a.log.Debugf("delete due local=%s uploaded_at=%s waited=%s attempts=%d",
			pd.Path, pd.UploadedAt.Format(time.RFC3339), now.Sub(pd.UploadedAt).Round(time.Second), pd.Attempts)
		a.log.Debugf("delete begin local=%s", pd.Path)
		started := time.Now()
		if err := os.Remove(pd.Path); err != nil {
			a.lastDeleteTry[pd.Path] = now
			if ierr := a.store.IncrementDeleteAttempts(pd.Path); ierr != nil {
				a.log.Errorf("increment delete attempts %s: %v", pd.Path, ierr)
			}
			a.log.Debugf("delete retry local=%s in=%s attempts=%d", pd.Path, cfg.Delete.RetryInterval.D(), pd.Attempts+1)
			a.addWarning(fmt.Sprintf("删除失败 %s: %v", pd.Path, err))
			a.log.Warnf("delete %s failed: %v", pd.Path, err)
			continue
		}
		if derr := a.store.RemovePendingDelete(pd.Path); derr != nil {
			a.log.Errorf("remove pending delete %s: %v", pd.Path, derr)
			continue
		}
		delete(a.lastDeleteTry, pd.Path)
		a.log.Debugf("delete ok local=%s elapsed=%s", pd.Path, time.Since(started).Round(time.Millisecond))
		a.log.Infof("deleted %s after upload", pd.Path)
	}
}

func (a *App) recover() {
	if !a.config().Delete.Enabled {
		// Drop rows scheduled by an earlier run with deletion enabled so
		// they cannot fire once the switch is turned back on.
		if pending, err := a.store.PendingDeletes(); err != nil {
			a.log.Errorf("load pending deletes: %v", err)
		} else if len(pending) > 0 {
			a.log.Debugf("delete disabled; clearing %d pending records", len(pending))
		}
		if err := a.store.ClearPendingDeletes(); err != nil {
			a.log.Errorf("clear pending deletes: %v", err)
		}
		return
	}
	pending, err := a.store.PendingDeletes()
	if err != nil {
		a.log.Errorf("load pending deletes: %v", err)
	} else {
		for _, pd := range pending {
			if _, err := os.Stat(pd.Path); os.IsNotExist(err) {
				a.log.Debugf("drop stale pending delete %s", pd.Path)
				if derr := a.store.RemovePendingDelete(pd.Path); derr != nil {
					a.log.Errorf("remove pending delete %s: %v", pd.Path, derr)
				}
			}
		}
	}
	for _, w := range a.store.Warnings() {
		a.log.Warnf("state: %s", w)
	}
}

// dedupePendingReport keeps the newest record per path (items are ordered by
// ascending id), so a file processed in several runs before a batch flush is
// reported once, with its latest outcome.
func dedupePendingReport(items []state.ReportItem) []state.ReportItem {
	seen := make(map[string]int, len(items)) // path -> index in out
	out := make([]state.ReportItem, 0, len(items))
	for _, it := range items {
		if idx, ok := seen[it.Path]; ok {
			out[idx] = it
			continue
		}
		seen[it.Path] = len(out)
		out = append(out, it)
	}
	return out
}

func (a *App) pendingReportLen() int {
	items, err := a.store.PendingReport()
	if err != nil {
		a.log.Errorf("load pending report: %v", err)
		return 0
	}
	return len(items)
}

func (a *App) pruneHistory() {
	days := a.config().History.RetentionDays
	if days <= 0 {
		return
	}
	cutoff := a.clock.Now().AddDate(0, 0, -days)
	n, err := a.store.PruneHistory(cutoff)
	if err != nil {
		a.log.Errorf("prune history: %v", err)
		return
	}
	if n > 0 {
		a.log.Infof("pruned %d upload history rows older than %s", n, cutoff.Format(time.RFC3339))
	}
}

func (a *App) addWarning(w string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.warnings = append(a.warnings, w)
}

func (a *App) warningSnapshot() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.warnings...)
}

func (a *App) clearWarnings() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.warnings = nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func absDuration(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
