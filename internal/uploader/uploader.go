package uploader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/johngovr/ftpup/internal/config"
)

var (
	ErrNotExist          = errors.New("remote file does not exist")
	ErrTimeout           = errors.New("operation timed out")
	ErrStalled           = errors.New("stall timeout")
	ErrRenameUnsupported = errors.New("remote rename unsupported")
)

// RemoteFile is the subset of remote metadata the daemon needs.
type RemoteFile struct {
	Size    int64
	ModTime time.Time
}

// UploadOptions controls one upload.
type UploadOptions struct {
	Size         int64
	Atomic       bool
	StallTimeout time.Duration
}

// Target is the protocol-neutral remote interface (D3/D18).
type Target interface {
	Stat(ctx context.Context, remotePath string) (RemoteFile, error)
	MkdirAll(ctx context.Context, remoteDir string) error
	Upload(ctx context.Context, localPath, remotePath string, opts UploadOptions) error
	Rename(ctx context.Context, from, to string) error
	Close() error
}

// Factory creates a fresh, independent Target (one per worker).
type Factory func() (Target, error)

// Logger is the subset of logging.Logger used by upload targets.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

// NewFactory returns a Factory for the configured protocol.
func NewFactory(cfg config.Remote, secrets *config.Secrets, log Logger) Factory {
	return func() (Target, error) {
		switch cfg.Protocol {
		case "ftp", "ftps":
			return newFTPTarget(cfg, secrets.FTPPassword.Reveal(), log), nil
		case "sftp":
			return newSFTPTarget(cfg, secrets.SFTPPassword.Reveal(), secrets.SFTPKeyPassphrase.Reveal(), log)
		default:
			return nil, fmt.Errorf("unsupported protocol %q", cfg.Protocol)
		}
	}
}

// progressReader tracks bytes read and the last successful read for stall
// detection.
type progressReader struct {
	r     io.Reader
	last  atomic.Int64
	total atomic.Int64
}

func newProgressReader(r io.Reader) *progressReader {
	p := &progressReader{r: r}
	p.last.Store(time.Now().UnixNano())
	return p
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.last.Store(time.Now().UnixNano())
		p.total.Add(int64(n))
	}
	return n, err
}

func (p *progressReader) idle() time.Duration {
	return time.Since(time.Unix(0, p.last.Load()))
}

func (p *progressReader) bytes() int64 {
	return p.total.Load()
}

// progressThresholds are the percentages reported once per upload.
var progressThresholds = []int{10, 25, 50, 75, 90, 100}

// crossedThresholds returns the thresholds that went from "not reached" to
// "reached" between prev and cur percent. Thresholds are returned in order.
func crossedThresholds(prev, cur int, thresholds []int) []int {
	var out []int
	for _, th := range thresholds {
		if prev < th && cur >= th {
			out = append(out, th)
		}
	}
	return out
}

// percentOf returns read as a percentage of total, capped at 100.
func percentOf(read, total int64) int {
	if total <= 0 {
		return 0
	}
	pct := int(read * 100 / total)
	if pct > 100 {
		pct = 100
	}
	return pct
}

// progressReporter logs upload progress on threshold crossings and a periodic
// heartbeat. It is safe to Close more than once.
type progressReporter struct {
	done chan struct{}
	once sync.Once
}

// startProgressReporter starts a goroutine that reports progress for one
// transfer. Passing a nil logger makes it a no-op.
func startProgressReporter(ctx context.Context, log Logger, local, remote string, size int64,
	pr *progressReader, heartbeat time.Duration) *progressReporter {

	r := &progressReporter{done: make(chan struct{})}
	if log == nil {
		return r
	}
	if heartbeat <= 0 {
		heartbeat = 30 * time.Second
	}
	start := time.Now()
	lastHeartbeat := start
	lastBytes := int64(0)
	lastAt := start
	prevPct := 0

	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-r.done:
				return
			case now := <-ticker.C:
				read := pr.bytes()
				pct := percentOf(read, size)
				if size > 0 {
					for _, th := range crossedThresholds(prevPct, pct, progressThresholds) {
						log.Debugf("upload progress local=%s remote=%s percent=%d transferred=%d total=%d elapsed=%s",
							local, remote, th, read, size, now.Sub(start).Round(time.Second))
					}
					prevPct = pct
				}
				if now.Sub(lastHeartbeat) >= heartbeat {
					rate := float64(0)
					if secs := now.Sub(lastAt).Seconds(); secs > 0 {
						rate = float64(read-lastBytes) / secs
					}
					log.Debugf("upload heartbeat local=%s remote=%s percent=%d transferred=%d total=%d elapsed=%s rate=%s",
						local, remote, pct, read, size, now.Sub(start).Round(time.Second), formatRate(rate))
					lastHeartbeat = now
					lastBytes = read
					lastAt = now
				}
			}
		}
	}()
	return r
}

func (r *progressReporter) Close() {
	r.once.Do(func() { close(r.done) })
}

// formatRate renders a bytes-per-second rate for debug logs.
func formatRate(bytesPerSecond float64) string {
	switch {
	case bytesPerSecond >= 1<<20:
		return fmt.Sprintf("%.1fMB/s", bytesPerSecond/(1<<20))
	case bytesPerSecond >= 1<<10:
		return fmt.Sprintf("%.1fKB/s", bytesPerSecond/(1<<10))
	default:
		return fmt.Sprintf("%.0fB/s", bytesPerSecond)
	}
}

// watchdog cancels the operation and calls onStall when no progress is made
// for the stall duration. The returned stop function must be called when the
// operation finishes.
type watchdog struct {
	stalled atomic.Bool
	stop    chan struct{}
	once    sync.Once
}

func startWatchdog(ctx context.Context, stall time.Duration, pr *progressReader, cancel context.CancelFunc,
	onStall func(), log Logger, what string) *watchdog {

	w := &watchdog{stop: make(chan struct{})}
	if stall <= 0 {
		return w
	}
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				if pr.idle() >= stall {
					w.stalled.Store(true)
					if log != nil {
						log.Debugf("transfer stalled %s idle=%s threshold=%s", what, pr.idle().Round(time.Second), stall)
					}
					if onStall != nil {
						onStall()
					}
					cancel()
					return
				}
			}
		}
	}()
	return w
}

func (w *watchdog) Close() {
	w.once.Do(func() { close(w.stop) })
}

// classify maps context/connection errors to the normalized errors.
func classify(err error, w *watchdog) error {
	if err == nil {
		return nil
	}
	if w != nil && w.stalled.Load() {
		return fmt.Errorf("%w: %v", ErrStalled, err)
	}
	if errors.Is(err, ErrStalled) || errors.Is(err, ErrTimeout) ||
		errors.Is(err, ErrNotExist) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		errors.Is(err, os.ErrDeadlineExceeded) || isTimeoutErr(err) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return err
}

// responseTimeout returns the configured control-response timeout with a safe
// fallback for targets built directly in tests without config defaults.
func responseTimeout(timeout, connect time.Duration) time.Duration {
	if timeout > 0 {
		return timeout
	}
	if connect > 0 {
		return connect
	}
	return 60 * time.Second
}

func isTimeoutErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, ErrTimeout) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "i/o timeout") || strings.Contains(msg, "deadline exceeded") ||
		strings.Contains(msg, "timeout")
}

// connectionFailure reports whether an operation error means the underlying
// connection must not be reused.
func connectionFailure(ctx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return connDead(err) || isTimeoutErr(err)
}

// verifyBackoffUnit is the per-attempt backoff for remote verification. It is
// a variable so tests can shorten it.
var verifyBackoffUnit = 500 * time.Millisecond

// verifyRemote confirms the remote file size matches expected. It retries up
// to retries times with a short linear backoff to tolerate transient metadata
// lag or eventual consistency on the server side.
func verifyRemote(ctx context.Context, stat func(context.Context, string) (RemoteFile, error),
	remotePath string, expected int64, retries int) error {
	if expected < 0 {
		return nil
	}
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			delay := time.Duration(attempt) * verifyBackoffUnit
			select {
			case <-ctx.Done():
				return fmt.Errorf("verify upload: %w", ctx.Err())
			case <-time.After(delay):
			}
		}
		f, err := stat(ctx, remotePath)
		if err != nil {
			lastErr = fmt.Errorf("verify upload: %w", err)
			continue
		}
		if f.Size != expected {
			lastErr = fmt.Errorf("verify upload: remote size %d != local size %d", f.Size, expected)
			continue
		}
		return nil
	}
	return lastErr
}
