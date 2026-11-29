// Package tray provides the system-tray icon (with unread badge and menu) and
// native desktop notifications.
package tray

import (
	"fmt"
	"sync"
	"time"

	"github.com/gen2brain/beeep"
)

// Options configures the tray.
type Options struct {
	OnOpen     func()            // open the web UI
	OnOpenConv func(conv string) // open the web UI on a chat (notification clicked)
	OnQuit     func()            // quit the application
	SetMuted   func(bool)        // toggle notifications
	// SetAutostart toggles starting at sign-in; nil hides the menu item.
	SetAutostart func(bool)
	IconPath     string // PNG file used as notification icon
	Logf         func(string, ...any)
}

// Tray is the tray icon plus notifier. It implements core.Notifier.
type Tray struct {
	opts Options

	mu        sync.Mutex
	unread    int
	muted     bool
	autostart bool
	ready     bool
	lastErr   time.Time
	quit      chan struct{}

	notifyMu sync.Mutex // serializes native notification calls

	blinkStop chan struct{} // closes to stop blinking; guarded by mu
}

// New creates a tray (call Run to show it).
func New(o Options) *Tray {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	beeep.AppName = "V-Chat"
	return &Tray{opts: o, quit: make(chan struct{})}
}

// Notify shows a desktop notification; clicking it opens conv. A persistent
// notification stays on screen until clicked (where the platform supports it).
func (t *Tray) Notify(title, body, conv string, persistent bool) {
	t.notifyMu.Lock()
	err := t.nativeNotify(title, body, conv, persistent)
	t.notifyMu.Unlock()
	if err != nil {
		t.mu.Lock()
		report := time.Since(t.lastErr) > time.Minute
		if report {
			t.lastErr = time.Now()
		}
		t.mu.Unlock()
		if report {
			t.opts.Logf("notification failed: %v", err)
		}
	}
}

// SetUnread updates the badge and tooltip.
func (t *Tray) SetUnread(n int) {
	t.mu.Lock()
	t.unread = n
	ready := t.ready
	t.mu.Unlock()
	if ready {
		t.applyUnread(n)
	}
}

// SyncMuted updates the "Mute notifications" checkbox.
func (t *Tray) SyncMuted(muted bool) {
	t.mu.Lock()
	t.muted = muted
	ready := t.ready
	t.mu.Unlock()
	if ready {
		t.applyMuted(muted)
	}
}

// SyncAutostart updates the "Start with Windows / at login" checkbox.
func (t *Tray) SyncAutostart(on bool) {
	t.mu.Lock()
	t.autostart = on
	ready := t.ready
	t.mu.Unlock()
	if ready {
		t.applyAutostart(on)
	}
}

func tooltip(n int) string {
	switch n {
	case 0:
		return "V-Chat"
	case 1:
		return "V-Chat — 1 unread message"
	}
	return fmt.Sprintf("V-Chat — %d unread messages", n)
}
