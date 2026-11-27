//go:build !notray && (windows || linux || freebsd || openbsd || netbsd || (darwin && cgo))

package tray

import (
	"os"
	"path/filepath"
	"runtime"

	"fyne.io/systray"

	"github.com/Jeffiston/V-Chat/internal/icon"
)

var (
	iconNormal    []byte
	iconUnread    []byte
	muteItem      *systray.MenuItem
	autostartItem *systray.MenuItem
)

func init() {
	if runtime.GOOS == "windows" {
		iconNormal, iconUnread = icon.ICO(false), icon.ICO(true)
	} else {
		iconNormal, iconUnread = icon.PNG(64, false), icon.PNG(64, true)
	}
}

// Supported reports whether a tray icon can be shown in this session.
func Supported() bool {
	switch runtime.GOOS {
	case "linux", "freebsd", "openbsd", "netbsd":
		// The Linux tray uses the StatusNotifierItem DBus protocol.
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
			return true
		}
		if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
			if _, err := os.Stat(filepath.Join(dir, "bus")); err == nil {
				return true
			}
		}
		return false
	}
	return true
}

// Run shows the tray icon and blocks until Quit is called. On macOS it must
// run on the main goroutine.
func (t *Tray) Run() {
	systray.Run(t.onReady, func() {})
}

// Quit removes the tray icon and makes Run return.
func (t *Tray) Quit() { systray.Quit() }

func (t *Tray) onReady() {
	systray.SetIcon(iconNormal)
	systray.SetTitle("")
	systray.SetTooltip("V-Chat")

	open := systray.AddMenuItem("Open V-Chat", "Open the chat window")
	systray.AddSeparator()
	t.mu.Lock()
	muted := t.muted
	t.mu.Unlock()
	muteItem = systray.AddMenuItemCheckbox("Mute notifications", "Do not show pop-ups for new messages", muted)
	autostartClicked := make(<-chan struct{})
	if t.opts.SetAutostart != nil {
		label := "Start at login"
		if runtime.GOOS == "windows" {
			label = "Start with Windows"
		}
		t.mu.Lock()
		on := t.autostart
		t.mu.Unlock()
		autostartItem = systray.AddMenuItemCheckbox(label, "Start V-Chat automatically when you sign in", on)
		autostartClicked = autostartItem.ClickedCh
	}
	systray.AddSeparator()
	quit := systray.AddMenuItem("Quit V-Chat", "Stop V-Chat (you will appear offline)")
	systray.SetOnTapped(func() {
		if t.opts.OnOpen != nil {
			t.opts.OnOpen()
		}
	})

	t.mu.Lock()
	t.ready = true
	n := t.unread
	t.mu.Unlock()
	t.applyUnread(n)

	go func() {
		for {
			select {
			case <-open.ClickedCh:
				if t.opts.OnOpen != nil {
					t.opts.OnOpen()
				}
			case <-muteItem.ClickedCh:
				m := !muteItem.Checked()
				t.applyMuted(m)
				if t.opts.SetMuted != nil {
					t.opts.SetMuted(m)
				}
			case <-autostartClicked:
				on := !autostartItem.Checked()
				t.applyAutostart(on)
				t.opts.SetAutostart(on)
			case <-quit.ClickedCh:
				if t.opts.OnQuit != nil {
					t.opts.OnQuit()
				}
				return
			}
		}
	}()
}

func (t *Tray) applyUnread(n int) {
	if n > 0 {
		systray.SetIcon(iconUnread)
	} else {
		systray.SetIcon(iconNormal)
	}
	systray.SetTooltip(tooltip(n))
}

func (t *Tray) applyAutostart(on bool) {
	if autostartItem == nil {
		return
	}
	if on {
		autostartItem.Check()
	} else {
		autostartItem.Uncheck()
	}
}

func (t *Tray) applyMuted(m bool) {
	if muteItem == nil {
		return
	}
	if m {
		muteItem.Check()
	} else {
		muteItem.Uncheck()
	}
}
