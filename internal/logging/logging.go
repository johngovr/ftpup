package logging

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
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

// Logger is a small leveled logger backed by a rotating file. Secrets
// registered with Redact are scrubbed from every line.
type Logger struct {
	mu      sync.Mutex
	level   Level
	out     *log.Logger
	closer  *lumberjack.Logger
	secrets []string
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

// Redact registers a secret to be replaced in log output.
func (l *Logger) Redact(secrets ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range secrets {
		if s == "" {
			continue
		}
		l.secrets = append(l.secrets, s)
	}
	// Longest first so overlapping secrets are fully removed.
	sort.Slice(l.secrets, func(i, j int) bool { return len(l.secrets[i]) > len(l.secrets[j]) })
}

func (l *Logger) write(level Level, tag, format string, args ...any) {
	if level < l.level {
		return
	}
	msg := fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.secrets {
		msg = strings.ReplaceAll(msg, s, "***")
	}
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
