//go:build windows || linux

package tray

import "github.com/gogpu/systray"

// newPlatformBackend creates the zero-cgo systray backend: a Shell_NotifyIconW
// icon on Windows and a StatusNotifierItem over D-Bus on Linux. On Linux a
// missing session bus surfaces as an error, which the agent turns into a
// tray-less run.
func newPlatformBackend() (backend, error) {
	t, err := systray.New(&systray.Options{ID: "ftpup"})
	if err != nil {
		return nil, err
	}
	return &systrayBackend{tray: t}, nil
}

type systrayBackend struct {
	tray *systray.SystemTray
}

func (b *systrayBackend) setIcon(png []byte)     { b.tray.SetIcon(png) }
func (b *systrayBackend) setTooltip(text string) { b.tray.SetTooltip(text) }
func (b *systrayBackend) setOnClick(fn func())   { b.tray.OnClick(fn) }
func (b *systrayBackend) menu() menu             { return &systrayMenu{menu: systray.NewMenu()} }
func (b *systrayBackend) setMenu(m menu)         { b.tray.SetMenu(m.(*systrayMenu).menu) }
func (b *systrayBackend) show()                  { b.tray.Show() }
func (b *systrayBackend) run() error             { return b.tray.Run() }
func (b *systrayBackend) remove()                { b.tray.Remove() }

type systrayMenu struct {
	menu *systray.Menu
}

func (m *systrayMenu) add(label string, onClick func()) menuItem {
	return &systrayMenuItem{item: m.menu.Add(label, onClick)}
}

type systrayMenuItem struct {
	item *systray.MenuItem
}

func (i *systrayMenuItem) setDisabled(disabled bool) { i.item.SetDisabled(disabled) }
