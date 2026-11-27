//go:build notray || !(windows || linux || freebsd || openbsd || netbsd || (darwin && cgo))

package tray

// Supported reports whether a tray icon can be shown (never, in this build).
func Supported() bool { return false }

// Run blocks until Quit is called.
func (t *Tray) Run() { <-t.quit }

// Quit makes Run return.
func (t *Tray) Quit() {
	select {
	case <-t.quit:
	default:
		close(t.quit)
	}
}

func (t *Tray) applyUnread(int)     {}
func (t *Tray) applyMuted(bool)     {}
func (t *Tray) applyAutostart(bool) {}
