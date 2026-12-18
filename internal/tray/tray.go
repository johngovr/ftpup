// Package tray shows the desktop agent's system tray icon and menu. It is
// best-effort: when the platform has no usable tray host (for example a Linux
// session without a StatusNotifier host) New reports an error and the caller
// keeps running the panel and notifications without a tray.
package tray

import (
	"errors"
	"sync"
)

// ErrUnsupported is returned on platforms without a tray backend.
var ErrUnsupported = errors.New("system tray is only supported on Windows and Linux")

// Logger is the subset of logging.Logger used by the tray.
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// Actions are the behaviours the tray menu triggers. A nil action renders the
// matching menu item disabled, so a placeholder never fails silently.
type Actions struct {
	// OpenPanel opens the read-only panel in the default browser.
	OpenPanel func()
	// Pause stops accepting new uploads. It stays a disabled placeholder when
	// the agent has no local control channel.
	Pause func()
	// Resume restarts accepting new uploads after a pause.
	Resume func()
	// OpenLogs reveals the log directory in the desktop's file manager.
	OpenLogs func()
	// Quit stops the desktop agent.
	Quit func()
}

// Tray is a running system tray icon with its menu.
type Tray struct {
	backend   backend
	closeOnce sync.Once
}

// newBackend creates the platform tray backend. It is a variable so menu wiring
// and degradation can be tested with a fake that needs no desktop session.
var newBackend = newPlatformBackend

// New creates the tray icon, builds its menu from actions and shows it. A
// platform error (no tray host, no session bus) is returned unchanged so the
// caller can degrade to a tray-less agent.
func New(actions Actions, log Logger) (*Tray, error) {
	b, err := newBackend()
	if err != nil {
		return nil, err
	}
	b.setIcon(iconPNG)
	b.setTooltip("ftpup")
	m := b.menu()
	buildMenu(m, actions)
	b.setMenu(m)
	// A left-click on the icon opens the panel, matching the menu's first item.
	// With no panel action there is nothing to wire (a no-op click).
	if actions.OpenPanel != nil {
		b.setOnClick(actions.OpenPanel)
	}
	b.show()
	if log != nil {
		log.Infof("tray icon shown")
	}
	return &Tray{backend: b}, nil
}

// Run pumps the platform message loop until the tray is removed or the loop
// exits. Call it on the goroutine that created the tray; Close makes it return.
func (t *Tray) Run() error { return t.backend.run() }

// Close removes the tray icon and releases its resources. It is idempotent, so
// the agent can call it both when the context is cancelled and after the
// message loop returns.
func (t *Tray) Close() {
	t.closeOnce.Do(func() { t.backend.remove() })
}

// buildMenu wires the tray menu. A nil action disables its item, so Pause and
// Resume are disabled only when the agent has no control channel.
func buildMenu(m menu, a Actions) {
	addAction(m, "打开面板", a.OpenPanel)
	addAction(m, "暂停", a.Pause)
	addAction(m, "恢复", a.Resume)
	addAction(m, "打开日志目录", a.OpenLogs)
	addAction(m, "退出代理", a.Quit)
}

func addAction(m menu, label string, onClick func()) {
	item := m.add(label, onClick)
	item.setDisabled(onClick == nil)
}

// backend is the platform tray. The menu and click seams keep wiring testable
// without a real desktop.
type backend interface {
	setIcon(png []byte)
	setTooltip(text string)
	// setOnClick registers a left-click handler on the icon.
	setOnClick(fn func())
	menu() menu
	setMenu(m menu)
	show()
	run() error
	remove()
}

// menu is the subset of the native menu the tray builds.
type menu interface {
	add(label string, onClick func()) menuItem
}

// menuItem is one native menu entry.
type menuItem interface {
	setDisabled(disabled bool)
}
