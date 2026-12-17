package logging

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gopkg.in/natefinch/lumberjack.v2"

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
	mu     sync.Mutex
	level  Level
	out    *log.Logger
	closer *lumberjack.Logger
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
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create log directory: %w", err)
		}
	}
	lj := &lumberjack.Logger{
		Filename:   path,
		MaxSize:    cfg.General.LogMaxSize,
		MaxBackups: cfg.General.LogBackups,
		LocalTime:  true,
	}
	return &Logger{
		level:  parseLevel(cfg.General.LogLevel),
		out:    log.New(lj, "", log.LstdFlags),
		closer: lj,
	}, nil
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

// Close flushes and closes the underlying rotating file.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closer != nil {
		return l.closer.Close()
	}
	return nil
}
