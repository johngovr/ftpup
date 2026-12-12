package uploader

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	Warnf(format string, args ...any)
}

// NewFactory returns a Factory for the configured protocol.
func NewFactory(cfg config.Remote, secrets *config.Secrets, log Logger) Factory {
	return func() (Target, error) {
		switch cfg.Protocol {
		case "ftp", "ftps":
			return newFTPTarget(cfg, secrets.FTPPassword, log), nil
		case "sftp":
			return newSFTPTarget(cfg, secrets.SFTPPassword, secrets.SFTPKeyPassphrase)
		default:
			return nil, fmt.Errorf("unsupported protocol %q", cfg.Protocol)
		}
	}
}

// progressReader tracks the last successful read for stall detection.
type progressReader struct {
	r    io.Reader
	last atomic.Int64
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
	}
	return n, err
}

func (p *progressReader) idle() time.Duration {
	return time.Since(time.Unix(0, p.last.Load()))
}

// watchdog cancels the operation and calls onStall when no progress is made
// for the stall duration. The returned stop function must be called when the
// operation finishes.
type watchdog struct {
	stalled atomic.Bool
	stop    chan struct{}
	once    sync.Once
}

func startWatchdog(ctx context.Context, stall time.Duration, pr *progressReader, cancel context.CancelFunc, onStall func()) *watchdog {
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
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%w: %v", ErrTimeout, err)
	}
	return err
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
