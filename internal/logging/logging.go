package logging

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/johngovr/ftpup/internal/config"
)

type Level int

const (
	Debug Level = iota
	Info
	Warn
	Error
)

func parseLevel(s string) Level {
	switch strings.ToLower(s) {
	case "debug":
		return Debug
	case "warn":
		return Warn
	case "error":
		return Error
	default:
		return Info
	}
}

// Logger is a small leveled logger backed by a rotating file. Credentials are
// kept redacted by config.Secret rather than scrubbed here, so the logger never
// rewrites the text it is handed.
type Logger struct {
	mu        sync.Mutex
	level     Level
	out       *log.Logger
	file      *rotatingFile
	stop      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	closeErr  error
}

// New builds a logger from config. The log directory is created if needed.
func New(cfg *config.Config) (*Logger, error) {
	return newFile(cfg.General.LogFile, cfg)
}

// NewNotify builds the notify agent's logger. It writes next to the daemon log
// so the two rotating files cannot interfere with each other.
func NewNotify(cfg *config.Config) (*Logger, error) {
	path := filepath.Join(filepath.Dir(cfg.General.LogFile), "notify.log")
	return newFile(path, cfg)
}

func newFile(path string, cfg *config.Config) (*Logger, error) {
	return newFileWithSync(path, cfg, nil)
}

// newFileWithSync allows tests to observe or fail flushes without changing how
// production log files are opened.
func newFileWithSync(path string, cfg *config.Config, syncFn func(*os.File) error) (*Logger, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create log directory: %w", err)
		}
	}
	maxBytes := int64(cfg.General.LogMaxSize) * 1024 * 1024
	if maxBytes <= 0 {
		maxBytes = 100 * 1024 * 1024
	}
	rf := &rotatingFile{
		path:       path,
		maxBytes:   maxBytes,
		maxBackups: cfg.General.LogBackups,
		syncFn:     syncFn,
		now:        time.Now,
	}
	l := &Logger{
		level: parseLevel(cfg.General.LogLevel),
		out:   log.New(rf, "", log.LstdFlags),
		file:  rf,
	}
	if interval := cfg.General.LogFlushInterval.D(); interval > 0 {
		l.stop = make(chan struct{})
		l.done = make(chan struct{})
		go l.flushLoop(interval)
	}
	return l, nil
}

func (l *Logger) flushLoop(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	defer close(l.done)
	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
			if err := l.file.Sync(); err != nil {
				// Never feed sync errors back into the logger: if the log
				// filesystem is failing, writing an error log line would only
				// recurse. stderr is the safe side channel.
				fmt.Fprintf(os.Stderr, "[ERROR] log sync %s: %v\n", l.file.path, err)
			}
		}
	}
}

// NewForTest returns a logger writing to stderr at the given level.
func NewForTest(level Level) *Logger {
	return &Logger{level: level, out: log.New(os.Stderr, "", log.LstdFlags)}
}

func (l *Logger) write(level Level, tag, format string, args ...any) {
	if level < l.level {
		return
	}
	msg := fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.out.Printf("[%s] %s", tag, msg)
}

func (l *Logger) Debugf(format string, args ...any) { l.write(Debug, "DEBUG", format, args...) }
func (l *Logger) Infof(format string, args ...any)  { l.write(Info, "INFO", format, args...) }
func (l *Logger) Warnf(format string, args ...any)  { l.write(Warn, "WARN", format, args...) }
func (l *Logger) Errorf(format string, args ...any) { l.write(Error, "ERROR", format, args...) }

// Close flushes and closes the underlying rotating file and stops the periodic
// flush goroutine, if any.
func (l *Logger) Close() error {
	l.closeOnce.Do(func() {
		if l.stop != nil {
			close(l.stop)
			<-l.done
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.file != nil {
			l.closeErr = l.file.Close()
		}
	})
	return l.closeErr
}

// rotatingFile is a size-based rotating writer with periodic Sync. It mirrors
// the previous lumberjack behavior (10MB x 5 by default, timestamped backups
// in local time) while keeping the file handle available for explicit Sync.
type rotatingFile struct {
	mu         sync.Mutex
	path       string
	maxBytes   int64
	maxBackups int
	file       *os.File
	size       int64
	closed     bool
	syncFn     func(*os.File) error
	now        func() time.Time
}

const backupTimeFormat = "2006-01-02T15-04-05.000"

func (r *rotatingFile) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	writeLen := int64(len(p))
	if writeLen > r.maxBytes {
		return 0, fmt.Errorf("write length %d exceeds maximum log file size %d", writeLen, r.maxBytes)
	}
	if r.file == nil {
		if err := r.openLocked(); err != nil {
			return 0, err
		}
	}
	if r.size > 0 && r.size+writeLen > r.maxBytes {
		if err := r.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := r.file.Write(p)
	r.size += int64(n)
	return n, err
}

// Sync flushes the current log file to stable storage.
func (r *rotatingFile) Sync() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.syncLocked()
}

func (r *rotatingFile) syncLocked() error {
	if r.file == nil {
		return nil
	}
	if r.syncFn != nil {
		return r.syncFn(r.file)
	}
	return r.file.Sync()
}

// Close flushes and closes the current log file.
func (r *rotatingFile) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	if r.file == nil {
		return nil
	}
	var errs []error
	if err := r.syncLocked(); err != nil {
		// Report to stderr so a flush failure is observable even when the
		// caller ignores Close's error, without recursing through the logger.
		fmt.Fprintf(os.Stderr, "[ERROR] log sync before close %s: %v\n", r.path, err)
		errs = append(errs, fmt.Errorf("sync log file: %w", err))
	}
	if err := r.file.Close(); err != nil {
		errs = append(errs, err)
	}
	r.file = nil
	r.size = 0
	return errors.Join(errs...)
}

func (r *rotatingFile) openLocked() error {
	if fi, err := os.Stat(r.path); err == nil {
		f, err := os.OpenFile(r.path, os.O_APPEND|os.O_WRONLY, fi.Mode())
		if err == nil {
			r.file = f
			r.size = fi.Size()
			return nil
		}
	}
	return r.createNewLocked(0o600)
}

func (r *rotatingFile) createNewLocked(mode os.FileMode) error {
	if dir := filepath.Dir(r.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create log directory: %w", err)
		}
	}
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	r.file = f
	r.size = 0
	return nil
}

func (r *rotatingFile) rotateLocked() error {
	// Flush and close before renaming so Windows can move the file and no
	// buffered line is lost at rotation.
	if err := r.syncLocked(); err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] log sync before rotate %s: %v\n", r.path, err)
	}
	if r.file != nil {
		if err := r.file.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "[ERROR] close log before rotate %s: %v\n", r.path, err)
		}
		r.file = nil
		r.size = 0
	}
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(r.path); err == nil {
		mode = fi.Mode()
		backup := r.nextBackupName()
		if err := os.Rename(r.path, backup); err != nil {
			return fmt.Errorf("rotate log file: %w", err)
		}
		r.pruneBackupsLocked()
	}
	return r.createNewLocked(mode)
}

func (r *rotatingFile) backupParts() (dir, prefix, ext string) {
	dir = filepath.Dir(r.path)
	name := filepath.Base(r.path)
	ext = filepath.Ext(name)
	prefix = strings.TrimSuffix(name, ext) + "-"
	return dir, prefix, ext
}

func (r *rotatingFile) nextBackupName() string {
	dir, prefix, ext := r.backupParts()
	t := r.now()
	for {
		name := filepath.Join(dir, fmt.Sprintf("%s%s%s", prefix, t.Format(backupTimeFormat), ext))
		if _, err := os.Stat(name); os.IsNotExist(err) {
			return name
		}
		t = t.Add(time.Millisecond)
	}
}

type backupFile struct {
	path string
	at   time.Time
}

func (r *rotatingFile) pruneBackupsLocked() {
	if r.maxBackups <= 0 {
		return
	}
	dir, prefix, ext := r.backupParts()
	entries, err := os.ReadDir(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[ERROR] list log backups %s: %v\n", dir, err)
		return
	}
	var backups []backupFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ext) {
			continue
		}
		ts := name[len(prefix) : len(name)-len(ext)]
		t, err := time.Parse(backupTimeFormat, ts)
		if err != nil {
			continue
		}
		backups = append(backups, backupFile{path: filepath.Join(dir, name), at: t})
	}
	if len(backups) <= r.maxBackups {
		return
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].at.Equal(backups[j].at) {
			return backups[i].path < backups[j].path
		}
		return backups[i].at.Before(backups[j].at)
	})
	for _, b := range backups[:len(backups)-r.maxBackups] {
		if err := os.Remove(b.path); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "[ERROR] remove old log backup %s: %v\n", b.path, err)
		}
	}
}
