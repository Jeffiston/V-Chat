//go:build windows

package tray

import (
	"sync"

	toast "git.sr.ht/~jackmordaunt/go-toast"
	"github.com/gen2brain/beeep"
)

var activationOnce sync.Once

// nativeNotify shows a Windows toast. Clicking it calls OnOpenConv(conv) in
// this process through the toast COM activation callback.
func (t *Tray) nativeNotify(title, body, conv string) error {
	activationOnce.Do(func() {
		toast.SetActivationCallback(func(args string, _ []toast.UserData) {
			if t.opts.OnOpenConv != nil && args != "" {
				go t.opts.OnOpenConv(args)
			} else if t.opts.OnOpen != nil {
				go t.opts.OnOpen()
			}
		})
	})
	n := toast.Notification{
		AppID:               beeep.AppName,
		Title:               title,
		Body:                body,
		Icon:                t.opts.IconPath,
		ActivationArguments: conv,
		Audio:               toast.Default,
	}
	if err := n.Push(); err != nil {
		// Older Windows versions: fall back to beeep (balloon tip).
		return beeep.Notify(title, body, t.opts.IconPath)
	}
	return nil
}
