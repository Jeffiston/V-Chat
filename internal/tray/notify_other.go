//go:build !windows

package tray

import "github.com/gen2brain/beeep"

// nativeNotify shows a desktop notification (DBus on Linux, Notification
// Center on macOS). Click-through and persistent pop-ups are not supported
// on these platforms yet.
func (t *Tray) nativeNotify(title, body, conv string, persistent bool) error {
	return beeep.Notify(title, body, t.opts.IconPath)
}
