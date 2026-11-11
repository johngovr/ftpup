package scanner

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Logger is the subset of logging.Logger used by the scanner.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

// Clock allows tests to drive stability windows deterministically.
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

type Config struct {
	Dir             string
	Recursive       bool
	Depth           int
	IgnorePatterns  []string
	Stability       time.Duration
	ScanInterval    time.Duration
	IncludeExisting bool
	IgnoreZeroByte  bool
	FailedDir       string
	UseFSNotify     bool
}

type entry struct {
	size        int64
	mtime       time.Time
	stableSince time.Time
	emitted     bool
}

// Scanner implements FR-2: polling is the source of truth, fsnotify only
// accelerates scans.
type Scanner struct {
	cfg   Config
	clock Clock
	log   Logger

	mu        sync.Mutex
	files     map[string]*entry
	firstScan bool
}

func New(cfg Config, clock Clock, log Logger) *Scanner {
	if clock == nil {
		clock = realClock{}
	}
	return &Scanner{
		cfg:       cfg,
		clock:     clock,
		log:       log,
		files:     make(map[string]*entry),
		firstScan: true,
	}
}

// Scan performs one pass and returns files that just became eligible.
func (s *Scanner) Scan(now time.Time) []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	found := make(map[string]entry)
	s.walk(s.cfg.Dir, 0, found)

	for p := range s.files {
		if _, ok := found[p]; !ok {
			delete(s.files, p)
		}
	}

	var eligible []string
	for p, fi := range found {
		e, exists := s.files[p]
		if !exists {
			// Seed the stability window from the file's mtime: a pre-existing
			// file that has not changed for the full window is already stable.
			e = &entry{size: fi.size, mtime: fi.mtime, stableSince: fi.mtime}
			if s.firstScan && !s.cfg.IncludeExisting {
				e.emitted = true
			}
			s.files[p] = e
		}
		if e.size != fi.size || !e.mtime.Equal(fi.mtime) {
			e.size = fi.size
			e.mtime = fi.mtime
			e.stableSince = now
			e.emitted = false
			continue
		}
		if !e.emitted && now.Sub(e.stableSince) >= s.cfg.Stability {
			e.emitted = true
			eligible = append(eligible, p)
		}
	}
	s.firstScan = false
	sort.Strings(eligible)
	return eligible
}

// Rearm allows a file to become eligible again, e.g. after a failed move to
// the failed directory left it in place.
func (s *Scanner) Rearm(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.files[path]; ok {
		e.emitted = false
		e.stableSince = s.clock.Now()
	}
}

func (s *Scanner) walk(dir string, depth int, out map[string]entry) {
	if s.isExcludedDir(dir) {
		return
	}
	if depth > 0 && s.cfg.Depth > 0 && depth > s.cfg.Depth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.log.Warnf("scan %s: %v", dir, err)
		return
	}
	for _, de := range entries {
		name := de.Name()
		full := filepath.Join(dir, name)
		if de.IsDir() {
			if !s.cfg.Recursive || isHidden(name) {
				continue
			}
			s.walk(full, depth+1, out)
			continue
		}
		if isHidden(name) || s.matchesIgnore(name) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		if s.cfg.IgnoreZeroByte && info.Size() == 0 {
			continue
		}
		out[full] = entry{size: info.Size(), mtime: info.ModTime()}
	}
}

func (s *Scanner) isExcludedDir(dir string) bool {
	if s.cfg.FailedDir == "" {
		return false
	}
	failed, err1 := filepath.Abs(s.cfg.FailedDir)
	cur, err2 := filepath.Abs(dir)
	if err1 != nil || err2 != nil {
		return false
	}
	if samePath(cur, failed) {
		return true
	}
	return strings.HasPrefix(cur, failed+string(filepath.Separator))
}

func (s *Scanner) matchesIgnore(name string) bool {
	for _, pat := range s.cfg.IgnorePatterns {
		if ok, err := filepath.Match(pat, name); err == nil && ok {
			return true
		}
		// Bare suffix patterns such as ".tmp" / ".part" are treated as
		// suffixes so "upload.tmp" is ignored.
		if strings.HasPrefix(pat, ".") && !strings.ContainsAny(pat, "*?[") &&
			strings.HasSuffix(name, pat) {
			return true
		}
	}
	return false
}

func isHidden(name string) bool { return strings.HasPrefix(name, ".") }

func samePath(a, b string) bool {
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Run scans on the interval (and on fsnotify events when available) until ctx
// is cancelled, emitting eligible paths on out.
func (s *Scanner) Run(ctx context.Context, out chan<- string) error {
	ticker := time.NewTicker(s.cfg.ScanInterval)
	defer ticker.Stop()

	events := make(chan struct{}, 1)
	if s.cfg.UseFSNotify {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			s.log.Warnf("fsnotify unavailable, falling back to polling: %v", err)
		} else {
			defer w.Close()
			if err := s.addWatches(w, s.cfg.Dir); err != nil {
				s.log.Warnf("fsnotify watch failed, falling back to polling: %v", err)
			}
			go s.watchLoop(ctx, w, events)
		}
	}

	s.emit(ctx, out, s.Scan(s.clock.Now()))
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		case <-events:
		}
		s.emit(ctx, out, s.Scan(s.clock.Now()))
	}
}

func (s *Scanner) emit(ctx context.Context, out chan<- string, paths []string) {
	for _, p := range paths {
		select {
		case out <- p:
		case <-ctx.Done():
			return
		}
	}
}

func (s *Scanner) addWatches(w *fsnotify.Watcher, dir string) error {
	if s.isExcludedDir(dir) {
		return nil
	}
	if err := w.Add(dir); err != nil {
		return err
	}
	if !s.cfg.Recursive {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, de := range entries {
		if !de.IsDir() || isHidden(de.Name()) {
			continue
		}
		_ = s.addWatches(w, filepath.Join(dir, de.Name()))
	}
	return nil
}

func (s *Scanner) watchLoop(ctx context.Context, w *fsnotify.Watcher, events chan<- struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if ev.Op&fsnotify.Create != 0 {
				if info, err := os.Stat(ev.Name); err == nil && info.IsDir() {
					_ = s.addWatches(w, ev.Name)
				}
			}
			s.log.Debugf("fsnotify event: %s %s", ev.Op, ev.Name)
			select {
			case events <- struct{}{}:
			default:
			}
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			s.log.Warnf("fsnotify error: %v", err)
		}
	}
}
