package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/johngovr/ftpup/internal/config"
	"github.com/johngovr/ftpup/internal/mailer"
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
	deleteTick    = 10 * time.Second
	idleTick      = 30 * time.Second
	mailRetryTick = 5 * time.Second
	maxMailTries  = 5
	shutdownGrace = 30 * time.Second
)

var mailBackoff = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute}

// App wires the scanner, upload workers, delayed deletion and batch e-mail.
type App struct {
	cfg     *config.Config
	store   *state.Store
	factory uploader.Factory
	mail    Mailer
	log     Logger
	clock   Clock
	scan    *scanner.Scanner

	mu            sync.Mutex
	warnings      []string
	lastDeleteTry map[string]time.Time
}

func New(cfg *config.Config, store *state.Store, factory uploader.Factory, mail Mailer, log Logger) *App {
	a := &App{
		cfg:           cfg,
		store:         store,
		factory:       factory,
		mail:          mail,
		log:           log,
		clock:         realClock{loc: cfg.General.Location},
		lastDeleteTry: make(map[string]time.Time),
	}
	a.scan = scanner.New(scanner.Config{
		Dir:             cfg.Watch.Dir,
		Recursive:       cfg.Watch.Recursive,
		Depth:           cfg.Watch.Depth,
		IgnorePatterns:  cfg.Watch.IgnorePatterns,
		Stability:       cfg.Watch.Stability(),
		ScanInterval:    cfg.Watch.ScanInterval(),
		IncludeExisting: cfg.Watch.IncludeExisting,
		IgnoreZeroByte:  cfg.Watch.IgnoreZeroByte,
		FailedDir:       cfg.Remote.FailedDir,
		UseFSNotify:     true,
	}, nil, log)
	return a
}

// SetClock replaces the clock (tests only).
func (a *App) SetClock(c Clock) { a.clock = c }

// Scanner exposes the scanner for tests and rearming.
func (a *App) Scanner() *scanner.Scanner { return a.scan }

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

	hardCtx, hardCancel := context.WithCancel(context.Background())
	defer hardCancel()

	eligible := make(chan string, 1024)
	jobs := make(chan string, 1024)
	results := make(chan result, 1024)

	var scanWG sync.WaitGroup
	scanWG.Add(1)
	go func() {
		defer scanWG.Done()
		_ = a.scan.Run(ctx, eligible)
	}()

	var workerWG sync.WaitGroup
	for i := 0; i < a.cfg.Remote.Concurrency; i++ {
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

	inflight := make(map[string]bool)
	lastActivity := a.clock.Now()
	pendingMail := false
	mailAttempts := 0
	var mailRetryAt time.Time
	shutdown := false

	triggerMail := func() {
		if pendingMail {
			return
		}
		items := a.store.PendingReport()
		if len(items) == 0 {
			return
		}
		mailAttempts++
		batch := mailer.Batch{
			Seq:           a.store.BatchSeq() + 1,
			Items:         items,
			Warnings:      a.warningSnapshot(),
			PendingDelete: len(a.store.PendingDeletes()),
			RemoteURL:     a.cfg.RemoteURL(),
			CSV:           a.cfg.Report.CSVAttachment,
		}
		select {
		case mailReqs <- batch:
			pendingMail = true
		default:
			mailAttempts--
		}
	}

	a.processDeletes(a.clock.Now())
	if len(a.store.PendingReport()) >= a.cfg.Report.BatchSize {
		triggerMail()
	}

	for !shutdown {
		select {
		case <-ctx.Done():
			shutdown = true
		case p := <-eligible:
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
			if len(a.store.PendingReport()) >= a.cfg.Report.BatchSize {
				triggerMail()
			}
		case <-deleteTicker.C:
			a.processDeletes(a.clock.Now())
		case <-idleTicker.C:
			if len(a.store.PendingReport()) > 0 &&
				a.clock.Now().Sub(lastActivity) >= a.cfg.Report.IdleFlush.D() {
				triggerMail()
			}
			a.processDeletes(a.clock.Now())
		case <-mailTicker.C:
			if !pendingMail && mailAttempts > 0 && !mailRetryAt.IsZero() &&
				!a.clock.Now().Before(mailRetryAt) {
				mailRetryAt = time.Time{}
				triggerMail()
			}
		case err := <-mailResults:
			pendingMail = false
			if err == nil {
				a.store.CompleteBatch()
				a.clearWarnings()
				mailAttempts = 0
				mailRetryAt = time.Time{}
				a.save()
				a.log.Infof("batch #%d sent", a.store.BatchSeq())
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
				} else {
					a.log.Errorf("giving up on batch mail after %d attempts; will merge into a later batch", maxMailTries)
					mailAttempts = 0
					mailRetryAt = time.Time{}
				}
			}
		}
	}

	a.shutdown(ctx, hardCancel, jobs, &scanWG, &workerWG, results, mailReqs, mailResults, &pendingMail)
	return nil
}

func (a *App) shutdown(ctx context.Context, hardCancel context.CancelFunc, jobs chan string,
	scanWG, workerWG *sync.WaitGroup, results chan result,
	mailReqs chan mailer.Batch, mailResults chan error, pendingMail *bool) {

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
	select {
	case <-done:
	case <-time.After(shutdownGrace):
		a.log.Warnf("in-flight uploads did not finish within %s; aborting", shutdownGrace)
		hardCancel()
		<-done
	}
	close(drainStop)
	scanWG.Wait()

	if a.cfg.Report.FlushOnShutdown && len(a.store.PendingReport()) > 0 {
		if *pendingMail {
			select {
			case err := <-mailResults:
				*pendingMail = false
				if err == nil {
					a.store.CompleteBatch()
					a.clearWarnings()
					a.save()
				}
			case <-time.After(10 * time.Second):
			}
		}
		if len(a.store.PendingReport()) > 0 {
			batch := mailer.Batch{
				Seq:           a.store.BatchSeq() + 1,
				Items:         a.store.PendingReport(),
				Warnings:      a.warningSnapshot(),
				PendingDelete: len(a.store.PendingDeletes()),
				RemoteURL:     a.cfg.RemoteURL(),
				CSV:           a.cfg.Report.CSVAttachment,
			}
			if err := a.mail.Send(batch); err != nil {
				a.log.Errorf("final batch mail failed: %v", err)
			} else {
				a.store.CompleteBatch()
				a.clearWarnings()
			}
		}
	}
	a.save()
	a.log.Infof("shutdown complete")
}

func (a *App) mailWorker(reqs <-chan mailer.Batch, results chan<- error) {
	for b := range reqs {
		results <- a.mail.Send(b)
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
			if t != nil {
				_ = t.Close()
			}
			return
		case p, ok := <-jobs:
			if !ok {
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
			r := a.process(ctx, t, p)
			if r.reconnect && t != nil {
				_ = t.Close()
				t = nil
			}
			results <- r
		}
	}
}

func (a *App) process(ctx context.Context, t uploader.Target, local string) result {
	info, err := os.Stat(local)
	if err != nil {
		// File vanished before upload; nothing to report.
		return result{path: local}
	}
	start := a.clock.Now()
	remote := a.remotePath(local)
	var status state.Status
	var lastErr error
	attempts := 0

	for attempts <= a.cfg.Remote.Retries {
		if attempts > 0 {
			idx := attempts - 1
			if idx >= len(a.cfg.Remote.RetryBackoffDurations) {
				idx = len(a.cfg.Remote.RetryBackoffDurations) - 1
			}
			if !sleepCtx(ctx, a.cfg.Remote.RetryBackoffDurations[idx]) {
				return result{path: local, aborted: true}
			}
		}
		attempts++
		status, lastErr = a.attempt(ctx, t, local, remote, info)
		if lastErr == nil {
			break
		}
		if ctx.Err() != nil {
			return result{path: local, aborted: true}
		}
		a.log.Warnf("upload %s attempt %d/%d failed: %v", local, attempts, a.cfg.Remote.Retries+1, lastErr)
	}

	if lastErr == nil {
		return result{
			path: local,
			item: state.ReportItem{
				Path:       local,
				Size:       info.Size(),
				Status:     status,
				RemotePath: remote,
				StartedAt:  start,
				FinishedAt: a.clock.Now(),
				Attempts:   attempts,
			},
		}
	}

	dest, moveErr := a.moveToFailed(local)
	if moveErr != nil {
		a.log.Errorf("failed to move %s to failed dir: %v; leaving in place", local, moveErr)
		return result{path: local, moveFailed: true, reconnect: true}
	}
	a.log.Errorf("giving up on %s after %d attempts; moved to %s", local, attempts, dest)
	return result{
		path: local,
		item: state.ReportItem{
			Path:       local,
			Size:       info.Size(),
			Status:     state.StatusFailed,
			RemotePath: remote,
			StartedAt:  start,
			FinishedAt: a.clock.Now(),
			Attempts:   attempts,
			Error:      lastErr.Error(),
		},
		reconnect: true,
	}
}

func (a *App) attempt(ctx context.Context, t uploader.Target, local, remote string, info os.FileInfo) (state.Status, error) {
	rf, err := t.Stat(ctx, remote)
	if err == nil {
		sameSize := rf.Size == info.Size()
		sameTime := !rf.ModTime.IsZero() &&
			absDuration(rf.ModTime.Sub(info.ModTime())) <= a.cfg.Remote.MTIMETolerance()
		if sameSize && sameTime {
			return state.StatusSkippedSame, nil
		}
		if a.cfg.Remote.ExistPolicy == "skip" {
			return state.StatusSkippedExists, nil
		}
		if err := a.upload(ctx, t, local, remote, info.Size()); err != nil {
			return "", err
		}
		return state.StatusOverwritten, nil
	}
	if !errors.Is(err, uploader.ErrNotExist) {
		return "", err
	}
	if err := a.upload(ctx, t, local, remote, info.Size()); err != nil {
		return "", err
	}
	return state.StatusOK, nil
}

func (a *App) upload(ctx context.Context, t uploader.Target, local, remote string, size int64) error {
	return t.Upload(ctx, local, remote, uploader.UploadOptions{
		Size:         size,
		Atomic:       a.cfg.Remote.AtomicUpload,
		StallTimeout: a.cfg.Remote.StallTimeout(),
	})
}

func (a *App) handleResult(r result) {
	if r.aborted {
		return
	}
	if r.moveFailed {
		a.scan.Rearm(r.path)
		return
	}
	if r.item.Path == "" {
		return
	}
	a.store.AddReport(r.item)
	switch r.item.Status {
	case state.StatusOK, state.StatusOverwritten, state.StatusSkippedSame:
		// Only delete when the remote copy is known to be our content.
		a.store.AddPendingDelete(r.item.Path, a.clock.Now())
	}
	a.save()
}

func (a *App) remotePath(local string) string {
	if !a.cfg.Remote.PreserveRelativePath {
		return path.Join(a.cfg.Remote.BasePath, filepath.Base(local))
	}
	rel, err := filepath.Rel(a.cfg.Watch.Dir, local)
	if err != nil {
		rel = filepath.Base(local)
	}
	return path.Join(a.cfg.Remote.BasePath, filepath.ToSlash(rel))
}

func (a *App) moveToFailed(local string) (string, error) {
	rel, err := filepath.Rel(a.cfg.Watch.Dir, local)
	if err != nil {
		rel = filepath.Base(local)
	}
	dest := filepath.Join(a.cfg.Remote.FailedDir, rel)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(dest); err == nil {
		ext := filepath.Ext(dest)
		base := strings.TrimSuffix(dest, ext)
		dest = fmt.Sprintf("%s.%s%s", base, a.clock.Now().Format("20060102-150405"), ext)
	}
	if err := os.Rename(local, dest); err != nil {
		if cerr := copyFile(local, dest); cerr != nil {
			return "", cerr
		}
		if rerr := os.Remove(local); rerr != nil {
			return "", rerr
		}
	}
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
	changed := false
	for _, pd := range a.store.PendingDeletes() {
		if now.Sub(pd.UploadedAt) < a.cfg.Delete.AfterUpload.D() {
			continue
		}
		if last, ok := a.lastDeleteTry[pd.Path]; ok &&
			now.Sub(last) < a.cfg.Delete.RetryInterval.D() {
			continue
		}
		if _, err := os.Stat(pd.Path); err != nil {
			if os.IsNotExist(err) {
				a.store.RemovePendingDelete(pd.Path)
				delete(a.lastDeleteTry, pd.Path)
				changed = true
			}
			continue
		}
		if err := os.Remove(pd.Path); err != nil {
			a.lastDeleteTry[pd.Path] = now
			a.store.IncrementDeleteAttempts(pd.Path)
			a.addWarning(fmt.Sprintf("删除失败 %s: %v", pd.Path, err))
			a.log.Warnf("delete %s failed: %v", pd.Path, err)
			changed = true
			continue
		}
		a.store.RemovePendingDelete(pd.Path)
		delete(a.lastDeleteTry, pd.Path)
		changed = true
		a.log.Infof("deleted %s after upload", pd.Path)
	}
	if changed {
		a.save()
	}
}

func (a *App) recover() {
	changed := false
	for _, pd := range a.store.PendingDeletes() {
		if _, err := os.Stat(pd.Path); os.IsNotExist(err) {
			a.store.RemovePendingDelete(pd.Path)
			changed = true
		}
	}
	for _, w := range a.store.Warnings() {
		a.log.Warnf("state: %s", w)
	}
	if changed {
		a.save()
	}
}

func (a *App) save() {
	if err := a.store.Save(); err != nil {
		a.log.Errorf("save state: %v", err)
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
