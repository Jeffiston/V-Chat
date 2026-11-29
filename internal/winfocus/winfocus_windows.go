//go:build windows

package winfocus

import (
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Supported reports whether Show can find and raise windows on this OS.
const Supported = true

var (
	user32                 = windows.NewLazySystemDLL("user32.dll")
	procGetWindowTextW     = user32.NewProc("GetWindowTextW")
	procIsIconic           = user32.NewProc("IsIconic")
	procShowWindow         = user32.NewProc("ShowWindow")
	procSetForegroundWindw = user32.NewProc("SetForegroundWindow")
	procSwitchToThisWindow = user32.NewProc("SwitchToThisWindow")
)

const swRestore = 9

// Browser window classes: Chromium (Edge, Chrome) and Firefox.
var browserClasses = map[string]bool{"Chrome_WidgetWin_1": true, "MozillaWindowClass": true}

var (
	searchMu sync.Mutex
	found    windows.HWND
	// One callback for the life of the process: Windows limits how many
	// callbacks a Go program may create.
	enumCallback = windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		if !windows.IsWindowVisible(hwnd) {
			return 1
		}
		class := make([]uint16, 64)
		if n, _ := windows.GetClassName(hwnd, &class[0], int32(len(class))); n == 0 || !browserClasses[windows.UTF16ToString(class[:n])] {
			return 1
		}
		title := make([]uint16, 512)
		n, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
		if n > 0 && strings.Contains(windows.UTF16ToString(title[:n]), Title) {
			found = hwnd
			return 0 // stop
		}
		return 1
	})
)

// Show brings the open V-Chat window to the foreground (restoring it if it
// is minimized) and reports whether one was found.
func Show() bool {
	searchMu.Lock()
	found = 0
	_ = windows.EnumWindows(enumCallback, nil) // returns an error when stopped early
	h := found
	searchMu.Unlock()
	if h == 0 {
		return false
	}
	if minimized, _, _ := procIsIconic.Call(uintptr(h)); minimized != 0 {
		procShowWindow.Call(uintptr(h), swRestore)
	}
	if ok, _, _ := procSetForegroundWindw.Call(uintptr(h)); ok == 0 {
		// Windows may refuse to hand the foreground to another process;
		// SwitchToThisWindow is the documented way for "Alt+Tab"-like switches.
		procSwitchToThisWindow.Call(uintptr(h), 1)
	}
	return true
}
