package tray

import (
	"errors"
	"testing"
)

// fakeBackend records what the tray asks the platform to do, so menu wiring and
// degradation can be tested without a real desktop session.
type fakeBackend struct {
	icon     []byte
	tooltip  string
	m        *fakeMenu
	onClick  func()
	shown    bool
	removed  bool
	removals int
	runErr   error
}

func (b *fakeBackend) setIcon(png []byte)   { b.icon = png }
func (b *fakeBackend) setTooltip(t string)  { b.tooltip = t }
func (b *fakeBackend) setOnClick(fn func()) { b.onClick = fn }
func (b *fakeBackend) menu() menu           { b.m = &fakeMenu{}; return b.m }
func (b *fakeBackend) setMenu(menu)         {}
func (b *fakeBackend) show()                { b.shown = true }
func (b *fakeBackend) run() error           { return b.runErr }
func (b *fakeBackend) remove()              { b.removed = true; b.removals++ }

type fakeMenu struct{ items []*fakeItem }

func (m *fakeMenu) add(label string, onClick func()) menuItem {
	it := &fakeItem{label: label, onClick: onClick}
	m.items = append(m.items, it)
	return it
}

type fakeItem struct {
	label    string
	onClick  func()
	disabled bool
}

func (i *fakeItem) setDisabled(disabled bool) { i.disabled = disabled }

func swapBackend(t *testing.T, b backend, err error) {
	t.Helper()
	old := newBackend
	newBackend = func() (backend, error) { return b, err }
	t.Cleanup(func() { newBackend = old })
}

func TestNewBuildsMenuAndShowsIcon(t *testing.T) {
	be := &fakeBackend{}
	swapBackend(t, be, nil)

	var opened, logs, quit bool
	tr, err := New(Actions{
		OpenPanel: func() { opened = true },
		OpenLogs:  func() { logs = true },
		Quit:      func() { quit = true },
	}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if tr == nil {
		t.Fatal("New returned no tray")
	}
	if !be.shown {
		t.Fatal("tray icon was not shown")
	}
	if len(be.icon) == 0 {
		t.Fatal("tray icon was not set")
	}

	items := be.m.items
	want := []string{"打开面板", "暂停", "恢复", "打开日志目录", "退出代理"}
	if len(items) != len(want) {
		t.Fatalf("menu items = %d, want %d", len(items), len(want))
	}
	for i, label := range want {
		if items[i].label != label {
			t.Fatalf("menu[%d] = %q, want %q", i, items[i].label, label)
		}
	}

	items[0].onClick()
	items[3].onClick()
	items[4].onClick()
	if !opened || !logs || !quit {
		t.Fatalf("menu handlers not wired: opened=%v logs=%v quit=%v", opened, logs, quit)
	}

	// Pause and Resume are disabled placeholders until the control channel
	// lands; the other items stay enabled.
	if !items[1].disabled || !items[2].disabled {
		t.Fatal("pause/resume placeholders must be disabled")
	}
	if items[0].disabled || items[3].disabled || items[4].disabled {
		t.Fatal("available actions must stay enabled")
	}
}

// TestNewWiresIconClickToPanel requires a left-click on the icon to run the
// panel action, matching the menu's first item.
func TestNewWiresIconClickToPanel(t *testing.T) {
	be := &fakeBackend{}
	swapBackend(t, be, nil)

	clicks := 0
	if _, err := New(Actions{OpenPanel: func() { clicks++ }}, nil); err != nil {
		t.Fatal(err)
	}
	if be.onClick == nil {
		t.Fatal("left-click handler was not wired to the panel action")
	}
	be.onClick()
	if clicks != 1 {
		t.Fatalf("left-click opened the panel %d times, want 1", clicks)
	}
}

// TestNewLeavesIconClickUnwiredWithoutPanelAction covers the no-action case: the
// tray must not register a click handler when no panel action is available.
func TestNewLeavesIconClickUnwiredWithoutPanelAction(t *testing.T) {
	be := &fakeBackend{}
	swapBackend(t, be, nil)

	if _, err := New(Actions{Quit: func() {}}, nil); err != nil {
		t.Fatal(err)
	}
	if be.onClick != nil {
		t.Fatal("left-click must stay unwired when no panel action is set")
	}
}

func TestNewDegradesWhenNoTrayHost(t *testing.T) {
	swapBackend(t, nil, errors.New("no session bus"))

	tr, err := New(Actions{Quit: func() {}}, nil)
	if err == nil {
		t.Fatal("expected an error when no tray host is available")
	}
	if tr != nil {
		t.Fatalf("tray = %+v, want nil on failure", tr)
	}
}

func TestCloseRemovesIcon(t *testing.T) {
	be := &fakeBackend{}
	swapBackend(t, be, nil)

	tr, err := New(Actions{Quit: func() {}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	if !be.removed {
		t.Fatal("Close did not remove the tray icon")
	}
	// The agent closes the tray both on context cancellation and after the
	// message loop returns, so Close must be idempotent.
	tr.Close()
	if be.removals != 1 {
		t.Fatalf("backend removals = %d, want 1", be.removals)
	}
}
