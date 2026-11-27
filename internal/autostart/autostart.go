// Package autostart registers V-Chat to start when the user signs in:
// a per-user Run registry value on Windows, an XDG autostart entry on Linux
// and a LaunchAgent on macOS. None of them need administrator rights.
package autostart

import (
	"os"
	"path/filepath"
	"strings"
)

// Name identifies the autostart entry.
const Name = "V-Chat"

// Entry is the command started at sign-in.
type Entry struct {
	Exe  string
	Args []string
}

// Manager enables and disables autostart for one Entry.
type Manager struct {
	entry Entry
}

// New returns a manager for the running executable with the given arguments,
// or nil if autostart cannot work for it (unsupported OS, or a temporary
// binary built by "go run").
func New(args ...string) *Manager {
	if !supported {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	if strings.Contains(exe, "go-build") { // go run: the binary is deleted on exit
		return nil
	}
	return &Manager{entry: Entry{Exe: exe, Args: args}}
}

// Enabled reports whether V-Chat is registered to start at sign-in.
func (m *Manager) Enabled() bool { return enabled() }

// SetEnabled registers or unregisters V-Chat.
func (m *Manager) SetEnabled(on bool) error {
	if on {
		return enable(m.entry)
	}
	return disable()
}
