//go:build windows

package tray

import (
	"strings"
	"sync"

	"git.sr.ht/~jackmordaunt/go-toast/wintoast"
	"github.com/gen2brain/beeep"
)

var (
	toastSetup    sync.Once
	toastSetupErr error
)

// setupToasts registers the app with Windows and installs the in-process
// activation callback (called when a toast or its "Open chat" button is
// clicked).
func (t *Tray) setupToasts() error {
	toastSetup.Do(func() {
		wintoast.SetActivationCallback(func(_, args string, _ []wintoast.UserData) {
			if args == "dismiss" {
				return
			}
			// "open:<conv>"; toasts from V-Chat 0.2 carry just "<conv>".
			if conv := strings.TrimPrefix(args, "open:"); conv != "" && t.opts.OnOpenConv != nil {
				go t.opts.OnOpenConv(conv)
			} else if t.opts.OnOpen != nil {
				go t.opts.OnOpen()
			}
		})
		toastSetupErr = wintoast.SetAppData(wintoast.AppData{AppID: beeep.AppName, IconPath: t.opts.IconPath})
	})
	return toastSetupErr
}

// nativeNotify shows a Windows toast; clicking it calls OnOpenConv(conv).
func (t *Tray) nativeNotify(title, body, conv string, persistent bool) error {
	if err := t.setupToasts(); err == nil {
		if err = wintoast.Push(toastXML(title, body, conv, t.opts.IconPath, persistent), wintoast.PowershellFallback); err == nil {
			return nil
		}
	}
	// Older Windows versions: fall back to beeep (balloon tip).
	return beeep.Notify(title, body, t.opts.IconPath)
}
