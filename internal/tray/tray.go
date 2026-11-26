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
	OnOpen   func()     // open the web UI
	OnQuit   func()     // quit the application
	SetMuted func(bool) // toggle notifications
	IconPath string     // PNG file used as notification icon
	Logf     func(string, ...any)
}

// Tray is the tray icon plus notifier. It implements core.Notifier.
type Tray struct {
	opts Options

	mu      sync.Mutex
	unread  int
	muted   bool
	ready   bool
	lastErr time.Time
	quit    chan struct{}
}

// New creates a tray (call Run to show it).
func New(o Options) *Tray {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	beeep.AppName = "V-Chat"
	return &Tray{opts: o, quit: make(chan struct{})}
}

// Notify shows a desktop notification.
func (t *Tray) Notify(title, body string) {
	if err := beeep.Notify(title, body, t.opts.IconPath); err != nil {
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

func tooltip(n int) string {
	switch n {
	case 0:
		return "V-Chat"
	case 1:
		return "V-Chat — 1 unread message"
	}
	return fmt.Sprintf("V-Chat — %d unread messages", n)
}
